package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/laurigates/terraform-provider-pfsense/internal/provider/resource_firewall_nat_port_forward"
)

// fakePortForwardBox serves NAT port forwards by positional id, each carrying
// a stable associated_rule_id, like pfSense's config array.
type fakePortForwardBox struct {
	keys      []string
	noKeyAt   int // index whose payload omits associated_rule_id; -1 for none
	listCalls int
}

func (b *fakePortForwardBox) object(i int) map[string]any {
	obj := map[string]any{"id": i, "interface": "wan", "protocol": "tcp", "associated_rule_id": b.keys[i]}
	if i == b.noKeyAt {
		delete(obj, "associated_rule_id")
	}
	return obj
}

func (b *fakePortForwardBox) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := func(code int, data any) {
			w.WriteHeader(code)
			body, _ := json.Marshal(map[string]any{"code": code, "status": http.StatusText(code), "data": data})
			_, _ = w.Write(body)
		}
		switch r.URL.Path {
		case "/api/v2/firewall/nat/port_forward":
			i, err := strconv.Atoi(r.URL.Query().Get("id"))
			if err != nil || i < 0 || i >= len(b.keys) {
				write(http.StatusNotFound, []any{})
				return
			}
			write(http.StatusOK, b.object(i))
		case "/api/v2/firewall/nat/port_forwards":
			b.listCalls++
			all := make([]any, len(b.keys))
			for i := range b.keys {
				all[i] = b.object(i)
			}
			write(http.StatusOK, all)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			write(http.StatusNotFound, []any{})
		}
	})
}

func portForwardResourceFor(url string) *envelopeResource[resource_firewall_nat_port_forward.FirewallNatPortForwardModel] {
	return &envelopeResource[resource_firewall_nat_port_forward.FirewallNatPortForwardModel]{
		client: NewClient(url, "test-key", false),
		mapper: natPortForwardMapper{},
	}
}

func portForwardState(id *int64, key string) *resource_firewall_nat_port_forward.FirewallNatPortForwardModel {
	m := &resource_firewall_nat_port_forward.FirewallNatPortForwardModel{
		Id:               types.Int64Null(),
		AssociatedRuleId: types.StringNull(),
	}
	if id != nil {
		m.Id = types.Int64Value(*id)
	}
	if key != "" {
		m.AssociatedRuleId = types.StringValue(key)
	}
	return m
}

func TestResolvePortForwardByAssociatedRuleID(t *testing.T) {
	cases := []struct {
		name      string
		live      []string
		stateID   *int64
		stateKey  string
		wantID    int64
		wantGone  bool
		wantLists int
	}{
		{"key still at the stored id", []string{"nat_a", "nat_b", "nat_c"}, ptr(2), "nat_c", 2, false, 0},
		{"earlier port forward deleted, key moved down", []string{"nat_a", "nat_c"}, ptr(2), "nat_c", 1, false, 1},
		{"port forward inserted before, key moved up", []string{"nat_x", "nat_a", "nat_b", "nat_c"}, ptr(2), "nat_c", 3, false, 1},
		{"key deleted", []string{"nat_a", "nat_b"}, ptr(1), "nat_c", 0, true, 1},
		{"stored id past the end, key moved down", []string{"nat_a", "nat_b"}, ptr(5), "nat_b", 1, false, 1},
		{"import by key, no id yet", []string{"nat_a", "nat_b", "nat_c"}, nil, "nat_b", 1, false, 1},
		{"import by id, no key yet", []string{"nat_a", "nat_b", "nat_c"}, ptr(0), "", 0, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			box := &fakePortForwardBox{keys: tc.live, noKeyAt: -1}
			server := httptest.NewServer(box.handler(t))
			defer server.Close()

			id, data, err := portForwardResourceFor(server.URL).resolve(context.Background(), portForwardState(tc.stateID, tc.stateKey))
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
				AssociatedRuleID string `json:"associated_rule_id"`
				Protocol         string `json:"protocol"`
			}
			_ = json.Unmarshal(data, &got)
			if want := tc.live[tc.wantID]; got.AssociatedRuleID != want {
				t.Errorf("data associated_rule_id = %q, want %q", got.AssociatedRuleID, want)
			}
			if got.Protocol != "tcp" {
				t.Errorf("data protocol = %q, want the single-object payload (tcp)", got.Protocol)
			}
			if box.listCalls != tc.wantLists {
				t.Errorf("list calls = %d, want %d", box.listCalls, tc.wantLists)
			}
		})
	}
}

