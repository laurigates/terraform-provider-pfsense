package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/laurigates/terraform-provider-pfsense/internal/provider/resource_firewall_alias"
)

// deletingAliasBox serves aliases by position and removes one on DELETE,
// renumbering the rest. Each read by id is slow, so two unserialized deletes
// both resolve before either writes.
type deletingAliasBox struct {
	mu        sync.Mutex
	names     []string
	reads     int
	listCalls int
}

func (b *deletingAliasBox) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := func(code int, data any) {
			w.WriteHeader(code)
			body, _ := json.Marshal(map[string]any{"code": code, "status": http.StatusText(code), "data": data})
			_, _ = w.Write(body)
		}
		obj := func(i int) map[string]any {
			return map[string]any{"id": i, "name": b.names[i], "type": "host", "descr": "", "address": []string{}, "detail": []string{}}
		}
		switch r.URL.Path {
		case "/api/v2/firewall/alias":
			if r.Method == http.MethodGet {
				time.Sleep(50 * time.Millisecond)
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			if r.Method == http.MethodGet {
				b.reads++
			}
			i, err := strconv.Atoi(r.URL.Query().Get("id"))
			if err != nil || i < 0 || i >= len(b.names) {
				write(http.StatusNotFound, []any{})
				return
			}
			data := obj(i)
			if r.Method == http.MethodDelete {
				b.names = append(b.names[:i:i], b.names[i+1:]...)
			}
			write(http.StatusOK, data)
		case "/api/v2/firewall/aliases":
			b.mu.Lock()
			defer b.mu.Unlock()
			b.listCalls++
			all := make([]any, len(b.names))
			for i := range b.names {
				all[i] = obj(i)
			}
			write(http.StatusOK, all)
		default:
			write(http.StatusNotFound, []any{})
		}
	})
}

func aliasDeleteRequest(t *testing.T, id int64, name string) resource.DeleteRequest {
	t.Helper()
	ctx := context.Background()
	schema := resource_firewall_alias.FirewallAliasResourceSchema(ctx)
	state := tfsdk.State{Schema: schema, Raw: tftypes.NewValue(schema.Type().TerraformType(ctx), nil)}
	m := resource_firewall_alias.FirewallAliasModel{
		Address:          types.ListNull(types.StringType),
		ApplyImmediately: types.BoolValue(false),
		Descr:            types.StringValue(""),
		Detail:           types.ListNull(types.StringType),
		Id:               types.Int64Value(id),
		Name:             types.StringValue(name),
		Type:             types.StringValue("host"),
	}
	if d := state.Set(ctx, &m); d.HasError() {
		t.Fatalf("state: %v", d)
	}
	return resource.DeleteRequest{State: state}
}

// Two resources deleted in parallel: without serialization the second delete
// resolves "c" at id 2, the first delete moves "c" to id 1, and the second
// delete gets a 404 and reports "c" already gone, leaving it on the box.
func TestParallelDeletesAreSerialized(t *testing.T) {
	box := &deletingAliasBox{names: []string{"a", "b", "c"}}
	server := httptest.NewServer(box.handler())
	defer server.Close()

	var wg sync.WaitGroup
	for _, tc := range []struct {
		id   int64
		name string
	}{{1, "b"}, {2, "c"}} {
		wg.Add(1)
		go func(id int64, name string) {
			defer wg.Done()
			resp := &resource.DeleteResponse{}
			aliasResourceFor(server.URL).Delete(context.Background(), aliasDeleteRequest(t, id, name), resp)
			if resp.Diagnostics.HasError() {
				t.Errorf("delete %s: %v", name, resp.Diagnostics)
			}
		}(tc.id, tc.name)
	}
	wg.Wait()

	if len(box.names) != 1 || box.names[0] != "a" {
		t.Errorf("aliases left = %v, want [a]", box.names)
	}
}
