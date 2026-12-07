package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/laurigates/terraform-provider-pfsense/internal/provider/resource_firewall_rule"
)

// fakeRuleBox serves firewall rules the way pfSense does: a rule's id is its
// position, so deleting or inserting rules renumbers the rest, while its
// tracker stays. A tracker of 0 stands for a payload without a tracker.
type fakeRuleBox struct {
	mu        sync.Mutex
	trackers  []int64
	reads     int
	listCalls int
	// listDelay slows the list endpoint, as the real box is.
	listDelay time.Duration
}

// set replaces the rules on the box, as a change outside the provider would.
func (b *fakeRuleBox) set(trackers []int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.trackers = trackers
}

func (b *fakeRuleBox) counts() (reads, lists int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reads, b.listCalls
}

func (b *fakeRuleBox) object(i int) map[string]any {
	obj := map[string]any{"id": i, "tracker": b.trackers[i], "type": "pass"}
	if b.trackers[i] == 0 {
		delete(obj, "tracker")
	}
	return obj
}

func (b *fakeRuleBox) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := func(code int, data any) {
			w.WriteHeader(code)
			body, _ := json.Marshal(map[string]any{"code": code, "status": http.StatusText(code), "data": data})
			_, _ = w.Write(body)
		}
		switch r.URL.Path {
		case "/api/v2/firewall/rule":
			b.mu.Lock()
			defer b.mu.Unlock()
			b.reads++
			i, err := strconv.Atoi(r.URL.Query().Get("id"))
			if err != nil || i < 0 || i >= len(b.trackers) {
				write(http.StatusNotFound, []any{})
				return
			}
			write(http.StatusOK, b.object(i))
		case "/api/v2/firewall/rules":
			time.Sleep(b.listDelay)
			b.mu.Lock()
			defer b.mu.Unlock()
			b.listCalls++
			all := make([]any, len(b.trackers))
			for i := range b.trackers {
				all[i] = b.object(i)
			}
			write(http.StatusOK, all)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			write(http.StatusNotFound, []any{})
		}
	})
}

func ruleResourceFor(url string) *envelopeResource[resource_firewall_rule.FirewallRuleModel] {
	return &envelopeResource[resource_firewall_rule.FirewallRuleModel]{
		client: NewClient(url, "test-key", false),
		mapper: firewallRuleMapper{},
	}
}

func ruleState(id *int64, tracker *int64) *resource_firewall_rule.FirewallRuleModel {
	m := &resource_firewall_rule.FirewallRuleModel{Id: types.Int64Null(), Tracker: types.Int64Null()}
	if id != nil {
		m.Id = types.Int64Value(*id)
	}
	if tracker != nil {
		m.Tracker = types.Int64Value(*tracker)
	}
	return m
}

func TestResolveRuleByTracker(t *testing.T) {
	cases := []struct {
		name      string
		live      []int64
		stateID   *int64
		tracker   *int64
		wantID    int64
		wantGone  bool
		wantLists int
	}{
		{"id still holds the tracker", []int64{10, 20, 30}, ptr(2), ptr(30), 2, false, 0},
		{"earlier rule deleted, rule moved down", []int64{10, 30, 40}, ptr(2), ptr(30), 1, false, 1},
		{"rule inserted before, rule moved up", []int64{5, 10, 20, 30}, ptr(2), ptr(30), 3, false, 1},
		{"stored id past a shrunken end", []int64{30, 10}, ptr(3), ptr(30), 0, false, 1},
		{"tracker gone", []int64{10, 20}, ptr(1), ptr(30), 0, true, 1},
		{"import by tracker, no id yet", []int64{10, 20, 30}, nil, ptr(20), 1, false, 1},
		{"import by tracker, tracker gone", []int64{10, 20, 30}, nil, ptr(99), 0, true, 1},
		{"import by id, no tracker yet", []int64{10, 20, 30}, ptr(1), nil, 1, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			box := &fakeRuleBox{trackers: tc.live}
			server := httptest.NewServer(box.handler(t))
			defer server.Close()

			id, data, err := ruleResourceFor(server.URL).resolve(context.Background(), ruleState(tc.stateID, tc.tracker))
			if tc.wantGone {
				if !errors.Is(err, errObjectGone) {
					t.Fatalf("err = %v, want errObjectGone", err)
				}
			} else {
				if err != nil {
					t.Fatalf("resolve: %v", err)
				}
				if id != tc.wantID {
					t.Errorf("id = %d, want %d", id, tc.wantID)
				}
				var got struct{ Tracker int64 }
				_ = json.Unmarshal(data, &got)
				if got.Tracker != tc.live[tc.wantID] {
					t.Errorf("data tracker = %d, want %d", got.Tracker, tc.live[tc.wantID])
				}
			}
			if box.listCalls != tc.wantLists {
				t.Errorf("list calls = %d, want %d", box.listCalls, tc.wantLists)
			}
		})
	}
}

// A rule payload without a tracker is an error, not a mismatch: a mismatch at
// every id would report a live rule gone and drop it from state.
func TestResolveRuleWithoutTrackerInPayloadErrors(t *testing.T) {
	box := &fakeRuleBox{trackers: []int64{10, 0, 30}}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()

	_, _, err := ruleResourceFor(server.URL).resolve(context.Background(), ruleState(ptr(1), ptr(20)))
	if err == nil || errors.Is(err, errObjectGone) {
		t.Fatalf("err = %v, want a missing-tracker error", err)
	}
	if box.listCalls != 0 {
		t.Errorf("list calls = %d, want 0", box.listCalls)
	}
}

