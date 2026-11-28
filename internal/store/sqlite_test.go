package store

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ztmbuilds/tavrel/internal/jsonvalue"
)

func openTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func mustResolveResource(t *testing.T, s *SQLiteStore, attributes map[string]any) Resource {
	t.Helper()
	resource, err := s.ResolveResource(context.Background(), mustAttributes(t, attributes))
	if err != nil {
		t.Fatal(err)
	}
	return resource
}

func storeTestTrace(t *testing.T, s *SQLiteStore, resourceID int64, traceID string, ts time.Time) {
	t.Helper()
	trace := Trace{TraceID: traceID, RootService: "svc", RootName: "op", StartTime: ts, EndTime: ts, SpanCount: 1}
	if err := s.StoreTraces(context.Background(), []TraceSpans{{
		Trace: trace,
		Spans: []Span{{SpanID: "span-" + traceID, TraceID: traceID, Service: "svc", Name: "op", StartTime: ts, EndTime: ts, StatusCode: StatusCodeOk, ResourceID: resourceID}},
	}}); err != nil {
		t.Fatal(err)
	}
}

func storeTestLog(t *testing.T, s *SQLiteStore, resourceID int64, traceID, body string, ts time.Time) {
	t.Helper()
	if err := s.StoreLogs(context.Background(), []Log{{
		TraceID: traceID, Timestamp: ts, SeverityNumber: 9, Body: jsonvalue.String(body), Service: "svc", ResourceID: resourceID,
	}}); err != nil {
		t.Fatal(err)
	}
}

