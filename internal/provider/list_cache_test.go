package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Tofu looks rules up in parallel, and the box serves one list in seconds:
// concurrent lookups must wait on one list request.
func TestConcurrentLookupsShareOneListRequest(t *testing.T) {
	const n = 20
	trackers := make([]int64, n)
	for i := range trackers {
		trackers[i] = int64(1000 + i)
	}
	box := &fakeRuleBox{trackers: trackers, listDelay: 200 * time.Millisecond}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()
	r := ruleResourceFor(server.URL)

	var wg sync.WaitGroup
	for i := range trackers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, _, err := r.resolve(context.Background(), ruleState(nil, ptr(trackers[i])))
			if err != nil {
				t.Errorf("tracker %d: %v", trackers[i], err)
				return
			}
			if id != int64(i) {
				t.Errorf("tracker %d: id = %d, want %d", trackers[i], id, i)
			}
		}(i)
	}
	wg.Wait()

	if _, lists := box.counts(); lists != 1 {
		t.Errorf("list requests = %d, want 1", lists)
	}
}

// The list is kept for later lookups in the same process.
func TestLaterLookupsReuseTheList(t *testing.T) {
	box := &fakeRuleBox{trackers: []int64{10, 20, 30}}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()
	r := ruleResourceFor(server.URL)

	for i, tracker := range []int64{10, 20, 30, 20} {
		if _, _, err := r.resolve(context.Background(), ruleState(nil, ptr(tracker))); err != nil {
			t.Fatalf("lookup %d: %v", i, err)
		}
	}
	if _, lists := box.counts(); lists != 1 {
		t.Errorf("list requests = %d, want 1", lists)
	}
}

// A cached list is only a hint. When the rule moved since the list was
// fetched, the read by id disagrees, and one fresh list resolves it.
func TestStaleCachedListIsRefetchedOnce(t *testing.T) {
	cases := []struct {
		name      string
		before    []int64
		after     []int64
		tracker   int64
		wantID    int64
		wantGone  bool
		wantLists int
	}{
		{"id past the end (404)", []int64{10, 20, 30}, []int64{10, 30}, 30, 1, false, 2},
		{"id holds another rule", []int64{10, 20, 30}, []int64{10, 30, 20}, 20, 2, false, 2},
		{"rule created after the list", []int64{10, 20}, []int64{10, 20, 30}, 30, 2, false, 2},
		{"rule deleted after the list", []int64{10, 20, 30}, []int64{10, 20}, 30, 0, true, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			box := &fakeRuleBox{trackers: tc.before}
			server := httptest.NewServer(box.handler(t))
			defer server.Close()
			r := ruleResourceFor(server.URL)

			// Seed the cache.
			if _, _, err := r.resolve(context.Background(), ruleState(nil, ptr(tc.before[0]))); err != nil {
				t.Fatalf("seed: %v", err)
			}
			box.set(tc.after)

			id, _, err := r.resolve(context.Background(), ruleState(nil, ptr(tc.tracker)))
			if tc.wantGone {
				if !errors.Is(err, errObjectGone) {
					t.Fatalf("err = %v, want errObjectGone", err)
				}
			} else if err != nil || id != tc.wantID {
				t.Fatalf("id = %d, err = %v, want id %d", id, err, tc.wantID)
			}
			if _, lists := box.counts(); lists != tc.wantLists {
				t.Errorf("list requests = %d, want %d", lists, tc.wantLists)
			}
		})
	}
}

// A list fetched by the lookup itself is not fetched again when it disagrees
// with the read: that is a change in flight, reported as such.
func TestFreshListMismatchIsNotRetried(t *testing.T) {
	box := &fakeAliasBox{names: []string{"a", "b", "c"}, dropAfterList: true}
	server := httptest.NewServer(box.handler(t))
	defer server.Close()

	_, _, err := aliasResourceFor(server.URL).resolve(context.Background(), aliasState(nil, "c"))
	if err == nil || errors.Is(err, errObjectGone) {
		t.Fatalf("err = %v, want a moved-while-looking-up error", err)
	}
	if box.listCalls != 1 {
		t.Errorf("list requests = %d, want 1", box.listCalls)
	}
}

// A write to the endpoint drops the cached list: the next lookup fetches a
// list that includes the write, so the id it returns needs no second read.
func TestWriteInvalidatesTheList(t *testing.T) {
	box := &deletingAliasBox{names: []string{"a", "b", "c"}}
	server := httptest.NewServer(box.handler())
	defer server.Close()
	r := aliasResourceFor(server.URL)
	ctx := context.Background()

	if _, _, err := r.resolve(ctx, aliasState(nil, "c")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	resp := &resource.DeleteResponse{}
	r.Delete(ctx, aliasDeleteRequest(t, 1, "b"), resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", resp.Diagnostics)
	}

	box.mu.Lock()
	readsBefore, listsBefore := box.reads, box.listCalls
	box.mu.Unlock()
	id, _, err := r.resolve(ctx, aliasState(nil, "c"))
	if err != nil || id != 1 {
		t.Fatalf("id = %d, err = %v, want 1", id, err)
	}
	box.mu.Lock()
	reads, lists := box.reads-readsBefore, box.listCalls-listsBefore
	box.mu.Unlock()
	if lists != 1 || reads != 1 {
		t.Errorf("after the write: %d list requests and %d reads, want 1 and 1 (a stale list costs a failed read and a second list)", lists, reads)
	}
}

// A failed list request is not kept: the next lookup tries again.
func TestListErrorIsNotCached(t *testing.T) {
	var c listCache
	calls := 0
	fetch := func(context.Context) (json.RawMessage, error) {
		calls++
		if calls == 1 {
			return nil, fmt.Errorf("boom")
		}
		return json.RawMessage("[]"), nil
	}
	if _, _, err := c.get(context.Background(), "/l", nil, fetch); err == nil {
		t.Fatal("first get: want an error")
	}
	if _, _, err := c.get(context.Background(), "/l", nil, fetch); err != nil {
		t.Fatalf("second get: %v", err)
	}
	if calls != 2 {
		t.Errorf("fetches = %d, want 2", calls)
	}
}
