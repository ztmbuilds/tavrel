package api

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ztmbuilds/tavrel/internal/jsonvalue"
	"github.com/ztmbuilds/tavrel/internal/store"
)

const testBaseMS int64 = 1_700_000_000_000

func testTime(offsetMS int64) time.Time {
	return time.UnixMilli(testBaseMS + offsetMS)
}

func testMS(t time.Time) int64 {
	return t.Sub(testTime(0)).Milliseconds()
}

func testNode(spanID, domain string, startMS, endMS int64, children ...*spanNode) *spanNode {
	start := testTime(startMS)
	end := testTime(endMS)
	return &spanNode{
		Span: store.Span{
			SpanID:    spanID,
			StartTime: start,
			EndTime:   end,
		},
		Children:          children,
		Domain:            domain,
		AdjustedStartTime: start,
		AdjustedEndTime:   end,
	}
}

func testEvent(name string, atMS int64) store.Event {
	return store.Event{Time: testTime(atMS), Name: name}
}

func withEvents(n *spanNode, events ...store.Event) *spanNode {
	n.Span.Events = events
	n.AdjustedEvents = append([]store.Event(nil), events...)
	return n
}

func testSpan(spanID, parentSpanID string, resourceID, startMS, endMS int64) store.Span {
	return store.Span{
		SpanID:       spanID,
		ParentSpanID: parentSpanID,
		ResourceID:   resourceID,
		StartTime:    testTime(startMS),
		EndTime:      testTime(endMS),
	}
}

func collectNodes(roots []*spanNode) []*spanNode {
	queue := append([]*spanNode(nil), roots...)
	var all []*spanNode
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		all = append(all, n)
		queue = append(queue, n.Children...)
	}
	return all
}

func spanIDs(nodes []*spanNode) []string {
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = n.Span.SpanID
	}
	return ids
}

func eventTimesEqual(a, b []store.Event) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Time.Equal(b[i].Time) {
			return false
		}
	}
	return true
}

func TestCalculateClockSkew(t *testing.T) {
	cases := []struct {
		name         string
		parent       [2]int64
		child        [2]int64
		wantShift    time.Duration
		wantAdjusted [2]int64
		parentShift  time.Duration
	}{
		{"child touches boundaries", [2]int64{100, 200}, [2]int64{100, 200}, 0, [2]int64{100, 200}, 0},
		{"child starts before parent", [2]int64{100, 200}, [2]int64{90, 150}, 30 * time.Millisecond, [2]int64{120, 180}, 0},
		{"child entirely before parent", [2]int64{100, 200}, [2]int64{0, 50}, 125 * time.Millisecond, [2]int64{125, 175}, 0},
		{"child longer than parent", [2]int64{100, 200}, [2]int64{90, 250}, 10 * time.Millisecond, [2]int64{100, 260}, 0},
		{"child same length but offset", [2]int64{100, 200}, [2]int64{110, 210}, -10 * time.Millisecond, [2]int64{100, 200}, 0},
		{"zero duration parent", [2]int64{100, 100}, [2]int64{90, 110}, 10 * time.Millisecond, [2]int64{100, 120}, 0},
		{"child inside already adjusted parent", [2]int64{100, 200}, [2]int64{1100, 1200}, 0, [2]int64{1100, 1200}, 1000 * time.Millisecond},
		{"child inside raw but outside adjusted parent", [2]int64{100, 200}, [2]int64{120, 180}, 1000 * time.Millisecond, [2]int64{1120, 1180}, 1000 * time.Millisecond},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := testNode("parent", "d1", tc.parent[0], tc.parent[1])
			parent.AdjustedStartTime = parent.Span.StartTime.Add(tc.parentShift)
			parent.AdjustedEndTime = parent.Span.EndTime.Add(tc.parentShift)
			child := testNode("child", "d2", tc.child[0], tc.child[1])

			shift, note := calculateClockSkew(parent, child)
			if shift != tc.wantShift {
				t.Fatalf("shift = %s, want %s", shift, tc.wantShift)
			}

			child.AdjustedStartTime = child.Span.StartTime.Add(shift)
			child.AdjustedEndTime = child.Span.EndTime.Add(shift)

			if !child.AdjustedStartTime.Equal(testTime(tc.wantAdjusted[0])) || !child.AdjustedEndTime.Equal(testTime(tc.wantAdjusted[1])) {
				t.Errorf("adjusted window = [%d,%d], want [%d,%d]",
					testMS(child.AdjustedStartTime), testMS(child.AdjustedEndTime), tc.wantAdjusted[0], tc.wantAdjusted[1])
			}

			if got, want := child.AdjustedEndTime.Sub(child.AdjustedStartTime), child.Span.EndTime.Sub(child.Span.StartTime); got != want {
				t.Errorf("adjusted duration = %s, want %s", got, want)
			}

			childDuration := child.Span.EndTime.Sub(child.Span.StartTime)
			parentDuration := parent.AdjustedEndTime.Sub(parent.AdjustedStartTime)

			if childDuration > parentDuration {
				if !child.AdjustedStartTime.Equal(parent.AdjustedStartTime) {
					t.Errorf("child longer than parent starts at %d, want aligned with parent start %d",
						testMS(child.AdjustedStartTime), testMS(parent.AdjustedStartTime))
				}
			} else if child.AdjustedStartTime.Before(parent.AdjustedStartTime) || child.AdjustedEndTime.After(parent.AdjustedEndTime) {
				t.Errorf("adjusted child [%d,%d] is outside parent [%d,%d]",
					testMS(child.AdjustedStartTime), testMS(child.AdjustedEndTime),
					testMS(parent.AdjustedStartTime), testMS(parent.AdjustedEndTime))
			}

			if shift == 0 && note != "" {
				t.Errorf("note = %q, want empty when no shift", note)
			}
			if shift != 0 && note == "" {
				t.Error("note is empty, want an explanation for a shifted pair")
			}
		})
	}
}