func searchTestLogs(t *testing.T, s *SQLiteStore, term string) []Log {
	t.Helper()
	page, err := s.ListLogs(context.Background(), ListLogsOptions{Search: term})
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func assertLogsFTSIntegrity(t *testing.T, s *SQLiteStore) {
	t.Helper()
	if _, err := s.writeDB.Exec(`INSERT INTO logs_fts(logs_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("logs_fts integrity check: %v", err)
	}
}

func mustAttributes(t *testing.T, values map[string]any) jsonvalue.Attributes {
	t.Helper()

	raw, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}

	var attributes jsonvalue.Attributes
	if err := json.Unmarshal(raw, &attributes); err != nil {
		t.Fatal(err)
	}
	return attributes
}

func assertJSON(t *testing.T, got, want any) {
	t.Helper()

	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("got %s, want %s", gotJSON, wantJSON)
	}
}

func TestListFilters(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Now().Add(-time.Hour)

	storeTrace := func(id, service, name string, err bool, offset time.Duration) {
		t.Helper()
		ts := base.Add(offset)
		tr := Trace{
			TraceID:     id,
			RootService: service,
			RootName:    name,
			StartTime:   ts,
			EndTime:     ts,
			SpanCount:   1,
			Error:       err,
		}
		status := StatusCodeOk
		if err {
			status = StatusCodeError
		}
		resource := mustResolveResource(t, s, map[string]any{"service.name": service})
		if e := s.StoreTraces(ctx, []TraceSpans{{
			Trace: tr,
			Spans: []Span{{
				SpanID:     "span-" + id,
				TraceID:    id,
				Service:    service,
				Name:       name,
				StartTime:  ts,
				EndTime:    ts,
				StatusCode: status,
				ResourceID: resource.ID,
			}},
		}}); e != nil {
			t.Fatal(e)
		}
	}
	storeTrace("t1", "svc-a", "GET /a", false, time.Minute)
	storeTrace("t2", "svc-b", "GET /b", true, 2*time.Minute)
	storeTrace("t3", "svc-a", "POST /c", true, 3*time.Minute)

	errTrue := true
	page, err := s.ListTraces(ctx, ListTracesOptions{ErrorFilter: &errTrue})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].TraceID != "t3" || page.Items[1].TraceID != "t2" {
		t.Fatalf("error filter: got %+v", page.Items)
	}

	page, err = s.ListTraces(ctx, ListTracesOptions{
		ListOptions: ListOptions[ListTracesCursor]{Limit: 1},
		Services:    []string{"svc-a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].TraceID != "t3" || !page.HasMore || page.NextCursor == nil {
		t.Fatalf("service filter page 1: %+v hasMore=%v cursor=%v", page.Items, page.HasMore, page.NextCursor)
	}
	page2, err := s.ListTraces(ctx, ListTracesOptions{
		ListOptions: ListOptions[ListTracesCursor]{Limit: 1, Cursor: page.NextCursor},
		Services:    []string{"svc-a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Items) != 1 || page2.Items[0].TraceID != "t1" || page2.HasMore {
		t.Fatalf("service filter page 2: %+v hasMore=%v", page2.Items, page2.HasMore)
	}

	errStatus := StatusCodeError
	spans, err := s.ListSpans(ctx, ListSpansOptions{TraceID: "t2", Status: &errStatus})
	if err != nil {
		t.Fatal(err)
	}
	if len(spans.Items) != 1 || spans.Items[0].SpanID != "span-t2" {
		t.Fatalf("span trace+status filter: %+v", spans.Items)
	}

	resourceA := mustResolveResource(t, s, map[string]any{"service.name": "svc-a"})
	resourceB := mustResolveResource(t, s, map[string]any{"service.name": "svc-b"})
	if err := s.StoreLogs(ctx, []Log{
		{TraceID: "t1", SpanID: "span-t1", Timestamp: base, SeverityNumber: 9, Body: jsonvalue.String("hello"), Service: "svc-a", ResourceID: resourceA.ID},
		{TraceID: "t2", SpanID: "span-t2", Timestamp: base, SeverityNumber: 17, Body: jsonvalue.String("boom"), Service: "svc-b", ResourceID: resourceB.ID},
	}); err != nil {
		t.Fatal(err)
	}
	level := LogLevelError
	logs, err := s.ListLogs(ctx, ListLogsOptions{Level: &level, Search: "boom"})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs.Items) != 1 || logs.Items[0].TraceID != "t2" {
		t.Fatalf("log level+search filter: %+v", logs.Items)
	}
}

func TestListLogsSearch(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	resource := mustResolveResource(t, s, map[string]any{"service.name": "svc"})
	now := time.Now()

	logs := []Log{
		{TraceID: "t-fts-1", Timestamp: now, SeverityNumber: 17, Body: jsonvalue.String("NullPointerException at OrderProcessor.java:42"), Service: "svc", ResourceID: resource.ID},
		{TraceID: "t-fts-2", Timestamp: now, SeverityNumber: 9, Body: jsonvalue.String("discount 10%off today"), Service: "svc", ResourceID: resource.ID},
		{TraceID: "t-fts-3", Timestamp: now, SeverityNumber: 9, Body: jsonvalue.String("plain ok message"), Service: "svc", ResourceID: resource.ID},
		{TraceID: "t-fts-4", Timestamp: now, SeverityNumber: 9, Body: jsonvalue.String(`she said "hi" to me`), Service: "svc", ResourceID: resource.ID},
	}
	if err := s.StoreLogs(ctx, logs); err != nil {
		t.Fatal(err)
	}

	search := func(term string) []Log {
		t.Helper()
		page, err := s.ListLogs(ctx, ListLogsOptions{Search: term})
		if err != nil {
			t.Fatal(err)
		}
		return page.Items
	}

	if got := search("rprocessor"); len(got) != 1 || got[0].TraceID != "t-fts-1" {
		t.Fatalf("mid-word search: %+v", got)
	}
	if got := search("10%off"); len(got) != 1 || got[0].TraceID != "t-fts-2" {
		t.Fatalf("percent literal search: %+v", got)
	}
	// bodies are stored as raw text, so quote characters match literally
	if got := search(`said "hi"`); len(got) != 1 || got[0].TraceID != "t-fts-4" {
		t.Fatalf("quote literal search: %+v", got)
	}
	if got := search("ok"); len(got) != 1 || got[0].TraceID != "t-fts-3" {
		t.Fatalf("short search fallback: %+v", got)
	}
	if got := search("zzz"); len(got) != 0 {
		t.Fatalf("no-match search: %+v", got)
	}

	if _, err := s.writeDB.ExecContext(ctx, `DELETE FROM logs WHERE trace_id = ?`, "t-fts-1"); err != nil {
		t.Fatal(err)
	}
	if got := search("rprocessor"); len(got) != 0 {
		t.Fatalf("search after delete: %+v", got)
	}
}

func TestListLogsBodyRoundTrip(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	resource := mustResolveResource(t, s, map[string]any{"service.name": "svc"})
	now := time.Now()

	floatBody, err := jsonvalue.Float(3.5)
	if err != nil {
		t.Fatal(err)
	}
	bodies := []jsonvalue.Value{
		jsonvalue.String(`{"a":1}`),
		jsonvalue.Int(42),
		jsonvalue.Object(jsonvalue.Attributes{"message": jsonvalue.String("boom")}),
		jsonvalue.Null(),
		jsonvalue.Bool(true),
		floatBody,
		jsonvalue.Array([]jsonvalue.Value{jsonvalue.Int(1), jsonvalue.String("x")}),
		jsonvalue.String(""),
	}
	logs := make([]Log, 0, len(bodies))
	for i, body := range bodies {
		logs = append(logs, Log{
			TraceID:        fmt.Sprintf("t-body-%d", i),
			Timestamp:      now,
			SeverityNumber: 9,
			Body:           body,
			Service:        "svc",
			ResourceID:     resource.ID,
		})
	}
	if err := s.StoreLogs(ctx, logs); err != nil {
		t.Fatal(err)
	}

	for i, want := range bodies {
		page, err := s.ListLogs(ctx, ListLogsOptions{TraceID: fmt.Sprintf("t-body-%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("body %d: got %d logs, want 1", i, len(page.Items))
		}
		assertJSON(t, page.Items[0].Body, want)
	}

	// structured bodies are stored as JSON text and stay searchable
	page, err := s.ListLogs(ctx, ListLogsOptions{Search: "boom"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].TraceID != "t-body-2" {
		t.Fatalf("structured body search: %+v", page.Items)
	}

	// the dashboard read path reconstructs non-string bodies too
	errorBody := jsonvalue.Object(jsonvalue.Attributes{"error": jsonvalue.String("structured failure")})
	if err := s.StoreLogs(ctx, []Log{{
		TraceID:        "t-body-err",
		Timestamp:      now,
		SeverityNumber: 17,
		Body:           errorBody,
		Service:        "svc",
		ResourceID:     resource.ID,
	}}); err != nil {
		t.Fatal(err)
	}
	stats, err := s.GetDashboardStats(ctx, now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, log := range stats.RecentErrorLogs {
		if log.TraceID == "t-body-err" {
			found = true
			assertJSON(t, log.Body, errorBody)
		}
	}
	if !found {
		t.Fatalf("structured error log missing from dashboard: %+v", stats.RecentErrorLogs)
	}
}

func TestDeleteOldDataKeepsLogsSearchInSync(t *testing.T) {
	s := openTestStore(t)
	resource := mustResolveResource(t, s, map[string]any{"service.name": "svc"})
	now := time.Now()

	old := now.Add(-48 * time.Hour)
	fresh := now.Add(-time.Minute)

	storeTestTrace(t, s, resource.ID, "t-retention-old", old)
	storeTestLog(t, s, resource.ID, "t-retention-old", "deleteme retention-check", old)
	storeTestTrace(t, s, resource.ID, "t-retention-fresh", fresh)
	storeTestLog(t, s, resource.ID, "t-retention-fresh", "keepme retention-check", fresh)

	if err := s.DeleteOldData(context.Background(), now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	assertLogsFTSIntegrity(t, s)
	if got := searchTestLogs(t, s, "deleteme"); len(got) != 0 {
		t.Fatalf("old log kept after retention delete: %+v", got)
	}
	if got := searchTestLogs(t, s, "keepme"); len(got) != 1 || got[0].TraceID != "t-retention-fresh" {
		t.Fatalf("fresh log lost after retention delete: %+v", got)
	}
}

func TestDeleteOldDataPrunesOrphanLogs(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	resource := mustResolveResource(t, s, map[string]any{"service.name": "svc"})
	now := time.Now()
	old := now.Add(-48 * time.Hour)

	if err := s.StoreLogs(ctx, []Log{
		{TraceID: "", Timestamp: old, SeverityNumber: 9, Body: jsonvalue.String("staleorphan"), Service: "svc", ResourceID: resource.ID},
		{TraceID: "t-never-stored", Timestamp: old, SeverityNumber: 9, Body: jsonvalue.String("stalemissing"), Service: "svc", ResourceID: resource.ID},
		{TraceID: "", Timestamp: now.Add(-time.Minute), SeverityNumber: 9, Body: jsonvalue.String("freshorphan"), Service: "svc", ResourceID: resource.ID},
	}); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteOldData(ctx, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	assertLogsFTSIntegrity(t, s)
	if got := searchTestLogs(t, s, "staleorphan"); len(got) != 0 {
		t.Fatalf("old log without trace kept: %+v", got)
	}
	if got := searchTestLogs(t, s, "stalemissing"); len(got) != 0 {
		t.Fatalf("old log with missing trace kept: %+v", got)
	}
	if got := searchTestLogs(t, s, "freshorphan"); len(got) != 1 {
		t.Fatalf("fresh log without trace lost: %+v", got)
	}
}

func TestDeleteOldDataLogsFollowTheirTrace(t *testing.T) {
	s := openTestStore(t)
	resource := mustResolveResource(t, s, map[string]any{"service.name": "svc"})
	now := time.Now()

	storeTestTrace(t, s, resource.ID, "t-live", now)
	storeTestLog(t, s, resource.ID, "t-live", "keeplive", now.Add(-48*time.Hour))
	storeTestTrace(t, s, resource.ID, "t-expired", now.Add(-48*time.Hour))
	storeTestLog(t, s, resource.ID, "t-expired", "goeswithtrace", now.Add(-time.Minute))

	if err := s.DeleteOldData(context.Background(), now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	if got := searchTestLogs(t, s, "keeplive"); len(got) != 1 {
		t.Fatalf("log of live trace deleted: %+v", got)
	}
	if got := searchTestLogs(t, s, "goeswithtrace"); len(got) != 0 {
		t.Fatalf("log of expired trace kept: %+v", got)
	}

	// The old log lives exactly as long as its trace does.
	later := now.Add(time.Minute)
	if err := s.DeleteOldData(context.Background(), later); err != nil {
		t.Fatal(err)
	}
	if got := searchTestLogs(t, s, "keeplive"); len(got) != 0 {
		t.Fatalf("log kept after its trace expired: %+v", got)
	}
}

func TestDeleteOldDataPrunesUnreferencedResources(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now()
	expired := now.Add(-48 * time.Hour)
	aged := now.Add(-2 * resourcePruneGrace)

	orphaned := mustResolveResource(t, s, map[string]any{"service.name": "orphaned"})
	shared := mustResolveResource(t, s, map[string]any{"service.name": "shared"})
	live := mustResolveResource(t, s, map[string]any{"service.name": "live"})
	logOnly := mustResolveResource(t, s, map[string]any{"service.name": "log-only"})
	recent := mustResolveResource(t, s, map[string]any{"service.name": "recent"})

	storeTestTrace(t, s, orphaned.ID, "t-resource-orphaned", expired)
	storeTestTrace(t, s, shared.ID, "t-resource-shared", expired)
	storeTestTrace(t, s, live.ID, "t-resource-live", now)
	storeTestLog(t, s, shared.ID, "", "still shared", now.Add(-time.Minute))
	storeTestLog(t, s, logOnly.ID, "", "log only", expired)

	if _, err := s.writeDB.ExecContext(ctx, `UPDATE resources SET last_resolved_ns = ? WHERE id <> ?`, aged.UnixNano(), recent.ID); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteOldData(ctx, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	exists := func(id int64) bool {
		t.Helper()
		var count int
		if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM resources WHERE id = ?`, id).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count > 0
	}

	if exists(orphaned.ID) {
		t.Fatal("resource whose only span expired kept")
	}
	if exists(logOnly.ID) {
		t.Fatal("resource whose only log was pruned kept")
	}
	if !exists(shared.ID) {
		t.Fatal("resource referenced by a fresh log pruned")
	}
	if !exists(live.ID) {
		t.Fatal("resource referenced by a live span pruned")
	}
	if !exists(recent.ID) {
		t.Fatal("resource resolved within the grace period pruned")
	}
}

