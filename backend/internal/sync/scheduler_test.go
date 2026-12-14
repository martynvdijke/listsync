package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/seerr"
)

func schedulerHarness(t *testing.T) (*fakeSessionStore, *fakeFetch, *Sessions, *Scheduler, string) {
	t.Helper()
	dir := t.TempDir()
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	sessions := NewSessions(st, matchingProcessor(newFakeStore()), fetch.fetch, NoopNotifier{}, testLogger())
	sessions.heartbeatInterval = time.Hour
	scheduler := NewScheduler(sessions, st, SchedulerOptions{
		Interval: time.Hour,
		DataDir:  dir,
		Logger:   testLogger(),
	})
	return st, fetch, sessions, scheduler, dir
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func writeJSONFile(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestSchedulerTriggerRunsImmediateSync(t *testing.T) {
	st, fetch, sessions, scheduler, _ := schedulerHarness(t)
	fetch.items["imdb:a"] = []Item{movieItemWithID("A")}
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()

	waitFor(t, "initial sync", func() bool { return st.startCount() >= 1 })
	if err := scheduler.Trigger(context.Background()); err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	waitFor(t, "triggered sync", func() bool { return st.startCount() >= 2 })

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v, want context.Canceled", err)
	}
}

func TestSchedulerTimerRunsSync(t *testing.T) {
	st, fetch, sessions, scheduler, _ := schedulerHarness(t)
	scheduler.opts.Interval = 5 * time.Millisecond
	fetch.items["imdb:a"] = []Item{movieItemWithID("A")}
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()

	waitFor(t, "scheduled sync", func() bool { return st.startCount() >= 2 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v, want context.Canceled", err)
	}
}

func TestSchedulerPauseSleepsAndClears(t *testing.T) {
	_, _, _, scheduler, dir := schedulerHarness(t)

	writeJSONFile(t, filepath.Join(dir, "cancel_requests.json"), map[string]any{
		"sess-1": map[string]any{"cancel_requested": true},
	})
	scheduler.Pause(time.Now().Add(60 * time.Millisecond))

	start := time.Now()
	if err := scheduler.waitPause(context.Background()); err != nil {
		t.Fatalf("waitPause: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 25*time.Millisecond {
		t.Fatalf("waitPause returned after %v, want a pause", elapsed)
	}

	data := scheduler.readCancelFile()
	if _, ok := data["pause_until"]; ok {
		t.Fatalf("pause_until not cleared: %+v", data)
	}
	if _, ok := data["sess-1"]; !ok {
		t.Fatalf("per-session cancel entry lost: %+v", data)
	}
}

func TestSchedulerPauseCancelledByContext(t *testing.T) {
	_, _, _, scheduler, _ := schedulerHarness(t)
	scheduler.Pause(time.Now().Add(time.Hour))

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := scheduler.waitPause(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitPause error = %v, want deadline exceeded", err)
	}
}

func TestRunOnceProcessesQueuedRequests(t *testing.T) {
	st, fetch, _, scheduler, dir := schedulerHarness(t)
	fetch.items["imdb:a"] = []Item{movieItemWithID("A")}
	fetch.items["trakt:b"] = []Item{movieItemWithID("B")}

	requestsDir := filepath.Join(dir, "sync_requests")
	first := filepath.Join(requestsDir, "single_sync_20240101_000001_aaaaaaaa.json")
	second := filepath.Join(requestsDir, "single_sync_20240101_000002_bbbbbbbb.json")
	malformed := filepath.Join(requestsDir, "single_sync_broken.json")
	legacy := filepath.Join(dir, "single_list_sync_request.json")

	writeJSONFile(t, first, map[string]any{"list_type": "imdb", "list_id": "a"})
	writeJSONFile(t, second, map[string]any{"list_type": "trakt", "list_id": "b"})
	if err := os.WriteFile(malformed, []byte("not json"), 0o644); err != nil {
		t.Fatalf("write malformed: %v", err)
	}
	// Legacy file duplicates the first queued list and must be deduplicated.
	writeJSONFile(t, legacy, map[string]any{"list_type": "imdb", "list_id": "a"})

	if err := scheduler.runOnce(context.Background(), false); err != nil {
		t.Fatalf("runOnce: %v", err)
	}

	starts := st.startsSnapshot()
	if len(starts) != 2 {
		t.Fatalf("starts = %+v, want 2 single syncs", starts)
	}
	for _, start := range starts {
		if start.SyncType != "single" {
			t.Fatalf("sync type = %q, want single", start.SyncType)
		}
	}
	calls := st.syncListCalls()
	got := map[string]bool{}
	for _, call := range calls {
		got[call.listType+":"+call.listID] = true
	}
	if !got["imdb:a"] || !got["trakt:b"] || len(got) != 2 {
		t.Fatalf("single list calls = %+v", calls)
	}

	for _, path := range []string{first, second, malformed, legacy} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("request file still present: %s (err %v)", path, err)
		}
	}
}

func TestRunOnceForcedFullSkipsRequestFiles(t *testing.T) {
	st, fetch, sessions, scheduler, dir := schedulerHarness(t)
	fetch.items["imdb:a"] = []Item{movieItemWithID("A")}
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	request := filepath.Join(dir, "sync_requests", "single_sync_20240101_000001_aaaaaaaa.json")
	writeJSONFile(t, request, map[string]any{"list_type": "trakt", "list_id": "b"})

	if err := scheduler.runOnce(context.Background(), true); err != nil {
		t.Fatalf("runOnce: %v", err)
	}
	starts := st.startsSnapshot()
	if len(starts) != 1 || starts[0].SyncType != "full" {
		t.Fatalf("starts = %+v, want one full sync", starts)
	}
	if _, err := os.Stat(request); err != nil {
		t.Fatalf("request file removed by forced run: %v", err)
	}
}

func TestRunOnceDeletesRequestOnFailure(t *testing.T) {
	st, fetch, _, scheduler, dir := schedulerHarness(t)
	fetch.errs["imdb:broken"] = errTest

	request := filepath.Join(dir, "sync_requests", "single_sync_20240101_000001_aaaaaaaa.json")
	writeJSONFile(t, request, map[string]any{"list_type": "imdb", "list_id": "broken"})

	if err := scheduler.runOnce(context.Background(), false); err != nil {
		t.Fatalf("runOnce: %v", err)
	}
	if statuses := st.endStatuses(); len(statuses) != 1 || statuses[0] != "failed" {
		t.Fatalf("end statuses = %v", statuses)
	}
	if _, err := os.Stat(request); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed request file still present (err %v)", err)
	}
}