type adjustTraceCase struct {
	name                   string
	roots                  []*spanNode
	wantShift              map[string]time.Duration
	wantAdjustedEventTimes map[string][]int64
}

func adjustTraceCases() []adjustTraceCase {
	return []adjustTraceCase{
		{
			name: "same domain violation is left alone",
			roots: []*spanNode{
				testNode("root", "d1", 0, 1000,
					testNode("child", "d1", -100, 100),
				),
			},
			wantShift: map[string]time.Duration{"root": 0, "child": 0},
		},
		{
			name: "cross domain violation is corrected",
			roots: []*spanNode{
				testNode("root", "d1", 0, 1000,
					withEvents(testNode("child", "d2", -100, 100), testEvent("attempt", -50), testEvent("ok", 0)),
				),
			},
			wantShift:              map[string]time.Duration{"root": 0, "child": 500 * time.Millisecond},
			wantAdjustedEventTimes: map[string][]int64{"child": {450, 500}},
		},
		{
			// The grandchild sits inside the middle span's raw window, so a raw
			// parent comparison would leave it unshifted.
			name: "three levels all different domains use adjusted parent",
			roots: []*spanNode{
				testNode("root", "d1", 0, 1000,
					testNode("mid", "d2", 900, 1400,
						testNode("grand", "d3", 1000, 1200),
					),
				),
			},
			wantShift: map[string]time.Duration{
				"root":  0,
				"mid":   -650 * time.Millisecond,
				"grand": -600 * time.Millisecond,
			},
		},
		{
			name: "shared domain chain inherits corrected shift",
			roots: []*spanNode{
				testNode("root", "d1", 0, 2000,
					testNode("mid", "d2", 2200, 2600,
						testNode("child", "d2", 2300, 2500,
							withEvents(testNode("grand", "d2", 2400, 2450), testEvent("done", 2420)),
						),
					),
				),
			},
			wantShift: map[string]time.Duration{
				"root":  0,
				"mid":   -1400 * time.Millisecond,
				"child": -1400 * time.Millisecond,
				"grand": -1400 * time.Millisecond,
			},
			wantAdjustedEventTimes: map[string][]int64{"grand": {1020}},
		},
		{
			// C inherits B's shift. D is inside C's raw window but outside its
			// adjusted one, so its own check must produce -905, not 0 or -900.
			name: "mixed inheritance and own correction",
			roots: []*spanNode{
				testNode("a", "d1", 0, 1000,
					testNode("b", "d2", 1200, 1600,
						testNode("c", "d2", 1500, 1550,
							testNode("d", "d3", 1520, 1540),
						),
					),
				),
			},
			wantShift: map[string]time.Duration{
				"a": 0,
				"b": -900 * time.Millisecond,
				"c": -900 * time.Millisecond,
				"d": -905 * time.Millisecond,
			},
		},
		{
			name: "siblings are evaluated independently",
			roots: []*spanNode{
				testNode("parent", "d1", 0, 1000,
					testNode("shifted", "d2", -100, 100),
					testNode("within", "d2", 100, 300),
				),
			},
			wantShift: map[string]time.Duration{
				"parent":  0,
				"shifted": 500 * time.Millisecond,
				"within":  0,
			},
		},
		{
			name: "multiple roots are adjusted separately",
			roots: []*spanNode{
				testNode("r1", "d1", 0, 100,
					testNode("c1", "d2", 200, 250),
				),
				testNode("r2", "d1", 0, 100,
					testNode("c2", "d2", 20, 80),
				),
			},
			wantShift: map[string]time.Duration{
				"r1": 0,
				"c1": -175 * time.Millisecond,
				"r2": 0,
				"c2": 0,
			},
		},
		{
			name: "longer than parent child aligns starts",
			roots: []*spanNode{
				testNode("root", "d1", 0, 100,
					withEvents(testNode("child", "d2", 90, 250), testEvent("mark", 100)),
				),
			},
			wantShift:              map[string]time.Duration{"root": 0, "child": -90 * time.Millisecond},
			wantAdjustedEventTimes: map[string][]int64{"child": {10}},
		},
	}
}