func TestListLogsSearchPagination(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	resource := mustResolveResource(t, s, map[string]any{"service.name": "svc"})
	base := time.Now().Add(-time.Hour)

	logs := make([]Log, 0, 5)
	for i := range 5 {
		logs = append(logs, Log{
			Timestamp:      base.Add(time.Duration(i) * time.Minute),
			SeverityNumber: 9,
			Body:           jsonvalue.String(fmt.Sprintf("paginateterm entry %d", i)),
			Service:        "svc",
			ResourceID:     resource.ID,
		})
	}
	if err := s.StoreLogs(ctx, logs); err != nil {
		t.Fatal(err)
	}

	var cursor *ListLogsCursor
	seen := make(map[int64]bool)
	var counts []int
	for {
		page, err := s.ListLogs(ctx, ListLogsOptions{
			ListOptions: ListOptions[ListLogsCursor]{Limit: 2, Cursor: cursor},
			Search:      "paginateterm",
		})
		if err != nil {
			t.Fatal(err)
		}
		counts = append(counts, len(page.Items))
		for _, l := range page.Items {
			if seen[l.ID] {
				t.Fatalf("log %d repeated across pages", l.ID)
			}
			seen[l.ID] = true
		}
		if !page.HasMore || page.NextCursor == nil {
			break
		}
		cursor = page.NextCursor
		if len(counts) > 10 {
			t.Fatal("pagination did not terminate")
		}
	}
	if fmt.Sprint(counts) != "[2 2 1]" {
		t.Fatalf("page sizes: %v", counts)
	}
	if len(seen) != 5 {
		t.Fatalf("saw %d distinct logs, want 5", len(seen))
	}
}

