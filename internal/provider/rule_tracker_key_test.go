package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/laurigates/terraform-provider-pfsense/internal/provider/resource_firewall_rule"
)

// fakeRuleBox serves firewall rules by positional id, each carrying a stable
// tracker. Its list endpoint fails the test: on pfSense it hangs.
type fakeRuleBox struct {
	trackers []int64
	reads    int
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
			b.reads++
			i, err := strconv.Atoi(r.URL.Query().Get("id"))
			if err != nil || i < 0 || i >= len(b.trackers) {
				write(http.StatusNotFound, []any{})
				return
			}
			obj := map[string]any{"id": i, "tracker": b.trackers[i], "type": "pass"}
			if b.trackers[i] == 0 {
				delete(obj, "tracker") // a payload without a tracker
			}
			write(http.StatusOK, obj)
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
		stateID   int64
		tracker   *int64
		wantID    int64
		wantGone  bool
		wantReads int
	}{
		{"id still holds the tracker", []int64{10, 20, 30}, 2, ptr(30), 2, false, 1},
		{"earlier rule deleted, rule moved down", []int64{10, 30, 40}, 2, ptr(30), 1, false, 2},
		{"rule inserted before, rule moved up", []int64{5, 10, 20, 30}, 2, ptr(30), 3, false, 3},
		{"last rule moved below a shrunken end", []int64{30, 10}, 3, ptr(30), 0, false, 4},
		{"tracker gone", []int64{10, 20}, 1, ptr(30), 0, true, 3},
		{"import by id, no tracker yet", []int64{10, 20, 30}, 1, nil, 1, false, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			box := &fakeRuleBox{trackers: tc.live}
			server := httptest.NewServer(box.handler(t))
			defer server.Close()

			id, data, err := ruleResourceFor(server.URL).resolve(context.Background(), ruleState(ptr(tc.stateID), tc.tracker))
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
			if box.reads != tc.wantReads {
				t.Errorf("reads = %d, want %d", box.reads, tc.wantReads)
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
}

func TestResolveRuleWithoutIDNeverListsRules(t *testing.T) {
	box := &fakeRuleBox{trackers: []int64{10}}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()

	_, _, err := ruleResourceFor(server.URL).resolve(context.Background(), ruleState(nil, ptr(10)))
	if err == nil || errors.Is(err, errObjectGone) {
		t.Fatalf("err = %v, want an import-by-id error", err)
	}
	if box.reads != 0 {
		t.Errorf("reads = %d, want 0", box.reads)
	}
}