func TestAdjustTrace(t *testing.T) {
	for _, tc := range adjustTraceCases() {
		t.Run(tc.name, func(t *testing.T) {
			all := collectNodes(tc.roots)
			if len(all) != len(tc.wantShift) {
				t.Fatalf("collected %d nodes, want %d", len(all), len(tc.wantShift))
			}

			adjustTrace(tc.roots)

			for _, n := range all {
				id := n.Span.SpanID

				wantShift, ok := tc.wantShift[id]
				if !ok {
					t.Fatalf("unexpected span %q", id)
				}
				if n.Shift != wantShift {
					t.Errorf("%s shift = %s, want %s", id, n.Shift, wantShift)
				}

				wantStart := n.Span.StartTime.Add(wantShift)
				wantEnd := n.Span.EndTime.Add(wantShift)
				if !n.AdjustedStartTime.Equal(wantStart) || !n.AdjustedEndTime.Equal(wantEnd) {
					t.Errorf("%s adjusted window = [%d,%d], want [%d,%d]",
						id, testMS(n.AdjustedStartTime), testMS(n.AdjustedEndTime), testMS(wantStart), testMS(wantEnd))
				}

				wantEventTimes := tc.wantAdjustedEventTimes[id]
				if len(n.AdjustedEvents) != len(wantEventTimes) {
					t.Errorf("%s has %d adjusted events, want %d", id, len(n.AdjustedEvents), len(wantEventTimes))
				}
				for i := 0; i < len(wantEventTimes) && i < len(n.AdjustedEvents); i++ {
					if !n.AdjustedEvents[i].Time.Equal(testTime(wantEventTimes[i])) {
						t.Errorf("%s adjusted event %d time = %d, want %d",
							id, i, testMS(n.AdjustedEvents[i].Time), wantEventTimes[i])
					}
				}
			}
		})
	}
}

func TestAdjustTraceSortsChildrenByAdjustedStart(t *testing.T) {
	root := testNode("root", "d1", 0, 1000,
		testNode("raw-earlier", "d3", 300, 400),
		testNode("raw-later", "d2", 900, 1400),
	)

	adjustTrace([]*spanNode{root})

	if got, want := spanIDs(root.Children), []string{"raw-later", "raw-earlier"}; !slices.Equal(got, want) {
		t.Fatalf("child order = %v, want %v", got, want)
	}
}