func TestGetServiceGraphIncludesParentServiceWhenParentStartedBeforeWindow(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	childStart := time.Now().Truncate(time.Second)
	parentStart := childStart.Add(-time.Hour)
	parentEnd := childStart.Add(time.Minute)

	trace := Trace{
		TraceID:   "trace-graph",
		StartTime: parentStart,
		EndTime:   parentEnd,
		SpanCount: 2,
	}
	parentResource := mustResolveResource(t, s, map[string]any{"service.name": "parent-service"})
	childResource := mustResolveResource(t, s, map[string]any{"service.name": "child-service"})

	spans := []Span{
		{
			SpanID:     "parent-span",
			TraceID:    trace.TraceID,
			Service:    "parent-service",
			StartTime:  parentStart,
			EndTime:    parentEnd,
			ResourceID: parentResource.ID,
		},
		{
			SpanID:       "child-span",
			TraceID:      trace.TraceID,
			ParentSpanID: "parent-span",
			Service:      "child-service",
			StartTime:    childStart,
			EndTime:      childStart.Add(time.Second),
			ResourceID:   childResource.ID,
		},
	}
	if err := s.StoreTraces(ctx, []TraceSpans{{Trace: trace, Spans: spans}}); err != nil {
		t.Fatal(err)
	}

	start := childStart.Add(-time.Minute)
	end := childStart.Add(time.Minute)
	graph, err := s.GetServiceGraph(ctx, &start, &end)
	if err != nil {
		t.Fatal(err)
	}

	wantNodes := []ServiceNode{{ID: "child-service"}, {ID: "parent-service"}}
	if len(graph.Nodes) != len(wantNodes) {
		t.Fatalf("got nodes %+v, want %+v", graph.Nodes, wantNodes)
	}
	for i, want := range wantNodes {
		if graph.Nodes[i] != want {
			t.Fatalf("got nodes %+v, want %+v", graph.Nodes, wantNodes)
		}
	}

	wantEdges := []ServiceEdge{{From: "parent-service", To: "child-service"}}
	if len(graph.Edges) != len(wantEdges) {
		t.Fatalf("got edges %+v, want %+v", graph.Edges, wantEdges)
	}
	for i, want := range wantEdges {
		if graph.Edges[i] != want {
			t.Fatalf("got edges %+v, want %+v", graph.Edges, wantEdges)
		}
	}
}

