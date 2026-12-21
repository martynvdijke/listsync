package sync

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/seerr"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// --- fakes ---------------------------------------------------------------

type endCall struct {
	sessionID string
	status    string
}

type syncListCall struct {
	sessionID string
	listType  string
	listID    string
}

type listInfoCall struct {
	listType string
	listID   string
	count    int64
}

type fakeSessionStore struct {
	mu sync.Mutex

	starts     []store.StartSyncParams
	ends       []endCall
	cancels    []string
	heartbeats int
	syncLists  []syncListCall
	listInfo   []listInfoCall
	listUsers  map[string]string
	nextID     int64
	startErr   error
}

func newFakeSessionStore() *fakeSessionStore {
	return &fakeSessionStore{listUsers: map[string]string{}}
}

func (f *fakeSessionStore) StartSync(_ context.Context, p store.StartSyncParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, p)
	if f.startErr != nil {
		return 0, f.startErr
	}
	f.nextID++
	return f.nextID, nil
}

func (f *fakeSessionStore) HeartbeatSync(context.Context, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heartbeats++
	return nil
}

func (f *fakeSessionStore) EndSync(_ context.Context, sessionID string, status *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	final := ""
	if status != nil {
		final = *status
	}
	f.ends = append(f.ends, endCall{sessionID: sessionID, status: final})
	return nil
}

func (f *fakeSessionStore) CancelSync(_ context.Context, sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, sessionID)
	return nil
}

func (f *fakeSessionStore) ClearStaleSyncs(context.Context, int) (int, error) { return 0, nil }

func (f *fakeSessionStore) UpdateSyncLists(_ context.Context, sessionID, listType, listID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncLists = append(f.syncLists, syncListCall{sessionID: sessionID, listType: listType, listID: listID})
	return nil
}

func (f *fakeSessionStore) UpdateListSyncInfo(_ context.Context, listType, listID string, itemCount int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listInfo = append(f.listInfo, listInfoCall{listType: listType, listID: listID, count: itemCount})
	return nil
}

func (f *fakeSessionStore) GetListUserID(_ context.Context, listType, listID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listUsers[listType+":"+listID], nil
}

func (f *fakeSessionStore) CurrentSync(context.Context, bool) (*store.CurrentSync, error) {
	return nil, nil
}

func (f *fakeSessionStore) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.starts)
}

func (f *fakeSessionStore) startsSnapshot() []store.StartSyncParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.StartSyncParams, len(f.starts))
	copy(out, f.starts)
	return out
}

func (f *fakeSessionStore) endStatuses() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.ends))
	for i, end := range f.ends {
		out[i] = end.status
	}
	return out
}

func (f *fakeSessionStore) cancelCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.cancels)
}

func (f *fakeSessionStore) heartbeatCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.heartbeats
}

func (f *fakeSessionStore) syncListCalls() []syncListCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]syncListCall, len(f.syncLists))
	copy(out, f.syncLists)
	return out
}

func (f *fakeSessionStore) listInfoCalls() []listInfoCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]listInfoCall, len(f.listInfo))
	copy(out, f.listInfo)
	return out
}

func (f *fakeSessionStore) setUser(list ListRef, userID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listUsers[listKey(list)] = userID
}

type fakeFetch struct {
	mu    sync.Mutex
	items map[string][]Item
	errs  map[string]error
	delay time.Duration
	calls []ListRef
}

func newFakeFetch() *fakeFetch {
	return &fakeFetch{items: map[string][]Item{}, errs: map[string]error{}}
}

func (f *fakeFetch) fetch(ctx context.Context, list ListRef) ([]Item, error) {
	f.mu.Lock()
	f.calls = append(f.calls, list)
	f.mu.Unlock()

	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	key := listKey(list)
	if err := f.errs[key]; err != nil {
		return nil, err
	}
	return f.items[key], nil
}

func (f *fakeFetch) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type fakeListSource struct {
	lists []ListRef
	err   error
}

func (f fakeListSource) Lists(context.Context) ([]ListRef, error) { return f.lists, f.err }

type notifyRecord struct {
	single    bool
	requested int
	skipped   int
	errors    int
}

type fakeNotifier struct {
	mu      sync.Mutex
	records []notifyRecord
}