func TestAdjustTraceDeepChain(t *testing.T) {
	const depth = 10_000

	root := withEvents(testNode("span-0", "root-domain", 0, 20_000), testEvent("mark", 0))
	parent := root
	for i := 1; i < depth; i++ {
		node := withEvents(
			testNode(fmt.Sprintf("span-%d", i), "chain-domain", int64(20_000+i), int64(40_000-i)),
			testEvent("mark", int64(20_000+i)),
		)
		parent.Children = []*spanNode{node}
		parent = node
	}
	roots := []*spanNode{root}

	adjustTrace(roots)

	all := collectNodes(roots)
	if len(all) != depth {
		t.Fatalf("adjusted %d nodes, want %d", len(all), depth)
	}

	const wantShift = -20_000 * time.Millisecond
	for i, n := range all {
		if i == 0 {
			if n.Shift != 0 {
				t.Fatalf("%s root shift = %s, want 0", n.Span.SpanID, n.Shift)
			}
			if len(n.AdjustedEvents) != 1 || !n.AdjustedEvents[0].Time.Equal(n.Span.StartTime) {
				t.Fatalf("%s root event did not stay raw", n.Span.SpanID)
			}
			continue
		}
		if n.Shift != wantShift {
			t.Fatalf("%s shift = %s, want %s", n.Span.SpanID, n.Shift, wantShift)
		}
		if !n.AdjustedStartTime.Equal(testTime(int64(i))) || !n.AdjustedEndTime.Equal(testTime(int64(20_000-i))) {
			t.Fatalf("%s adjusted window = [%d,%d], want [%d,%d]",
				n.Span.SpanID, testMS(n.AdjustedStartTime), testMS(n.AdjustedEndTime), i, 20_000-i)
		}
		if len(n.AdjustedEvents) != 1 || !n.AdjustedEvents[0].Time.Equal(n.AdjustedStartTime) {
			t.Fatalf("%s adjusted event did not follow the span shift", n.Span.SpanID)
		}
	}
}