func TestTriggerSingleWritesAndRunsRequest(t *testing.T) {
	st, fetch, _, scheduler, dir := schedulerHarness(t)
	fetch.items["imdb:a"] = []Item{movieItemWithID("A")}

	if err := scheduler.TriggerSingle(context.Background(), "imdb", "a"); err != nil {
		t.Fatalf("TriggerSingle: %v", err)
	}

	entries, err := os.ReadDir(filepath.Join(dir, "sync_requests"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("request files = %v (err %v)", entries, err)
	}
	name := entries[0].Name()
	if len(name) < len("single_sync_") || name[:len("single_sync_")] != "single_sync_" {
		t.Fatalf("request file name = %q", name)
	}

	if err := scheduler.runOnce(context.Background(), false); err != nil {
		t.Fatalf("runOnce: %v", err)
	}
	if starts := st.startsSnapshot(); len(starts) != 1 || starts[0].SyncType != "single" {
		t.Fatalf("starts = %+v", starts)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "sync_requests")); len(entries) != 0 {
		t.Fatalf("request file not removed: %v", entries)
	}
}

// runOptionsHarness builds a scheduler whose processor records Seerr TV
// requests, so a test can observe the RunOptions that reached the session.
func runOptionsHarness(t *testing.T, run RunOptions) (*fakeSessionStore, *fakeFetch, *fakeMedia, *Scheduler, string) {
	t.Helper()
	dir := t.TempDir()
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
			return match(10, "tv"), nil
		},
	}
	sessions := NewSessions(st, newProcessor(media, &fakeMetadata{}, newFakeStore()), fetch.fetch, NoopNotifier{}, testLogger())
	sessions.heartbeatInterval = time.Hour
	scheduler := NewScheduler(sessions, st, SchedulerOptions{
		Interval:   time.Hour,
		DataDir:    dir,
		Logger:     testLogger(),
		RunOptions: run,
	})
	return st, fetch, media, scheduler, dir
}

func tvItemWithID(title string) Item {
	return Item{Title: title, MediaType: "tv", TMDBID: strPtr("10")}
}