// A port forward whose association is "" or "pass" has no unique key, so it is
// read by its stored id and never matched against the list.
func TestResolvePortForwardWithSharedAssociationUsesStoredID(t *testing.T) {
	for _, shared := range []string{"", "pass"} {
		t.Run("stored "+shared, func(t *testing.T) {
			box := &fakePortForwardBox{keys: []string{shared, shared, "nat_c"}, noKeyAt: -1}
			server := httptest.NewServer(box.handler(t))
			defer server.Close()

			id, _, err := portForwardResourceFor(server.URL).resolve(context.Background(), portForwardState(ptr(1), shared))
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if id != 1 || box.listCalls != 0 {
				t.Errorf("id = %d, list calls = %d, want 1 and 0", id, box.listCalls)
			}
		})
	}
}

// A payload with no associated_rule_id is an error: matching it as "another
// port forward" would drop a live one from state.
func TestResolvePortForwardPayloadWithoutKeyIsError(t *testing.T) {
	box := &fakePortForwardBox{keys: []string{"nat_a", "nat_b"}, noKeyAt: 1}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()

	_, _, err := portForwardResourceFor(server.URL).resolve(context.Background(), portForwardState(ptr(1), "nat_b"))
	if err == nil || errors.Is(err, errObjectGone) {
		t.Fatalf("err = %v, want a missing-key error", err)
	}
	if !strings.Contains(err.Error(), "associated_rule_id") {
		t.Errorf("err = %q, want it to name associated_rule_id", err)
	}
}

func TestPortForwardNaturalKeyOmitsSharedModes(t *testing.T) {
	m := natPortForwardMapper{}
	for _, v := range []types.String{types.StringNull(), types.StringUnknown(), types.StringValue(""), types.StringValue("pass"), types.StringValue("new")} {
		model := &resource_firewall_nat_port_forward.FirewallNatPortForwardModel{AssociatedRuleId: v}
		if got := m.naturalKey(model); !got.IsNull() {
			t.Errorf("naturalKey(%v) = %v, want null", v, got)
		}
	}
	model := &resource_firewall_nat_port_forward.FirewallNatPortForwardModel{AssociatedRuleId: types.StringValue("nat_5f3a1c2b4d6e70.12345678")}
	if got := m.naturalKey(model); got.ValueString() != "nat_5f3a1c2b4d6e70.12345678" {
		t.Errorf("naturalKey = %v, want the generated id", got)
	}
}

// ImportState reads a generated id as the key: it is not numeric, so it is not
// taken for a position. A numeric ID is still the position.
func TestPortForwardImportByKey(t *testing.T) {
	ctx := context.Background()
	r := portForwardResourceFor("http://unused.invalid")
	schema := natPortForwardMapper{}.schema(ctx)

	importWith := func(id string) (*resource.ImportStateResponse, resource_firewall_nat_port_forward.FirewallNatPortForwardModel) {
		resp := &resource.ImportStateResponse{State: tfsdk.State{
			Schema: schema,
			Raw:    tftypes.NewValue(schema.Type().TerraformType(ctx), nil),
		}}
		r.ImportState(ctx, resource.ImportStateRequest{ID: id}, resp)
		var m resource_firewall_nat_port_forward.FirewallNatPortForwardModel
		if !resp.Diagnostics.HasError() {
			resp.Diagnostics.Append(resp.State.Get(ctx, &m)...)
		}
		return resp, m
	}

	resp, m := importWith("nat_5f3a1c2b4d6e70.12345678")
	if resp.Diagnostics.HasError() {
		t.Fatalf("import by key: %v", resp.Diagnostics)
	}
	if m.AssociatedRuleId.ValueString() != "nat_5f3a1c2b4d6e70.12345678" || !m.Id.IsNull() {
		t.Errorf("import by key: associated_rule_id = %v, id = %v", m.AssociatedRuleId, m.Id)
	}

	resp, m = importWith("3")
	if resp.Diagnostics.HasError() {
		t.Fatalf("import by id: %v", resp.Diagnostics)
	}
	if m.Id.ValueInt64() != 3 || !m.AssociatedRuleId.IsNull() {
		t.Errorf("import by id: id = %v, associated_rule_id = %v", m.Id, m.AssociatedRuleId)
	}
}