func TestAdjustTraceInvariants(t *testing.T) {
	for _, tc := range adjustTraceCases() {
		t.Run(tc.name, func(t *testing.T) {
			all := collectNodes(tc.roots)
			raw := make(map[string][2]time.Time, len(all))
			rawEvents := make(map[string][]store.Event, len(all))
			for _, n := range all {
				raw[n.Span.SpanID] = [2]time.Time{n.Span.StartTime, n.Span.EndTime}
				rawEvents[n.Span.SpanID] = append([]store.Event(nil), n.Span.Events...)
			}

			adjustTrace(tc.roots)

			t.Run("raw data untouched", func(t *testing.T) {
				for _, n := range all {
					want := raw[n.Span.SpanID]
					if !n.Span.StartTime.Equal(want[0]) || !n.Span.EndTime.Equal(want[1]) {
						t.Errorf("%s raw window = [%d,%d], want [%d,%d]",
							n.Span.SpanID, testMS(n.Span.StartTime), testMS(n.Span.EndTime), testMS(want[0]), testMS(want[1]))
					}

					wantEvents := rawEvents[n.Span.SpanID]
					if len(n.Span.Events) != len(wantEvents) {
						t.Errorf("%s has %d raw events, want %d", n.Span.SpanID, len(n.Span.Events), len(wantEvents))
						continue
					}
					for i := range wantEvents {
						if !n.Span.Events[i].Time.Equal(wantEvents[i].Time) || n.Span.Events[i].Name != wantEvents[i].Name {
							t.Errorf("%s raw event %d changed", n.Span.SpanID, i)
						}
					}
				}
			})

			t.Run("adjusted geometry preserved", func(t *testing.T) {
				for _, n := range all {
					if got, want := n.AdjustedEndTime.Sub(n.AdjustedStartTime), n.Span.EndTime.Sub(n.Span.StartTime); got != want {
						t.Errorf("%s adjusted duration = %s, want %s", n.Span.SpanID, got, want)
					}

					if len(n.AdjustedEvents) != len(n.Span.Events) {
						t.Errorf("%s has %d adjusted events for %d raw events",
							n.Span.SpanID, len(n.AdjustedEvents), len(n.Span.Events))
						continue
					}
					for i := range n.Span.Events {
						rawOffset := n.Span.Events[i].Time.Sub(n.Span.StartTime)
						adjustedOffset := n.AdjustedEvents[i].Time.Sub(n.AdjustedStartTime)
						if rawOffset != adjustedOffset {
							t.Errorf("%s event %d offset = %s, want %s",
								n.Span.SpanID, i, adjustedOffset, rawOffset)
						}
					}
				}
			})

			t.Run("cross-domain children within parent", func(t *testing.T) {
				for _, parent := range all {
					for _, child := range parent.Children {
						if parent.Domain == child.Domain {
							continue
						}
						childDuration := child.Span.EndTime.Sub(child.Span.StartTime)
						parentDuration := parent.AdjustedEndTime.Sub(parent.AdjustedStartTime)
						if childDuration > parentDuration {
							continue
						}
						if child.AdjustedStartTime.Before(parent.AdjustedStartTime) || child.AdjustedEndTime.After(parent.AdjustedEndTime) {
							t.Errorf("%s adjusted [%d,%d] outside parent %s adjusted [%d,%d]",
								child.Span.SpanID, testMS(child.AdjustedStartTime), testMS(child.AdjustedEndTime),
								parent.Span.SpanID, testMS(parent.AdjustedStartTime), testMS(parent.AdjustedEndTime))
						}
					}
				}
			})

			t.Run("repeat adjustment is stable", func(t *testing.T) {
				before := make(map[string][2]time.Time, len(all))
				beforeEvents := make(map[string][]store.Event, len(all))
				shifts := make(map[string]time.Duration, len(all))
				for _, n := range all {
					before[n.Span.SpanID] = [2]time.Time{n.AdjustedStartTime, n.AdjustedEndTime}
					beforeEvents[n.Span.SpanID] = append([]store.Event(nil), n.AdjustedEvents...)
					shifts[n.Span.SpanID] = n.Shift
				}

				adjustTrace(tc.roots)

				for _, n := range all {
					want := before[n.Span.SpanID]
					if !n.AdjustedStartTime.Equal(want[0]) || !n.AdjustedEndTime.Equal(want[1]) {
						t.Errorf("%s adjusted window changed on repeat call: [%d,%d], want [%d,%d]",
							n.Span.SpanID, testMS(n.AdjustedStartTime), testMS(n.AdjustedEndTime), testMS(want[0]), testMS(want[1]))
					}
					if n.Shift != shifts[n.Span.SpanID] {
						t.Errorf("%s shift changed on repeat call: %s, want %s", n.Span.SpanID, n.Shift, shifts[n.Span.SpanID])
					}
					if !eventTimesEqual(n.AdjustedEvents, beforeEvents[n.Span.SpanID]) {
						t.Errorf("%s adjusted events changed on repeat call", n.Span.SpanID)
					}
				}
			})

		})
	}
}