func TestSchedulerRunOptionsReachFullSync(t *testing.T) {
	_, fetch, media, scheduler, _ := runOptionsHarness(t, RunOptions{Is4K: true, DefaultUserID: "7"})
	fetch.items["imdb:a"] = []Item{tvItemWithID("A")}
	scheduler.sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	if err := scheduler.runOnce(context.Background(), true); err != nil {
		t.Fatalf("runOnce: %v", err)
	}
	if len(media.tvCalls) != 1 {
		t.Fatalf("tv calls = %+v, want one request", media.tvCalls)
	}
	if got := media.tvCalls[0]; !got.Is4K || got.UserID != "7" {
		t.Fatalf("request = %+v, want Is4K=true UserID=7 from SchedulerOptions.RunOptions", got)
	}
}

func TestSchedulerRunOptionsReachQueuedSingleSync(t *testing.T) {
	_, fetch, media, scheduler, dir := runOptionsHarness(t, RunOptions{Is4K: true, DefaultUserID: "7"})
	fetch.items["imdb:a"] = []Item{tvItemWithID("A")}

	request := filepath.Join(dir, "sync_requests", "single_sync_20240101_000001_aaaaaaaa.json")
	writeJSONFile(t, request, map[string]any{"list_type": "imdb", "list_id": "a"})

	if err := scheduler.runOnce(context.Background(), false); err != nil {
		t.Fatalf("runOnce: %v", err)
	}
	if len(media.tvCalls) != 1 {
		t.Fatalf("tv calls = %+v, want one request", media.tvCalls)
	}
	if got := media.tvCalls[0]; !got.Is4K || got.UserID != "7" {
		t.Fatalf("request = %+v, want Is4K=true UserID=7 from SchedulerOptions.RunOptions", got)
	}
}

func TestResolveDataDirPrecedence(t *testing.T) {
	t.Run("data dir env wins", func(t *testing.T) {
		t.Setenv("LISTS_SYNC_DATA_DIR", "/tmp/explicit")
		t.Setenv("LISTS_SYNC_DB", "/tmp/db/list_sync.db")
		if got := resolveDataDir(); got != "/tmp/explicit" {
			t.Fatalf("resolveDataDir = %q", got)
		}
	})

	t.Run("database directory", func(t *testing.T) {
		t.Setenv("LISTS_SYNC_DATA_DIR", "")
		t.Setenv("LISTS_SYNC_DB", "/srv/listsync/state/list_sync.db")
		if got := resolveDataDir(); got != "/srv/listsync/state" {
			t.Fatalf("resolveDataDir = %q", got)
		}
	})

	t.Run("default", func(t *testing.T) {
		t.Setenv("LISTS_SYNC_DATA_DIR", "")
		t.Setenv("LISTS_SYNC_DB", "")
		if got := resolveDataDir(); got != "data" {
			t.Fatalf("resolveDataDir = %q", got)
		}
	})
}

func TestParsePauseFormats(t *testing.T) {
	cases := []string{
		"2026-12-13T12:00:00",
		"2026-12-13T12:00:00.123456",
		"2026-12-13T12:00:00Z",
	}
	for _, value := range cases {
		if _, err := parsePause(value); err != nil {
			t.Fatalf("parsePause(%q): %v", value, err)
		}
	}
	if _, err := parsePause("not a time"); err == nil {
		t.Fatalf("parsePause accepted garbage")
	}
}

// freshOptionsHarness is runOptionsHarness plus a FreshRunOptions hook.
func freshOptionsHarness(t *testing.T, run RunOptions, fresh func(context.Context) (RunOptions, error)) (*fakeSessionStore, *fakeFetch, *fakeMedia, *Scheduler, string) {
	t.Helper()
	dir := t.TempDir()
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
			return match(10, "tv"), nil
		},
	}
	sessions := NewSessions(st, newProcessor(media, &fakeMetadata{}, newFakeStore()), fetch.fetch, NoopNotifier{}, testLogger())
	sessions.heartbeatInterval = time.Hour
	scheduler := NewScheduler(sessions, st, SchedulerOptions{
		Interval:        time.Hour,
		DataDir:         dir,
		Logger:          testLogger(),
		RunOptions:      run,
		FreshRunOptions: fresh,
	})
	return st, fetch, media, scheduler, dir
}

