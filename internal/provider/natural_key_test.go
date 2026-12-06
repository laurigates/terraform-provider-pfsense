package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/laurigates/terraform-provider-pfsense/internal/provider/resource_firewall_alias"
)

// fakeAliasBox serves a firewall alias config array the way pfSense does: the
// id of an alias is its position, so removing one renumbers the rest.
type fakeAliasBox struct {
	names     []string
	listCalls int
	// dropAfterList removes the first alias once the list was served,
	// renumbering the rest between the list call and the read by id.
	dropAfterList bool
}

// listObject is the abbreviated shape the list endpoint may return.
func (b *fakeAliasBox) listObject(i int) map[string]any {
	return map[string]any{"id": i, "name": b.names[i]}
}

func (b *fakeAliasBox) object(i int) map[string]any {
	return map[string]any{"id": i, "name": b.names[i], "type": "host", "descr": "", "address": []string{}, "detail": []string{}}
}

func (b *fakeAliasBox) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := func(code int, data any) {
			w.WriteHeader(code)
			body, _ := json.Marshal(map[string]any{"code": code, "status": http.StatusText(code), "data": data})
			_, _ = w.Write(body)
		}
		switch r.URL.Path {
		case "/api/v2/firewall/alias":
			i, err := strconv.Atoi(r.URL.Query().Get("id"))
			if err != nil || i < 0 || i >= len(b.names) {
				write(http.StatusNotFound, []any{})
				return
			}
			write(http.StatusOK, b.object(i))
		case "/api/v2/firewall/aliases":
			b.listCalls++
			all := make([]any, len(b.names))
			for i := range b.names {
				all[i] = b.listObject(i)
			}
			write(http.StatusOK, all)
			if b.dropAfterList {
				b.names = b.names[1:]
			}
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			write(http.StatusNotFound, []any{})
		}
	})
}

func aliasState(id *int64, name string) *resource_firewall_alias.FirewallAliasModel {
	m := &resource_firewall_alias.FirewallAliasModel{Id: types.Int64Null(), Name: types.StringNull()}
	if id != nil {
		m.Id = types.Int64Value(*id)
	}
	if name != "" {
		m.Name = types.StringValue(name)
	}
	return m
}

func ptr(v int64) *int64 { return &v }

func TestResolveNaturalKey(t *testing.T) {
	cases := []struct {
		name      string
		live      []string
		stateID   *int64
		stateName string
		wantID    int64
		wantGone  bool
		wantLists int
	}{
		{"id still holds the name", []string{"a", "b", "c"}, ptr(2), "c", 2, false, 0},
		{"earlier alias deleted, name moved down", []string{"a", "c"}, ptr(2), "c", 1, false, 1},
		{"stored id now holds another alias", []string{"a", "x", "c"}, ptr(1), "c", 2, false, 1},
		{"name deleted", []string{"a", "b"}, ptr(1), "c", 0, true, 1},
		{"import by name, no id yet", []string{"a", "b", "c"}, nil, "b", 1, false, 1},
		{"import by id, no name yet", []string{"a", "b", "c"}, ptr(0), "", 0, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			box := &fakeAliasBox{names: tc.live}
			server := httptest.NewServer(box.handler(t))
			defer server.Close()

			id, data, err := aliasResourceFor(server.URL).resolve(context.Background(), aliasState(tc.stateID, tc.stateName))
			if tc.wantGone {
				if !errors.Is(err, errObjectGone) {
					t.Fatalf("err = %v, want errObjectGone", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if id != tc.wantID {
				t.Errorf("id = %d, want %d", id, tc.wantID)
			}
			var got struct {
				Name string
				Type string
			}
			_ = json.Unmarshal(data, &got)
			if want := tc.live[tc.wantID]; got.Name != want {
				t.Errorf("data name = %q, want %q", got.Name, want)
			}
			if got.Type != "host" {
				t.Errorf("data type = %q, want the single-object payload (host)", got.Type)
			}
			if box.listCalls != tc.wantLists {
				t.Errorf("list calls = %d, want %d", box.listCalls, tc.wantLists)
			}
		})
	}
}

func TestResolveWithoutIDOrKey(t *testing.T) {
	box := &fakeAliasBox{names: []string{"a"}}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()

	_, _, err := aliasResourceFor(server.URL).resolve(context.Background(), aliasState(nil, ""))
	if err == nil || errors.Is(err, errObjectGone) {
		t.Fatalf("err = %v, want a lookup error", err)
	}
	if fmt.Sprint(err) == "" {
		t.Fatal("empty error")
	}
}

func TestResolveDetectsRenumberingDuringLookup(t *testing.T) {
	box := &fakeAliasBox{names: []string{"a", "b", "c"}, dropAfterList: true}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()

	_, _, err := aliasResourceFor(server.URL).resolve(context.Background(), aliasState(nil, "c"))
	if err == nil || errors.Is(err, errObjectGone) {
		t.Fatalf("err = %v, want a moved-while-looking-up error", err)
	}
}