func TestClockDomain(t *testing.T) {
	cases := []struct {
		name       string
		resourceID int64
		attrs      jsonvalue.Attributes
		want       string
	}{
		{
			name:       "host.id only",
			resourceID: 1,
			attrs:      jsonvalue.Attributes{"host.id": jsonvalue.String("host-1")},
			want:       "host.id=host-1",
		},
		{
			name:       "host.ip only",
			resourceID: 1,
			attrs:      jsonvalue.Attributes{"host.ip": jsonvalue.String("10.0.0.1")},
			want:       "host.ip=10.0.0.1",
		},
		{
			name:       "host.name only",
			resourceID: 1,
			attrs:      jsonvalue.Attributes{"host.name": jsonvalue.String("web-1")},
			want:       "host.name=web-1",
		},
		{
			name:       "host.name ignores resource ID",
			resourceID: 2,
			attrs:      jsonvalue.Attributes{"host.name": jsonvalue.String("web-1")},
			want:       "host.name=web-1",
		},
		{
			name:       "host.id beats host.ip and host.name",
			resourceID: 1,
			attrs: jsonvalue.Attributes{
				"host.id":   jsonvalue.String("host-1"),
				"host.ip":   jsonvalue.String("10.0.0.1"),
				"host.name": jsonvalue.String("web-1"),
			},
			want: "host.id=host-1",
		},
		{
			name:       "host.ip beats host.name",
			resourceID: 1,
			attrs: jsonvalue.Attributes{
				"host.ip":   jsonvalue.String("10.0.0.1"),
				"host.name": jsonvalue.String("web-1"),
			},
			want: "host.ip=10.0.0.1",
		},
		{
			name:       "non-string host.id falls through to host.ip",
			resourceID: 1,
			attrs: jsonvalue.Attributes{
				"host.id": jsonvalue.Int(42),
				"host.ip": jsonvalue.String("10.0.0.1"),
			},
			want: "host.ip=10.0.0.1",
		},
		{
			name:       "non-string host attributes fall back to resource",
			resourceID: 9,
			attrs: jsonvalue.Attributes{
				"host.id":   jsonvalue.Int(42),
				"host.ip":   jsonvalue.Bool(true),
				"host.name": jsonvalue.Null(),
			},
			want: "resource=9",
		},
		{
			name:       "no attributes fall back to resource",
			resourceID: 7,
			attrs:      nil,
			want:       "resource=7",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clockDomain(tc.resourceID, tc.attrs); got != tc.want {
				t.Errorf("clockDomain(%d, %v) = %q, want %q", tc.resourceID, tc.attrs, got, tc.want)
			}
		})
	}
}

func TestBuildTraceTreeEmpty(t *testing.T) {
	roots, all := buildTraceTree(nil, nil)
	if len(roots) != 0 || len(all) != 0 {
		t.Fatalf("buildTraceTree(nil) = %d roots, %d nodes, want none", len(roots), len(all))
	}
}

func TestBuildTraceTreeDuplicateSpanIDs(t *testing.T) {
	spans := []store.Span{
		testSpan("dup", "", 1, 0, 100),
		testSpan("dup", "", 1, 500, 600),
	}

	roots, all := buildTraceTree(spans, nil)
	if len(all) != 1 {
		t.Fatalf("got %d nodes, want 1", len(all))
	}
	if len(roots) != 1 || roots[0] != all[0] {
		t.Fatalf("got %d roots, want the single kept node as root", len(roots))
	}
	if !all[0].Span.StartTime.Equal(testTime(0)) || !all[0].Span.EndTime.Equal(testTime(100)) {
		t.Errorf("kept span window = [%d,%d], want the first span [0,100]",
			testMS(all[0].Span.StartTime), testMS(all[0].Span.EndTime))
	}
}

func TestBuildTraceTreeRootFallbacks(t *testing.T) {
	t.Run("self-parent is a root", func(t *testing.T) {
		roots, all := buildTraceTree([]store.Span{testSpan("self", "self", 1, 0, 10)}, nil)
		if len(all) != 1 {
			t.Fatalf("got %d nodes, want 1", len(all))
		}
		if len(roots) != 1 || roots[0].Span.SpanID != "self" {
			t.Fatalf("got %d roots, want self as the only root", len(roots))
		}
		if len(roots[0].Children) != 0 {
			t.Errorf("self-parent has %d children, want none", len(roots[0].Children))
		}
	})

	t.Run("missing parent is a root", func(t *testing.T) {
		roots, all := buildTraceTree([]store.Span{testSpan("orphan", "missing", 1, 0, 10)}, nil)
		if len(all) != 1 {
			t.Fatalf("got %d nodes, want 1", len(all))
		}
		if len(roots) != 1 || roots[0].Span.SpanID != "orphan" {
			t.Fatalf("got %d roots, want orphan as the only root", len(roots))
		}
	})
}

func reversedSpans(spans []store.Span) []store.Span {
	out := make([]store.Span, len(spans))
	for i, span := range spans {
		out[len(spans)-1-i] = span
	}
	return out
}