func TestFreshRunOptionsReachSecondFullRun(t *testing.T) {
	var calls atomic.Int32
	st, fetch, media, scheduler, _ := freshOptionsHarness(t,
		RunOptions{Is4K: false, DefaultUserID: "1"},
		func(context.Context) (RunOptions, error) {
			if calls.Add(1) == 1 {
				return RunOptions{Is4K: false, DefaultUserID: "1"}, nil
			}
			return RunOptions{Is4K: true, DefaultUserID: "7"}, nil
		},
	)
	fetch.items["imdb:a"] = []Item{tvItemWithID("A")}
	scheduler.sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()

	waitFor(t, "initial full sync", func() bool { return st.startCount() >= 1 })
	if err := scheduler.Trigger(context.Background()); err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	waitFor(t, "second full sync", func() bool { return st.startCount() >= 2 })
	cancel()
	<-done

	first, second := media.tvCalls[0], media.tvCalls[1]
	if first.Is4K || first.UserID != "1" {
		t.Errorf("first run = %+v, want the first fresh options", first)
	}
	if !second.Is4K || second.UserID != "7" {
		t.Errorf("second run = %+v, want the changed fresh options without a restart", second)
	}
}

func TestFreshRunOptionsReachEachQueuedSingleRun(t *testing.T) {
	var calls atomic.Int32
	_, fetch, media, scheduler, dir := freshOptionsHarness(t,
		RunOptions{Is4K: false, DefaultUserID: "1"},
		func(context.Context) (RunOptions, error) {
			if calls.Add(1) == 1 {
				return RunOptions{Is4K: false, DefaultUserID: "1"}, nil
			}
			return RunOptions{Is4K: true, DefaultUserID: "7"}, nil
		},
	)
	fetch.items["imdb:a"] = []Item{tvItemWithID("A")}
	fetch.items["imdb:b"] = []Item{tvItemWithID("B")}

	writeJSONFile(t, filepath.Join(dir, "sync_requests", "single_sync_20240101_000001_aaaaaaaa.json"),
		map[string]any{"list_type": "imdb", "list_id": "a"})
	writeJSONFile(t, filepath.Join(dir, "sync_requests", "single_sync_20240101_000002_bbbbbbbb.json"),
		map[string]any{"list_type": "imdb", "list_id": "b"})

	if err := scheduler.runOnce(context.Background(), false); err != nil {
		t.Fatalf("runOnce: %v", err)
	}
	if len(media.tvCalls) != 2 {
		t.Fatalf("tv calls = %+v, want two queued runs", media.tvCalls)
	}
	if media.tvCalls[0].Is4K || media.tvCalls[0].UserID != "1" {
		t.Errorf("first queued = %+v", media.tvCalls[0])
	}
	if !media.tvCalls[1].Is4K || media.tvCalls[1].UserID != "7" {
		t.Errorf("second queued = %+v, want the changed fresh options", media.tvCalls[1])
	}
}

func TestFreshRunOptionsErrorFallsBackAndKeepsLooping(t *testing.T) {
	var buffer bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dir := t.TempDir()
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
			return match(10, "tv"), nil
		},
	}
	sessions := NewSessions(st, newProcessor(media, &fakeMetadata{}, newFakeStore()), fetch.fetch, NoopNotifier{}, logger)
	sessions.heartbeatInterval = time.Hour
	scheduler := NewScheduler(sessions, st, SchedulerOptions{
		Interval:   time.Hour,
		DataDir:    dir,
		Logger:     logger,
		RunOptions: RunOptions{Is4K: true, DefaultUserID: "9"},
		FreshRunOptions: func(context.Context) (RunOptions, error) {
			return RunOptions{}, errors.New("settings unavailable")
		},
	})
	fetch.items["imdb:a"] = []Item{tvItemWithID("A")}
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()

	waitFor(t, "initial full sync with the static fallback", func() bool { return st.startCount() >= 1 })
	if err := scheduler.Trigger(context.Background()); err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	waitFor(t, "a second run after the fresh-options error", func() bool { return st.startCount() >= 2 })
	cancel()
	<-done

	for _, call := range media.tvCalls[:2] {
		if !call.Is4K || call.UserID != "9" {
			t.Errorf("request = %+v, want the static RunOptions fallback", call)
		}
	}
	if !strings.Contains(buffer.String(), "using static defaults") {
		t.Errorf("log = %q, want the fallback warning", buffer.String())
	}
}

// --- in-process controller (appended) ---

