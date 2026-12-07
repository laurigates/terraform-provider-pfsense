package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// naturalKeyMapper is implemented by mappers whose objects carry a stable,
// unique natural key (a firewall alias's name). pfSense object ids are
// positions in a config array, so deleting one object renumbers every object
// after it. For such resources envelopeResource checks, before every read and
// write, that the object at the stored id still has the stored key, and finds
// the key's current id in the list endpoint when it moved.
type naturalKeyMapper[M any] interface {
	// naturalKeyAttr is the schema attribute holding the key, e.g. "name".
	naturalKeyAttr() string
	// naturalKey reads the key from a model.
	naturalKey(*M) types.String
	// naturalKeyFromData reads the key from one API `data` object.
	naturalKeyFromData(json.RawMessage) (string, error)
	// listPath is the plural endpoint returning every object, e.g.
	// "/api/v2/firewall/aliases".
	listPath() string
}

// errObjectGone reports that no object with the resource's natural key exists.
var errObjectGone = errors.New("object no longer exists")

// resolve returns the current id and `data` payload of the object a state
// model refers to. Without a natural key it reads by the stored id. With one,
// it accepts the object at the stored id only when its key matches, and
// otherwise looks the key up in the list endpoint. It returns errObjectGone
// when the object (or, for keyed resources, its key) no longer exists.
func (r *envelopeResource[M]) resolve(ctx context.Context, state *M) (int64, json.RawMessage, error) {
	stateID := r.mapper.id(state)
	nk, keyed := any(r.mapper).(naturalKeyMapper[M])

	var want string
	if keyed {
		if k := nk.naturalKey(state); !k.IsNull() && !k.IsUnknown() {
			want = k.ValueString()
		}
	}

	hasID := !stateID.IsNull() && !stateID.IsUnknown()
	storedGone := false
	if hasID {
		id := stateID.ValueInt64()
		data, err := r.client.Do(ctx, http.MethodGet, r.mapper.apiPath(),
			url.Values{"id": []string{strconv.FormatInt(id, 10)}}, nil)
		var apiErr *APIError
		switch {
		case err == nil:
			if want == "" {
				return id, data, nil
			}
			got, kerr := nk.naturalKeyFromData(data)
			if kerr != nil {
				return 0, nil, kerr
			}
			if got == want {
				return id, data, nil
			}
		case errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound:
			if want == "" {
				return 0, nil, errObjectGone
			}
			storedGone = true
		default:
			return 0, nil, err
		}
	}

	if want == "" {
		return 0, nil, fmt.Errorf("resource has neither an id nor a %s to look it up by", r.naturalKeyAttrOrID())
	}
	if _, scan := any(r.mapper).(keyScanner); scan {
		if !hasID {
			return 0, nil, fmt.Errorf("a %s is looked up from the stored id; import by the numeric id", nk.naturalKeyAttr())
		}
		return r.scanForKey(ctx, nk, stateID.ValueInt64(), storedGone, want)
	}
	id, err := r.findByKey(ctx, nk, want)
	if err != nil {
		return 0, nil, err
	}
	// Read the single object so the payload has the same shape as a read by id.
	data, err := r.client.Do(ctx, http.MethodGet, r.mapper.apiPath(),
		url.Values{"id": []string{strconv.FormatInt(id, 10)}}, nil)
	var apiErr *APIError
	// The list and the read are separate requests: a concurrent change can
	// renumber the objects in between, so a 404 here or a different key means
	// the object moved, not that it is gone.
	moved := fmt.Errorf("%s %q moved while it was being looked up; retry", r.naturalKeyAttrOrID(), want)
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound {
		return 0, nil, moved
	}
	if err != nil {
		return 0, nil, err
	}
	got, kerr := nk.naturalKeyFromData(data)
	if kerr != nil {
		return 0, nil, kerr
	}
	if got != want {
		return 0, nil, moved
	}
	return id, data, nil
}

// findByKey scans the list endpoint for the object whose natural key is want
// and returns its id.
func (r *envelopeResource[M]) findByKey(ctx context.Context, nk naturalKeyMapper[M], want string) (int64, error) {
	list, err := r.client.Do(ctx, http.MethodGet, nk.listPath(), nil, nil)
	if err != nil {
		return 0, err
	}
	var items []json.RawMessage
	if err := json.Unmarshal(list, &items); err != nil {
		return 0, fmt.Errorf("decoding %s: %w", nk.listPath(), err)
	}
	for _, item := range items {
		got, err := nk.naturalKeyFromData(item)
		if err != nil {
			return 0, err
		}
		if got != want {
			continue
		}
		var withID struct {
			ID *int64 `json:"id"`
		}
		if err := json.Unmarshal(item, &withID); err != nil || withID.ID == nil {
			return 0, fmt.Errorf("%s entry %q has no id", nk.listPath(), want)
		}
		return *withID.ID, nil
	}
	return 0, errObjectGone
}

// keyScanner marks a keyed mapper whose list endpoint cannot be used: on
// pfSense the firewall rule list hangs, with or without a query filter. Its
// key is looked up by reading single objects outward from the stored id, and
// it is imported by numeric id only.
type keyScanner interface {
	scansForKey()
}

// scanForKey reads objects at start-1, start+1, start-2, start+2, … until one
// has key want or both directions run out. Deleting or inserting a few objects
// shifts an object by a few positions, so the scan usually ends within a few
// reads. The downward scan runs out below id 0, the upward one at the first
// 404 above start; startGone means start itself returned 404.
func (r *envelopeResource[M]) scanForKey(ctx context.Context, nk naturalKeyMapper[M], start int64, startGone bool, want string) (int64, json.RawMessage, error) {
	downDone, upDone := false, startGone
	for d := int64(1); !downDone || !upDone; d++ {
		for _, id := range []int64{start - d, start + d} {
			below := id < start
			if (below && downDone) || (!below && upDone) {
				continue
			}
			if id < 0 {
				downDone = true
				continue
			}
			data, err := r.client.Do(ctx, http.MethodGet, r.mapper.apiPath(),
				url.Values{"id": []string{strconv.FormatInt(id, 10)}}, nil)
			var apiErr *APIError
			if errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound {
				// Below start, a 404 means start is past the end of a
				// shrunken array; keep scanning down.
				if !below {
					upDone = true
				}
				continue
			}
			if err != nil {
				return 0, nil, err
			}
			got, err := nk.naturalKeyFromData(data)
			if err != nil {
				return 0, nil, err
			}
			if got == want {
				return id, data, nil
			}
		}
	}
	return 0, nil, errObjectGone
}

func (r *envelopeResource[M]) naturalKeyAttrOrID() string {
	if nk, ok := any(r.mapper).(naturalKeyMapper[M]); ok {
		return nk.naturalKeyAttr()
	}
	return "id"
}