func (f *fakeNotifier) SyncComplete(_ context.Context, single bool, results *Results) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record := notifyRecord{single: single}
	if results != nil {
		record.requested = results.Requested
		record.skipped = results.Skipped
		record.errors = results.Errors
	}
	f.records = append(f.records, record)
}

func (f *fakeNotifier) snapshot() []notifyRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]notifyRecord, len(f.records))
	copy(out, f.records)
	return out
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// matchingProcessor returns a Processor that matches every item by TMDB id 10
// and requests it successfully.
func matchingProcessor(itemStore ItemStore) *Processor {
	media := &fakeMedia{byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
		return match(10, "movie"), nil
	}}
	return newProcessor(media, &fakeMetadata{}, itemStore)
}

func movieItemWithID(title string) Item {
	id := 10
	if len(title) > 0 {
		id += int(title[0] - 'A')
	}
	return Item{Title: title, MediaType: "movie", TMDBID: strPtr(strconv.Itoa(id))}
}

// --- tests ---------------------------------------------------------------

func TestRunSyncHappyPath(t *testing.T) {
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	fetch.items["imdb:a"] = []Item{{Title: "A", MediaType: "movie", TMDBID: strPtr("10")}}
	fetch.items["imdb:b"] = []Item{{Title: "B", MediaType: "movie", TMDBID: strPtr("11")}}
	itemStore := newFakeStore()
	notifier := &fakeNotifier{}

	sessions := NewSessions(st, matchingProcessor(itemStore), fetch.fetch, notifier, testLogger())
	sessions.SetListSource(fakeListSource{lists: []ListRef{
		{ListType: "imdb", ListID: "a"},
		{ListType: "imdb", ListID: "b"},
	}})

	results, err := sessions.RunSync(context.Background(), RunOptions{})
	if err != nil {
		t.Fatalf("RunSync: %v", err)
	}

	starts := st.startsSnapshot()
	if len(starts) != 1 || starts[0].SyncType != "full" {
		t.Fatalf("starts = %+v", starts)
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "completed" {
		t.Fatalf("end statuses = %v", statuses)
	}
	if results.Requested != 2 || results.Total() != 2 {
		t.Fatalf("results = %+v", results)
	}

	listCalls := st.syncListCalls()
	if len(listCalls) != 1 || listCalls[0].listType != "imdb" || listCalls[0].listID != "imdb:a,imdb:b" {
		t.Fatalf("sync list calls = %+v", listCalls)
	}
	info := st.listInfoCalls()
	if len(info) != 2 || info[0].count != 1 || info[1].count != 1 {
		t.Fatalf("list info calls = %+v", info)
	}

	notifications := notifier.snapshot()
	if len(notifications) != 1 || notifications[0].single || notifications[0].requested != 2 {
		t.Fatalf("notifications = %+v", notifications)
	}

	// Every item row carries the session id returned by StartSync.
	if len(itemStore.adds) != 2 {
		t.Fatalf("sync_items rows = %d, want 2", len(itemStore.adds))
	}
	for _, add := range itemStore.adds {
		if add.SyncID != 1 {
			t.Fatalf("sync item sync id = %d, want 1", add.SyncID)
		}
	}
}

func TestRunSyncNoLists(t *testing.T) {
	st := newFakeSessionStore()
	sessions := NewSessions(st, matchingProcessor(newFakeStore()), newFakeFetch().fetch, NoopNotifier{}, testLogger())

	if _, err := sessions.RunSync(context.Background(), RunOptions{}); err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "no_lists" {
		t.Fatalf("end statuses = %v", statuses)
	}
}

func TestRunSyncAllFetchesFail(t *testing.T) {
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	fetch.errs["imdb:a"] = errTest
	fetch.errs["trakt:b"] = errTest

	sessions := NewSessions(st, matchingProcessor(newFakeStore()), fetch.fetch, NoopNotifier{}, testLogger())
	sessions.SetListSource(fakeListSource{lists: []ListRef{
		{ListType: "imdb", ListID: "a"},
		{ListType: "trakt", ListID: "b"},
	}})

	if _, err := sessions.RunSync(context.Background(), RunOptions{}); err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "failed" {
		t.Fatalf("end statuses = %v", statuses)
	}
	// Python still records the list summary on this early exit.
	calls := st.syncListCalls()
	if len(calls) != 1 || calls[0].listType != "multiple(2 types)" {
		t.Fatalf("sync list calls = %+v", calls)
	}
}

func TestRunSyncEmptyItems(t *testing.T) {
	st := newFakeSessionStore()
	sessions := NewSessions(st, matchingProcessor(newFakeStore()), newFakeFetch().fetch, NoopNotifier{}, testLogger())
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	if _, err := sessions.RunSync(context.Background(), RunOptions{}); err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "no_items" {
		t.Fatalf("end statuses = %v", statuses)
	}
}

func TestRunSyncCancellationKeepsPartialResults(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
			return match(10, "movie"), nil
		},
		movieFn: func(context.Context, int, string, bool) (seerr.RequestResult, error) {
			cancel()
			return seerr.RequestResult{Status: seerr.StatusSuccess}, nil
		},
	}
	fetch := newFakeFetch()
	fetch.items["imdb:a"] = []Item{
		{Title: "A", MediaType: "movie", TMDBID: strPtr("10")},
		{Title: "B", MediaType: "movie", TMDBID: strPtr("11")},
		{Title: "C", MediaType: "movie", TMDBID: strPtr("12")},
	}
	st := newFakeSessionStore()
	sessions := NewSessions(st, newProcessor(media, &fakeMetadata{}, newFakeStore()), fetch.fetch, NoopNotifier{}, testLogger())
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	results, err := sessions.RunSync(ctx, RunOptions{})
	if err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if results.Requested != 1 {
		t.Fatalf("requested = %d, want 1 partial result", results.Requested)
	}
	if st.cancelCount() != 1 {
		t.Fatalf("cancel calls = %d, want 1", st.cancelCount())
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "cancelled" {
		t.Fatalf("end statuses = %v", statuses)
	}
}