// TestSchedulerCancelUnwindsRun proves Cancel cancels the run's context: the
// session records EndSync("cancelled"), the item already processed stays, and
// the scheduler is paused for the configured interval (one hour here).
func TestSchedulerCancelUnwindsRun(t *testing.T) {
	dir := t.TempDir()
	st := newFakeSessionStore()
	fetch := newFakeFetch()
	fetch.items["imdb:a"] = []Item{movieItemWithID("A"), movieItemWithID("B"), movieItemWithID("C")}

	var calls atomic.Int32
	var closed atomic.Bool
	started := make(chan struct{})
	media := &fakeMedia{byIDFn: func(ctx context.Context, _ int, _ string) (*seerr.MediaMatch, error) {
		if calls.Add(1) == 1 {
			return match(10, "movie"), nil
		}
		if closed.CompareAndSwap(false, true) {
			close(started)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	itemStore := newFakeStore()
	sessions := NewSessions(st, newProcessor(media, &fakeMetadata{}, itemStore), fetch.fetch, NoopNotifier{}, testLogger())
	sessions.heartbeatInterval = time.Hour
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})
	scheduler := NewScheduler(sessions, st, SchedulerOptions{
		Interval: time.Hour,
		DataDir:  dir,
		Logger:   testLogger(),
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()

	<-started
	if running, _, _ := scheduler.Running(); !running {
		t.Fatal("Running() = false during a run")
	}
	if err := scheduler.Trigger(context.Background()); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("Trigger during run = %v, want ErrAlreadyRunning", err)
	}
	if err := scheduler.TriggerSingle(context.Background(), "imdb", "a"); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("TriggerSingle during run = %v, want ErrAlreadyRunning", err)
	}

	if err := scheduler.Cancel(context.Background(), "job-1"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitFor(t, "cancelled end status", func() bool {
		for _, status := range st.endStatuses() {
			if status == "cancelled" {
				return true
			}
		}
		return false
	})
	if st.cancelCount() == 0 {
		t.Fatal("CancelSync was never called")
	}
	if len(itemStore.adds) == 0 {
		t.Fatal("the item processed before the cancel was not kept")
	}
	waitFor(t, "Running false after unwind", func() bool {
		running, _, _ := scheduler.Running()
		return !running
	})

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v, want context.Canceled", err)
	}

	raw, ok := scheduler.readCancelFile()["pause_until"].(string)
	if !ok {
		t.Fatal("cancel did not write pause_until")
	}
	until, err := parsePause(raw)
	if err != nil {
		t.Fatalf("parsePause(%q): %v", raw, err)
	}
	if remaining := time.Until(until); remaining < 59*time.Minute || remaining > 61*time.Minute {
		t.Fatalf("pause remaining = %v, want about one hour", remaining)
	}
}

// TestSchedulerCancelWithoutRun returns ErrNoRun and leaves the pause alone.
func TestSchedulerCancelWithoutRun(t *testing.T) {
	_, _, _, scheduler, _ := schedulerHarness(t)

	if err := scheduler.Cancel(context.Background(), "job-2"); !errors.Is(err, ErrNoRun) {
		t.Fatalf("Cancel = %v, want ErrNoRun", err)
	}
	if data := scheduler.readCancelFile(); len(data) != 0 {
		t.Fatalf("cancel_requests.json = %#v, want untouched", data)
	}
}

// TestSchedulerRunningIdle reports the idle state before any run.
func TestSchedulerRunningIdle(t *testing.T) {
	_, _, _, scheduler, _ := schedulerHarness(t)
	if running, sessionID, syncType := scheduler.Running(); running || sessionID != "" || syncType != "" {
		t.Fatalf("Running() = %v/%q/%q, want idle", running, sessionID, syncType)
	}
}

// TestSchedulerTriggerDeliversWake confirms a successful trigger starts a run.
func TestSchedulerTriggerDeliversWake(t *testing.T) {
	st, fetch, sessions, scheduler, _ := schedulerHarness(t)
	fetch.items["imdb:a"] = []Item{movieItemWithID("A")}
	sessions.SetListSource(fakeListSource{lists: []ListRef{{ListType: "imdb", ListID: "a"}}})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	waitFor(t, "initial sync", func() bool { return st.startCount() >= 1 })

	if err := scheduler.Trigger(context.Background()); err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	waitFor(t, "triggered run", func() bool { return st.startCount() >= 2 })
	cancel()
	<-done
}