func TestStoreLargeBatches(t *testing.T) {
	s := openTestStore(t)

	ctx := context.Background()
	now := time.Now()

	trace := Trace{
		TraceID:     "trace-large",
		RootService: "svc",
		RootName:    "op",
		StartTime:   now,
		EndTime:     now,
		SpanCount:   3000,
	}
	resource := mustResolveResource(t, s, map[string]any{"service.name": "svc"})

	spans := make([]Span, 0, 3000)
	for i := range 3000 {
		spans = append(spans, Span{
			SpanID:     fmt.Sprintf("span-%d", i),
			TraceID:    trace.TraceID,
			Service:    "svc",
			Name:       "op",
			StartTime:  now,
			EndTime:    now,
			ResourceID: resource.ID,
		})
	}
	if err := s.StoreTraces(ctx, []TraceSpans{{Trace: trace, Spans: spans}}); err != nil {
		t.Fatal(err)
	}
	_, gotSpans, _, _, err := s.GetTrace(ctx, trace.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotSpans) != len(spans) {
		t.Fatalf("got %d spans, want %d", len(gotSpans), len(spans))
	}

	logs := make([]Log, 0, 4000)
	for range 4000 {
		logs = append(logs, Log{
			TraceID:        trace.TraceID,
			Timestamp:      now,
			SeverityNumber: 9,
			Body:           jsonvalue.String("msg"),
			Service:        "svc",
			ResourceID:     resource.ID,
		})
	}
	if err := s.StoreLogs(ctx, logs); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListLogs(ctx, ListLogsOptions{
		ListOptions: ListOptions[ListLogsCursor]{Limit: -1},
		TraceID:     trace.TraceID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != len(logs) {
		t.Fatalf("got %d logs, want %d", len(page.Items), len(logs))
	}

	linkTrace := Trace{TraceID: "trace-large-links", RootService: "svc", RootName: "op", StartTime: now, EndTime: now, SpanCount: 1}
	linkSpan := Span{
		SpanID:     "span-links",
		TraceID:    linkTrace.TraceID,
		Service:    "svc",
		Name:       "op",
		StartTime:  now,
		EndTime:    now,
		ResourceID: resource.ID,
	}
	for i := range linkBatchSize {
		linkSpan.Links = append(linkSpan.Links, Link{
			TraceID: fmt.Sprintf("linked-trace-%d", i),
			SpanID:  "linked-span",
		})
	}
	if err := s.StoreTraces(ctx, []TraceSpans{{Trace: linkTrace, Spans: []Span{linkSpan}}}); err != nil {
		t.Fatal(err)
	}
	storedLinks, err := s.ListSpanLinks(ctx, linkTrace.TraceID, linkSpan.SpanID)
	if err != nil {
		t.Fatal(err)
	}
	if len(storedLinks) != linkBatchSize {
		t.Fatalf("got %d links, want %d", len(storedLinks), linkBatchSize)
	}
}

func TestHashAttributesDeterministic(t *testing.T) {
	firstHash, firstRaw, err := hashAttributes(mustAttributes(t, map[string]any{
		"service.name": "svc",
		"nested":       map[string]any{"b": true, "a": "x"},
		"list":         []any{map[string]any{"z": 1.0, "y": "two"}},
	}))
	if err != nil {
		t.Fatal(err)
	}

	secondHash, secondRaw, err := hashAttributes(mustAttributes(t, map[string]any{
		"list":         []any{map[string]any{"y": "two", "z": 1.0}},
		"nested":       map[string]any{"a": "x", "b": true},
		"service.name": "svc",
	}))
	if err != nil {
		t.Fatal(err)
	}

	if firstHash != secondHash || string(firstRaw) != string(secondRaw) {
		t.Fatalf("hash is not deterministic: %q != %q", firstHash, secondHash)
	}
}

func TestResolveResourceConcurrent(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	attributes := mustAttributes(t, map[string]any{"service.name": "svc", "host.name": "host-1"})

	type result struct {
		id  int64
		err error
	}

	const goroutines = 16
	results := make(chan result, goroutines)
	var wg sync.WaitGroup

	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resource, err := s.ResolveResource(ctx, attributes)
			results <- result{id: resource.ID, err: err}
		}()
	}

	wg.Wait()
	close(results)

	var id int64
	for res := range results {
		if res.err != nil {
			t.Fatal(res.err)
		}
		if id == 0 {
			id = res.id
		} else if res.id != id {
			t.Fatalf("got resource ids %d and %d, want one id", id, res.id)
		}
	}
	if id == 0 {
		t.Fatal("no resource id returned")
	}

	var count int
	if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM resources`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("got %d resources, want 1", count)
	}
}

func TestStoreLogRequiresResource(t *testing.T) {
	s := openTestStore(t)

	err := s.StoreLogs(context.Background(), []Log{{
		Timestamp:      time.Now(),
		SeverityNumber: 9,
		Body:           jsonvalue.String("hello"),
	}})
	if err == nil {
		t.Fatal("expected foreign key error for missing resource")
	}
}

func TestStoreSpanRequiresResource(t *testing.T) {
	s := openTestStore(t)
	now := time.Now()

	err := s.StoreTraces(context.Background(), []TraceSpans{{
		Trace: Trace{
			TraceID:   "trace-fk",
			StartTime: now,
			EndTime:   now,
			SpanCount: 1,
		},
		Spans: []Span{{
			SpanID:    "span-fk",
			TraceID:   "trace-fk",
			Name:      "op",
			StartTime: now,
			EndTime:   now,
		}},
	}})
	if err == nil {
		t.Fatal("expected foreign key error for missing resource")
	}
}

func TestResolveResourceStoresTextAttributes(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	resource := mustResolveResource(t, s, map[string]any{"service.name": "svc"})

	var columnType string
	if err := s.readDB.QueryRowContext(ctx, `SELECT typeof(attributes) FROM resources WHERE id = ?`, resource.ID).Scan(&columnType); err != nil {
		t.Fatal(err)
	}
	if columnType != "text" {
		t.Fatalf("attributes column type = %q, want text", columnType)
	}

	var serviceName string
	if err := s.readDB.QueryRowContext(ctx, `SELECT json_extract(attributes, '$."service.name"') FROM resources WHERE id = ?`, resource.ID).Scan(&serviceName); err != nil {
		t.Fatal(err)
	}
	if serviceName != "svc" {
		t.Fatalf("json_extract(service.name) = %q, want svc", serviceName)
	}
}

func TestResolveResourceNilAttributes(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	resource, err := s.ResolveResource(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resource.Attributes != nil {
		t.Fatalf("attributes = %+v, want nil", resource.Attributes)
	}

	raw, err := json.Marshal(resource.Attributes)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `null` {
		t.Fatalf("attributes = %s, want null", raw)
	}

	var stored string
	if err := s.readDB.QueryRowContext(ctx, `SELECT attributes FROM resources WHERE id = ?`, resource.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "null" {
		t.Fatalf("stored attributes = %q, want null", stored)
	}
}

func TestLoadResourcesBatches(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	ids := make([]int64, 0, resourceLookupBatchSize+1)
	for i := range resourceLookupBatchSize + 1 {
		resource := mustResolveResource(t, s, map[string]any{"index": i})
		ids = append(ids, resource.ID)
	}

	resources, err := s.loadResources(ctx, nil, ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != len(ids) {
		t.Fatalf("got %d resources, want %d", len(resources), len(ids))
	}
}

func TestJSONAttributesRoundTrip(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now()
	resource := mustResolveResource(t, s, map[string]any{"service.name": "svc"})

	trace := Trace{
		TraceID:     "trace-json",
		RootService: "svc",
		RootName:    "root",
		StartTime:   now,
		EndTime:     now,
		SpanCount:   1,
	}

	spanAttributes := mustAttributes(t, map[string]any{
		"string": "x",
		"int":    int64(1),
		"float":  1.5,
		"bool":   true,
		"null":   nil,
		"array":  []any{int64(1), "x"},
		"object": map[string]any{"nested": int64(2)},
	})
	eventAttributes := mustAttributes(t, map[string]any{"event": "value"})
	linkAttributes := mustAttributes(t, map[string]any{"link": "value"})

	spans := []Span{{
		SpanID:     "span-json",
		TraceID:    trace.TraceID,
		Service:    "svc",
		Name:       "op",
		StartTime:  now,
		EndTime:    now,
		Attributes: spanAttributes,
		Events: []Event{{
			Time:       now,
			Name:       "event",
			Attributes: eventAttributes,
		}},
		Links: []Link{{
			TraceID:    "linked-trace",
			SpanID:     "linked-span",
			Attributes: linkAttributes,
		}},
		ResourceID: resource.ID,
	}}

	if err := s.StoreTraces(ctx, []TraceSpans{{Trace: trace, Spans: spans}}); err != nil {
		t.Fatal(err)
	}

	_, gotSpans, _, _, err := s.GetTrace(ctx, trace.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotSpans) != 1 {
		t.Fatalf("got %d spans, want 1", len(gotSpans))
	}
	assertJSON(t, gotSpans[0].Attributes, spanAttributes)
	if len(gotSpans[0].Events) != 1 {
		t.Fatalf("got %d events, want 1", len(gotSpans[0].Events))
	}
	assertJSON(t, gotSpans[0].Events[0].Attributes, eventAttributes)

	links, err := s.ListSpanLinks(ctx, trace.TraceID, "span-json")
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 {
		t.Fatalf("got %d links, want 1", len(links))
	}
	assertJSON(t, links[0].Attributes, linkAttributes)

	logAttributes := mustAttributes(t, map[string]any{"log": "value"})
	if err := s.StoreLogs(ctx, []Log{{
		Timestamp:      now,
		SeverityNumber: 9,
		Body:           jsonvalue.String("hello"),
		Service:        "svc",
		Attributes:     logAttributes,
		ResourceID:     resource.ID,
	}}); err != nil {
		t.Fatal(err)
	}

	page, err := s.ListLogs(ctx, ListLogsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("got %d logs, want 1", len(page.Items))
	}
	body, ok := page.Items[0].Body.AsString()
	if !ok || body != "hello" {
		t.Fatalf("log body = %q, %v, want hello, true", body, ok)
	}
	assertJSON(t, page.Items[0].Attributes, logAttributes)
}

func TestListLogsHydratesResourceAttributes(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	resource := mustResolveResource(t, s, map[string]any{
		"service.name": "svc",
		"host.name":    "pod-1",
	})

	if err := s.StoreLogs(ctx, []Log{{
		Timestamp:      time.Now(),
		SeverityNumber: 9,
		Body:           jsonvalue.String("hello"),
		Service:        "svc",
		ResourceID:     resource.ID,
	}}); err != nil {
		t.Fatal(err)
	}

	page, err := s.ListLogs(ctx, ListLogsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("got %d logs, want 1", len(page.Items))
	}
	host, ok := page.Items[0].ResourceAttributes["host.name"].AsString()
	if !ok || host != "pod-1" {
		t.Fatalf("resource attributes: %+v", page.Items[0].ResourceAttributes)
	}
}

func TestDashboardErrorLogsHydrateResourceAttributes(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now()
	resource := mustResolveResource(t, s, map[string]any{
		"service.name": "svc",
		"host.name":    "pod-1",
	})

	if err := s.StoreLogs(ctx, []Log{{
		Timestamp:      now,
		SeverityNumber: 17,
		Body:           jsonvalue.String("boom"),
		Service:        "svc",
		ResourceID:     resource.ID,
	}}); err != nil {
		t.Fatal(err)
	}

	stats, err := s.GetDashboardStats(ctx, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.RecentErrorLogs) != 1 {
		t.Fatalf("got %d error logs, want 1", len(stats.RecentErrorLogs))
	}
	host, ok := stats.RecentErrorLogs[0].ResourceAttributes["host.name"].AsString()
	if !ok || host != "pod-1" {
		t.Fatalf("resource attributes: %+v", stats.RecentErrorLogs[0].ResourceAttributes)
	}
}

func TestGetTraceReturnsResources(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now()

	first := mustResolveResource(t, s, map[string]any{"service.name": "svc-a", "host.name": "pod-a"})
	second := mustResolveResource(t, s, map[string]any{"service.name": "svc-b"})

	trace := Trace{
		TraceID:     "trace-resources",
		RootService: "svc-a",
		RootName:    "root",
		StartTime:   now,
		EndTime:     now,
		SpanCount:   2,
	}
	spans := []Span{
		{
			SpanID:     "span-a",
			TraceID:    trace.TraceID,
			Service:    "svc-a",
			Name:       "a",
			StartTime:  now,
			EndTime:    now,
			ResourceID: first.ID,
		},
		{
			SpanID:     "span-b",
			TraceID:    trace.TraceID,
			Service:    "svc-b",
			Name:       "b",
			StartTime:  now,
			EndTime:    now,
			ResourceID: second.ID,
		},
	}
	if err := s.StoreTraces(ctx, []TraceSpans{{Trace: trace, Spans: spans}}); err != nil {
		t.Fatal(err)
	}

	_, gotSpans, resources, _, err := s.GetTrace(ctx, trace.TraceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotSpans) != 2 {
		t.Fatalf("got %d spans, want 2", len(gotSpans))
	}
	if len(resources) != 2 {
		t.Fatalf("got %d resources, want 2", len(resources))
	}
	if resources[0].ID != first.ID || resources[1].ID != second.ID {
		t.Fatalf("got resource ids %d and %d, want %d and %d", resources[0].ID, resources[1].ID, first.ID, second.ID)
	}
	host, ok := resources[0].Attributes["host.name"].AsString()
	if !ok || host != "pod-a" {
		t.Fatalf("resource attributes: %+v", resources[0].Attributes)
	}
}