func TestRunSyncDryRunSkipsNotifier(t *testing.T) {
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	fetch.items["imdb:a"] = []Item{movieItemWithID("A")}
	notifier := &fakeNotifier{}
	sessions := NewSessions(st, matchingProcessor(newFakeStore()), fetch.fetch, notifier, testLogger())
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	results, err := sessions.RunSync(context.Background(), RunOptions{DryRun: true})
	if err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if results.WouldBeSynced != 1 {
		t.Fatalf("would be synced = %d", results.WouldBeSynced)
	}
	if len(notifier.snapshot()) != 0 {
		t.Fatalf("dry run notified")
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "completed" {
		t.Fatalf("end statuses = %v", statuses)
	}
}

func TestSyncSingleList(t *testing.T) {
	st := newFakeSessionStore()
	list := ListRef{ListType: "trakt", ListID: "x"}
	st.setUser(list, "42")

	fetch := newFakeFetch()
	fetch.items["trakt:x"] = []Item{movieItemWithID("A")}
	media := &fakeMedia{byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
		return match(10, "movie"), nil
	}}
	notifier := &fakeNotifier{}
	sessions := NewSessions(st, newProcessor(media, &fakeMetadata{}, newFakeStore()), fetch.fetch, notifier, testLogger())

	results, err := sessions.SyncSingleList(context.Background(), list, RunOptions{})
	if err != nil {
		t.Fatalf("SyncSingleList: %v", err)
	}
	if results.Requested != 1 {
		t.Fatalf("requested = %d", results.Requested)
	}

	starts := st.startsSnapshot()
	if len(starts) != 1 || starts[0].SyncType != "single" {
		t.Fatalf("starts = %+v", starts)
	}
	if calls := st.syncListCalls(); len(calls) != 1 || calls[0].listType != "trakt" || calls[0].listID != "x" {
		t.Fatalf("sync list calls = %+v", calls)
	}
	if len(media.movieCalls) != 1 || media.movieCalls[0] != "42" {
		t.Fatalf("request users = %v, want [42]", media.movieCalls)
	}
	if info := st.listInfoCalls(); len(info) != 1 || info[0].count != 1 {
		t.Fatalf("list info calls = %+v", info)
	}
	notifications := notifier.snapshot()
	if len(notifications) != 1 || !notifications[0].single {
		t.Fatalf("notifications = %+v", notifications)
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "completed" {
		t.Fatalf("end statuses = %v", statuses)
	}
}

func TestSyncSingleListRequesterFallback(t *testing.T) {
	st := newFakeSessionStore() // no user for the list
	list := ListRef{ListType: "imdb", ListID: "ls1"}
	fetch := newFakeFetch()
	fetch.items["imdb:ls1"] = []Item{movieItemWithID("A")}
	media := &fakeMedia{byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
		return match(10, "movie"), nil
	}}
	sessions := NewSessions(st, newProcessor(media, &fakeMetadata{}, newFakeStore()), fetch.fetch, NoopNotifier{}, testLogger())

	if _, err := sessions.SyncSingleList(context.Background(), list, RunOptions{}); err != nil {
		t.Fatalf("SyncSingleList: %v", err)
	}
	if len(media.movieCalls) != 1 || media.movieCalls[0] != "1" {
		t.Fatalf("request users = %v, want [1]", media.movieCalls)
	}
}

