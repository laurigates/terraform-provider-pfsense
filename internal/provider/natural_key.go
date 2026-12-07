package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/attr"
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
		default:
			return 0, nil, err
		}
	}

	if want == "" {
		return 0, nil, fmt.Errorf("resource has neither an id nor a %s to look it up by", r.naturalKeyAttrOrID())
	}
	// The list and the read are separate requests, and the list may come from
	// the cache: a change since it was fetched can renumber the objects, so a
	// 404 or a different key on the read means the id moved, not that the
	// object is gone. A cached list that disagrees is fetched again once.
	var stale *listEntry
	for attempt := 0; ; attempt++ {
		id, entry, cached, err := r.findByKey(ctx, nk, want, stale)
		var data json.RawMessage
		moved := false
		switch {
		case err == nil:
			data, moved, err = r.confirmKey(ctx, nk, id, want)
			if err != nil {
				return 0, nil, err
			}
			if !moved {
				return id, data, nil
			}
		case errors.Is(err, errObjectGone):
		default:
			return 0, nil, err
		}
		if !cached || attempt > 0 {
			if moved {
				return 0, nil, fmt.Errorf("%s %q moved while it was being looked up; retry", r.naturalKeyAttrOrID(), want)
			}
			return 0, nil, errObjectGone
		}
		stale = entry
	}
}

// confirmKey reads the object at id and reports whether it no longer has
// natural key want (it moved) rather than failing.
func (r *envelopeResource[M]) confirmKey(ctx context.Context, nk naturalKeyMapper[M], id int64, want string) (data json.RawMessage, moved bool, err error) {
	// Read the single object so the payload has the same shape as a read by id.
	data, err = r.client.Do(ctx, http.MethodGet, r.mapper.apiPath(),
		url.Values{"id": []string{strconv.FormatInt(id, 10)}}, nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	got, err := nk.naturalKeyFromData(data)
	if err != nil {
		return nil, false, err
	}
	return data, got != want, nil
}

// findByKey looks want up in the list endpoint through the client's list
// cache and returns the object's id. It returns the list entry it searched,
// and cached when that entry was fetched before this call; stale is an entry
// to discard first. errObjectGone means the list does not hold the key.
func (r *envelopeResource[M]) findByKey(ctx context.Context, nk naturalKeyMapper[M], want string, stale *listEntry) (id int64, entry *listEntry, cached bool, err error) {
	path := nk.listPath()
	entry, cached, err = r.client.lists.get(ctx, path, stale, func(ctx context.Context) (json.RawMessage, error) {
		return r.client.Do(ctx, http.MethodGet, path, nil, nil)
	})
	if err != nil {
		return 0, nil, false, err
	}
	var items []json.RawMessage
	if err := json.Unmarshal(entry.data, &items); err != nil {
		return 0, nil, false, fmt.Errorf("decoding %s: %w", path, err)
	}
	for _, item := range items {
		got, err := nk.naturalKeyFromData(item)
		if err != nil {
			return 0, nil, false, err
		}
		if got != want {
			continue
		}
		var withID struct {
			ID *int64 `json:"id"`
		}
		if err := json.Unmarshal(item, &withID); err != nil || withID.ID == nil {
			return 0, nil, false, fmt.Errorf("%s entry %q has no id", path, want)
		}
		return *withID.ID, entry, cached, nil
	}
	return 0, entry, cached, errObjectGone
}

// invalidateList drops the cached list of a keyed resource after a write to
// its endpoint.
func (r *envelopeResource[M]) invalidateList() {
	if nk, ok := any(r.mapper).(naturalKeyMapper[M]); ok {
		r.client.lists.invalidate(nk.listPath())
	}
}

// importIDMapper is implemented by naturalKeyMapper mappers that accept an
// import id beyond the numeric object id and the bare natural key. A rule's
// tracker is numeric, so it cannot be told from a positional id without a
// prefix.
type importIDMapper interface {
	// importAttrs turns an import id that is not a numeric object id into the
	// state attributes it identifies the object by.
	importAttrs(importID string) (map[string]attr.Value, error)
}

func (r *envelopeResource[M]) naturalKeyAttrOrID() string {
	if nk, ok := any(r.mapper).(naturalKeyMapper[M]); ok {
		return nk.naturalKeyAttr()
	}
	return "id"
}