// A list entry without a tracker is the same error, found while looking the
// tracker up rather than while checking the stored id.
func TestResolveRuleListEntryWithoutTrackerErrors(t *testing.T) {
	box := &fakeRuleBox{trackers: []int64{10, 0, 30}}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()

	_, _, err := ruleResourceFor(server.URL).resolve(context.Background(), ruleState(nil, ptr(30)))
	if err == nil || errors.Is(err, errObjectGone) {
		t.Fatalf("err = %v, want a missing-tracker error", err)
	}
}

func TestResolveRuleWithoutIDOrTracker(t *testing.T) {
	box := &fakeRuleBox{trackers: []int64{10}}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()

	_, _, err := ruleResourceFor(server.URL).resolve(context.Background(), ruleState(nil, nil))
	if err == nil || errors.Is(err, errObjectGone) {
		t.Fatalf("err = %v, want a lookup error", err)
	}
	if box.listCalls != 0 || box.reads != 0 {
		t.Errorf("requests = %d reads, %d lists, want none", box.reads, box.listCalls)
	}
}

// importState runs the resource's ImportState for importID against an empty
// state and returns the resulting state.
func importState[M any](t *testing.T, r *envelopeResource[M], importID string) (tfsdk.State, diag.Diagnostics) {
	t.Helper()
	ctx := context.Background()
	schema := r.mapper.schema(ctx)
	resp := &resource.ImportStateResponse{State: tfsdk.State{
		Schema: schema,
		Raw:    tftypes.NewValue(schema.Type().TerraformType(ctx), nil),
	}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: importID}, resp)
	return resp.State, resp.Diagnostics
}

func TestImportRule(t *testing.T) {
	cases := []struct {
		name        string
		importID    string
		wantID      types.Int64
		wantTracker types.Int64
		wantErr     bool
	}{
		{"positional id", "3", types.Int64Value(3), types.Int64Null(), false},
		{"tracker", "tracker:1700000001", types.Int64Null(), types.Int64Value(1700000001), false},
		{"tracker zero is still a tracker", "tracker:0", types.Int64Null(), types.Int64Value(0), false},
		{"empty", "", types.Int64Null(), types.Int64Null(), true},
		{"bare word", "web", types.Int64Null(), types.Int64Null(), true},
		{"prefix without number", "tracker:", types.Int64Null(), types.Int64Null(), true},
		{"non-numeric tracker", "tracker:abc", types.Int64Null(), types.Int64Null(), true},
		{"fractional tracker", "tracker:1.5", types.Int64Null(), types.Int64Null(), true},
		{"prefix is case-sensitive", "Tracker:5", types.Int64Null(), types.Int64Null(), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, diags := importState(t, ruleResourceFor("http://unused.invalid"), tc.importID)
			if tc.wantErr {
				if !diags.HasError() {
					t.Fatalf("no error for import id %q", tc.importID)
				}
				return
			}
			if diags.HasError() {
				t.Fatalf("import %q: %v", tc.importID, diags)
			}
			var id, tracker types.Int64
			state.GetAttribute(context.Background(), path.Root("id"), &id)
			state.GetAttribute(context.Background(), path.Root("tracker"), &tracker)
			if !id.Equal(tc.wantID) {
				t.Errorf("id = %v, want %v", id, tc.wantID)
			}
			if !tracker.Equal(tc.wantTracker) {
				t.Errorf("tracker = %v, want %v", tracker, tc.wantTracker)
			}
		})
	}
}

// Alias import keeps its two forms: a numeric id, or the name.
func TestImportAlias(t *testing.T) {
	cases := []struct {
		importID string
		wantID   types.Int64
		wantName types.String
	}{
		{"7", types.Int64Value(7), types.StringNull()},
		{"web_ports", types.Int64Null(), types.StringValue("web_ports")},
	}
	for _, tc := range cases {
		t.Run(tc.importID, func(t *testing.T) {
			state, diags := importState(t, aliasResourceFor("http://unused.invalid"), tc.importID)
			if diags.HasError() {
				t.Fatalf("import %q: %v", tc.importID, diags)
			}
			var id types.Int64
			var name types.String
			state.GetAttribute(context.Background(), path.Root("id"), &id)
			state.GetAttribute(context.Background(), path.Root("name"), &name)
			if !id.Equal(tc.wantID) || !name.Equal(tc.wantName) {
				t.Errorf("id = %v, name = %v, want %v, %v", id, name, tc.wantID, tc.wantName)
			}
		})
	}
	if _, diags := importState(t, aliasResourceFor("http://unused.invalid"), ""); !diags.HasError() {
		t.Error("empty alias import id was accepted")
	}
}

// Importing by tracker and then reading finds the rule's current position
// through the list endpoint and records it as the id.
func TestReadAfterImportByTracker(t *testing.T) {
	box := &fakeRuleBox{trackers: []int64{10, 20, 30}}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()

	r := ruleResourceFor(server.URL)
	state, diags := importState(t, r, "tracker:30")
	if diags.HasError() {
		t.Fatalf("import: %v", diags)
	}
	resp := &resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	var id, tracker types.Int64
	resp.State.GetAttribute(context.Background(), path.Root("id"), &id)
	resp.State.GetAttribute(context.Background(), path.Root("tracker"), &tracker)
	if id.ValueInt64() != 2 || tracker.ValueInt64() != 30 {
		t.Errorf("id = %v, tracker = %v, want 2, 30", id, tracker)
	}
	if box.listCalls != 1 {
		t.Errorf("list calls = %d, want 1", box.listCalls)
	}
}