func TestSyncSingleListEmpty(t *testing.T) {
	st := newFakeSessionStore()
	list := ListRef{ListType: "imdb", ListID: "empty"}
	notifier := &fakeNotifier{}
	sessions := NewSessions(st, matchingProcessor(newFakeStore()), newFakeFetch().fetch, notifier, testLogger())

	results, err := sessions.SyncSingleList(context.Background(), list, RunOptions{})
	if err != nil {
		t.Fatalf("SyncSingleList: %v", err)
	}
	if results.Total() != 0 {
		t.Fatalf("results = %+v", results)
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "no_items" {
		t.Fatalf("end statuses = %v", statuses)
	}
	if len(notifier.snapshot()) != 0 {
		t.Fatalf("empty list notified")
	}
	if len(st.listInfoCalls()) != 0 {
		t.Fatalf("empty list updated list info")
	}
}

func TestSyncSingleListFetchError(t *testing.T) {
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	fetch.errs["imdb:broken"] = errTest
	sessions := NewSessions(st, matchingProcessor(newFakeStore()), fetch.fetch, NoopNotifier{}, testLogger())

	if _, err := sessions.SyncSingleList(context.Background(),
		ListRef{ListType: "imdb", ListID: "broken"}, RunOptions{}); err != nil {
		t.Fatalf("SyncSingleList: %v", err)
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "failed" {
		t.Fatalf("end statuses = %v", statuses)
	}
}

func TestHeartbeatStartsAndStops(t *testing.T) {
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	fetch.delay = 30 * time.Millisecond
	sessions := NewSessions(st, matchingProcessor(newFakeStore()), fetch.fetch, NoopNotifier{}, testLogger())
	sessions.heartbeatInterval = 2 * time.Millisecond
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	if _, err := sessions.RunSync(context.Background(), RunOptions{}); err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if count := st.heartbeatCount(); count < 1 {
		t.Fatalf("heartbeat calls = %d, want at least 1", count)
	}

	after := st.heartbeatCount()
	time.Sleep(10 * time.Millisecond)
	if got := st.heartbeatCount(); got != after {
		t.Fatalf("heartbeat kept running after return: %d -> %d", after, got)
	}
}

func TestSessionIDFormat(t *testing.T) {
	sessions := NewSessions(newFakeSessionStore(), nil, nil, NoopNotifier{}, testLogger())
	pattern := regexp.MustCompile(`^\d{8}_\d{6}_[0-9a-f]{8}$`)

	first, err := sessions.newSessionID()
	if err != nil {
		t.Fatalf("newSessionID: %v", err)
	}
	if !pattern.MatchString(first) {
		t.Fatalf("session id = %q", first)
	}
	second, err := sessions.newSessionID()
	if err != nil {
		t.Fatalf("newSessionID: %v", err)
	}
	if first == second {
		t.Fatalf("session ids collide: %q", first)
	}
}

func TestSyncListSummary(t *testing.T) {
	cases := []struct {
		name     string
		refs     []ListRef
		wantType string
		wantIDs  string
	}{
		{
			name:     "one list",
			refs:     []ListRef{{ListType: "imdb", ListID: "ls1"}},
			wantType: "imdb",
			wantIDs:  "imdb:ls1",
		},
		{
			name: "many lists same type",
			refs: []ListRef{
				{ListType: "imdb", ListID: "a"},
				{ListType: "imdb", ListID: "b"},
			},
			wantType: "imdb",
			wantIDs:  "imdb:a,imdb:b",
		},
		{
			name: "mixed types",
			refs: []ListRef{
				{ListType: "imdb", ListID: "a"},
				{ListType: "trakt", ListID: "b"},
			},
			wantType: "multiple(2 types)",
			wantIDs:  "imdb:a,trakt:b",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotType, gotIDs := syncListSummary(tc.refs)
			if gotType != tc.wantType || gotIDs != tc.wantIDs {
				t.Fatalf("summary = (%q, %q), want (%q, %q)", gotType, gotIDs, tc.wantType, tc.wantIDs)
			}
		})
	}
}

func TestRunSyncMixedTypeSummaryStored(t *testing.T) {
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	fetch.items["imdb:a"] = []Item{movieItemWithID("A")}
	fetch.items["trakt:b"] = []Item{movieItemWithID("B")}
	sessions := NewSessions(st, matchingProcessor(newFakeStore()), fetch.fetch, NoopNotifier{}, testLogger())
	sessions.SetListSource(fakeListSource{lists: []ListRef{
		{ListType: "imdb", ListID: "a"},
		{ListType: "trakt", ListID: "b"},
	}})

	if _, err := sessions.RunSync(context.Background(), RunOptions{}); err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	calls := st.syncListCalls()
	if len(calls) != 1 || calls[0].listType != "multiple(2 types)" || calls[0].listID != "imdb:a,trakt:b" {
		t.Fatalf("sync list calls = %+v", calls)
	}
}

func TestRunSyncAttachesSourceListsAndDedupes(t *testing.T) {
	st := newFakeSessionStore()
	listA := ListRef{ListType: "imdb", ListID: "a"}
	listB := ListRef{ListType: "imdb", ListID: "b"}
	st.setUser(listA, "7")

	shared := Item{Title: "Shared", MediaType: "movie", TMDBID: strPtr("40"), IMDBID: strPtr("tt0000002")}
	fetch := newFakeFetch()
	fetch.items["imdb:a"] = []Item{
		{Title: "A", MediaType: "movie", TMDBID: strPtr("30"), IMDBID: strPtr("tt0000001")},
		shared,
		{Title: "Dup", MediaType: "movie", TMDBID: strPtr("30"), IMDBID: strPtr("tt0000001")}, // same list, same title
	}
	fetch.items["imdb:b"] = []Item{
		shared,
		{Title: "B", MediaType: "movie", TMDBID: strPtr("20")},
	}

	itemStore := newFakeStore()
	media := &fakeMedia{byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
		return match(10, "movie"), nil
	}}
	sessions := NewSessions(st, newProcessor(media, &fakeMetadata{}, itemStore), fetch.fetch, NoopNotifier{}, testLogger())
	sessions.SetListSource(fakeListSource{lists: []ListRef{listA, listB}})

	results, err := sessions.RunSync(context.Background(), RunOptions{})
	if err != nil {
		t.Fatalf("RunSync: %v", err)
	}
	if results.Requested != 3 {
		t.Fatalf("requested = %d, want 3 unique items", results.Requested)
	}

	// Every synced_items save carries exactly one source list; the shared item
	// is saved once per list, and list A's requester is used.
	savedByTitle := map[string][]store.SaveSyncResultParams{}
	for _, save := range itemStore.saves {
		savedByTitle[save.Title] = append(savedByTitle[save.Title], save)
	}
	if got := len(savedByTitle["Shared"]); got != 2 {
		t.Fatalf("shared saved %d times, want 2", got)
	}
	sources := map[string]bool{}
	for _, save := range savedByTitle["Shared"] {
		for _, src := range save.Sources {
			sources[src.ListType+":"+src.ListID+":"+src.UserID] = true
		}
	}
	if !sources["imdb:a:7"] || !sources["imdb:b:1"] {
		t.Fatalf("shared sources = %v, want imdb:a:7 and imdb:b:1", sources)
	}
	if len(savedByTitle["A"]) != 1 || len(savedByTitle["B"]) != 1 {
		t.Fatalf("item saves = %+v", savedByTitle)
	}

	// One sync_items row per source, all carrying list linkage.
	if len(itemStore.adds) != 4 {
		t.Fatalf("sync_items rows = %d, want 4", len(itemStore.adds))
	}
	for _, add := range itemStore.adds {
		if add.ListType == nil || add.ListID == nil {
			t.Fatalf("sync item without list linkage: %+v", add)
		}
	}

	// The shared item requests as both requesters.
	requesters := map[string]bool{}
	for _, user := range media.movieCalls {
		requesters[user] = true
	}
	if !requesters["7"] || !requesters["1"] {
		t.Fatalf("request users = %v, want both 7 and 1", media.movieCalls)
	}
}

var errTest = errors.New("test error")