func TestBuildTraceTreeSortsRootsAndChildren(t *testing.T) {
	base := []store.Span{
		testSpan("root", "", 1, 0, 100),
		testSpan("b", "root", 1, 20, 30),
		testSpan("a", "root", 1, 10, 15),
		testSpan("c", "root", 1, 10, 25),
		testSpan("r2", "", 1, 5, 10),
		testSpan("r1", "", 1, 5, 10),
		testSpan("r3", "", 1, 30, 40),
	}
	wantRoots := []string{"root", "r1", "r2", "r3"}
	wantChildren := []string{"a", "c", "b"}

	orders := [][]store.Span{
		base,
		reversedSpans(base),
	}

	for i, spans := range orders {
		t.Run(fmt.Sprintf("input order %d", i), func(t *testing.T) {
			roots, all := buildTraceTree(spans, nil)
			if len(all) != len(base) {
				t.Fatalf("got %d nodes, want %d", len(all), len(base))
			}
			if got := spanIDs(roots); !slices.Equal(got, wantRoots) {
				t.Errorf("root order = %v, want %v", got, wantRoots)
			}

			var root *spanNode
			for _, n := range all {
				if n.Span.SpanID == "root" {
					root = n
					break
				}
			}
			if root == nil {
				t.Fatal("root node not found")
			}
			if got := spanIDs(root.Children); !slices.Equal(got, wantChildren) {
				t.Errorf("child order = %v, want %v", got, wantChildren)
			}
		})
	}
}

func TestBuildTraceTreeInitializesNodes(t *testing.T) {
	attrs := map[int64]jsonvalue.Attributes{
		1: {"host.id": jsonvalue.String("host-a")},
		2: {"host.ip": jsonvalue.String("10.0.0.1")},
	}
	rootSpan := testSpan("root", "", 1, 0, 100)
	rootSpan.Events = []store.Event{testEvent("mark", 50)}
	childSpan := testSpan("child", "root", 2, 10, 50)
	childSpan.Events = []store.Event{testEvent("exception", 20)}
	spans := []store.Span{
		rootSpan,
		childSpan,
		testSpan("grandchild", "child", 3, 20, 30),
	}

	roots, all := buildTraceTree(spans, attrs)
	if len(all) != 3 {
		t.Fatalf("got %d nodes, want 3", len(all))
	}
	if len(roots) != 1 || roots[0].Span.SpanID != "root" {
		t.Fatalf("got %d roots, want root as the only root", len(roots))
	}
	if len(roots[0].Children) != 1 || roots[0].Children[0].Span.SpanID != "child" {
		t.Fatal("root does not have child as its only child")
	}
	if len(roots[0].Children[0].Children) != 1 || roots[0].Children[0].Children[0].Span.SpanID != "grandchild" {
		t.Fatal("child does not have grandchild as its only child")
	}

	wantDomains := map[string]string{
		"root":       "host.id=host-a",
		"child":      "host.ip=10.0.0.1",
		"grandchild": "resource=3",
	}
	for _, n := range all {
		if got := n.Domain; got != wantDomains[n.Span.SpanID] {
			t.Errorf("%s domain = %q, want %q", n.Span.SpanID, got, wantDomains[n.Span.SpanID])
		}
		if n.Shift != 0 {
			t.Errorf("%s shift = %s, want 0", n.Span.SpanID, n.Shift)
		}
		if n.Note != "" {
			t.Errorf("%s note = %q, want empty", n.Span.SpanID, n.Note)
		}
		if !n.AdjustedStartTime.Equal(n.Span.StartTime) || !n.AdjustedEndTime.Equal(n.Span.EndTime) {
			t.Errorf("%s adjusted window = [%d,%d], want raw [%d,%d]",
				n.Span.SpanID, testMS(n.AdjustedStartTime), testMS(n.AdjustedEndTime),
				testMS(n.Span.StartTime), testMS(n.Span.EndTime))
		}
		if len(n.AdjustedEvents) != len(n.Span.Events) {
			t.Errorf("%s has %d adjusted events for %d raw events", n.Span.SpanID, len(n.AdjustedEvents), len(n.Span.Events))
			continue
		}
		for i := range n.Span.Events {
			if !n.AdjustedEvents[i].Time.Equal(n.Span.Events[i].Time) {
				t.Errorf("%s adjusted event %d = %d, want raw %d",
					n.Span.SpanID, i, testMS(n.AdjustedEvents[i].Time), testMS(n.Span.Events[i].Time))
			}
		}
	}
}
