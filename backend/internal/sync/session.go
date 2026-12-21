package sync

// Session lifecycle on top of the per-item pipeline.
//
// Ports run_sync and sync_single_list from list_sync/main.py, including the
// sync_history bookkeeping: one session row per run, a heartbeat while it is
// alive, list summaries, cancellation, and the final status. Persistent rows
// for individual items are written by Processor.ProcessItem.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// SessionStore is the sync_history surface the sessions need.
type SessionStore interface {
	StartSync(ctx context.Context, p store.StartSyncParams) (int64, error)
	HeartbeatSync(ctx context.Context, sessionID string) error
	EndSync(ctx context.Context, sessionID string, status *string) error
	CancelSync(ctx context.Context, sessionID string) error
	ClearStaleSyncs(ctx context.Context, staleMinutes int) (int, error)
	UpdateSyncLists(ctx context.Context, sessionID, listType, listID string) error
	UpdateListSyncInfo(ctx context.Context, listType, listID string, itemCount int64) error
	GetListUserID(ctx context.Context, listType, listID string) (string, error)
	CurrentSync(ctx context.Context, clearStale bool) (*store.CurrentSync, error)
}

// ListRef identifies one configured list.
type ListRef struct {
	ListType string
	ListID   string
}

// FetchFunc loads a list's items. It is injected so the session code stays
// independent of every provider.
type FetchFunc func(ctx context.Context, list ListRef) ([]Item, error)

// ListSource supplies the configured lists for a full sync. It is optional:
// without one a full sync reports "no_lists".
type ListSource interface {
	Lists(ctx context.Context) ([]ListRef, error)
}

// RunOptions configures one session run.
type RunOptions struct {
	DryRun        bool
	Is4K          bool
	DefaultUserID string
}

// Sessions runs full and single-list syncs.
type Sessions struct {
	st       SessionStore
	proc     *Processor
	fetch    FetchFunc
	notifier Notifier
	logger   *slog.Logger

	// heartbeatInterval is settable for tests; 0 means 30s.
	heartbeatInterval time.Duration
	now               func() time.Time
	listSource        ListSource
}

// NewSessions builds a Sessions. A nil logger falls back to slog.Default.
func NewSessions(st SessionStore, proc *Processor, fetch FetchFunc, notifier Notifier, logger *slog.Logger) *Sessions {
	if logger == nil {
		logger = slog.Default()
	}
	return &Sessions{
		st:                st,
		proc:              proc,
		fetch:             fetch,
		notifier:          notifier,
		logger:            logger,
		heartbeatInterval: 30 * time.Second,
		now:               time.Now,
	}
}

// SetListSource installs the list provider used by RunSync.
func (s *Sessions) SetListSource(source ListSource) { s.listSource = source }

// RunSync performs a full sync of every configured list.
func (s *Sessions) RunSync(ctx context.Context, opts RunOptions) (*Results, error) {
	results := NewResults()

	sessionID, err := s.newSessionID()
	if err != nil {
		return results, err
	}
	syncID, err := s.st.StartSync(ctx, store.StartSyncParams{SessionID: sessionID, SyncType: "full"})
	if err != nil {
		return results, fmt.Errorf("start full sync: %w", err)
	}

	heartbeat := s.startHeartbeat(sessionID)
	defer heartbeat.stop()

	s.logger.Info(fmt.Sprintf("========== SYNC START [FULL] - Session: %s ==========", sessionID))

	if err := s.runFull(ctx, sessionID, syncID, opts, results); err != nil {
		s.finishSync(ctx, sessionID, "FULL", "failed")
		return results, err
	}
	return results, nil
}

// SyncSingleList performs a sync of exactly one list.
func (s *Sessions) SyncSingleList(ctx context.Context, list ListRef, opts RunOptions) (*Results, error) {
	results := NewResults()

	sessionID, err := s.newSessionID()
	if err != nil {
		return results, err
	}
	syncID, err := s.st.StartSync(ctx, store.StartSyncParams{SessionID: sessionID, SyncType: "single"})
	if err != nil {
		return results, fmt.Errorf("start single list sync: %w", err)
	}

	heartbeat := s.startHeartbeat(sessionID)
	defer heartbeat.stop()

	// store.StartSyncParams has no list columns, so the single-list context is
	// recorded immediately after the row exists (Python passes them to
	// start_sync_in_db directly).
	if err := s.st.UpdateSyncLists(ctx, sessionID, list.ListType, list.ListID); err != nil {
		s.logger.Warn("record list on sync session", "list", listKey(list), "error", err)
	}

	s.logger.Info(fmt.Sprintf("========== SYNC START [SINGLE] - Session: %s - List: %s ==========",
		sessionID, listKey(list)))

	if err := s.runSingle(ctx, sessionID, syncID, list, opts, results); err != nil {
		s.finishSync(ctx, sessionID, "SINGLE", "failed")
		return results, err
	}
	return results, nil
}

// runFull is the body of RunSync, split out so the outer function can mark the
// session failed on an unexpected error.
func (s *Sessions) runFull(ctx context.Context, sessionID string, syncID int64, opts RunOptions, results *Results) error {
	lists, err := s.loadLists(ctx)
	if err != nil {
		return fmt.Errorf("load lists: %w", err)
	}
	if len(lists) == 0 {
		s.logger.Warn("no lists configured")
		s.finishSync(ctx, sessionID, "FULL", "no_lists")
		return nil
	}

	fetches, items := s.fetchAll(ctx, lists, opts.DefaultUserID)
	if ctx.Err() != nil {
		s.cancelRun(ctx, sessionID, "FULL")
		return nil
	}

	failed := 0
	for _, fetch := range fetches {
		if fetch.failed {
			failed++
		}
	}

	if len(items) == 0 {
		// Python records the list summary even on this early exit.
		s.updateSyncLists(ctx, sessionID, fetches)
		if failed > 0 {
			s.logger.Warn("no media items found; one or more lists could not be read",
				"failed", failed, "lists", len(fetches))
			s.finishSync(ctx, sessionID, "FULL", "failed")
			return nil
		}
		s.logger.Warn("no media items found in configured lists")
		s.finishSync(ctx, sessionID, "FULL", "no_items")
		return nil
	}

	s.updateSyncLists(ctx, sessionID, fetches)
	for _, fetch := range fetches {
		if err := s.st.UpdateListSyncInfo(ctx, fetch.ref.ListType, fetch.ref.ListID, int64(fetch.count)); err != nil {
			s.logger.Warn("update list sync info", "list", listKey(fetch.ref), "error", err)
		}
	}

	processOpts := ProcessOptions{
		SyncID:        syncID,
		DryRun:        opts.DryRun,
		Is4K:          opts.Is4K,
		DefaultUserID: opts.DefaultUserID,
	}
	for _, item := range items {
		if ctx.Err() != nil {
			s.cancelRun(ctx, sessionID, "FULL")
			return nil
		}
		res := s.processItem(ctx, item, processOpts)
		results.Record(res, res.Year)
		s.logger.Debug("processed item", "title", res.Title, "status", res.Status)
		if res.Status == StatusCancelled || results.Cancelled {
			s.cancelRun(ctx, sessionID, "FULL")
			return nil
		}
	}

	if !opts.DryRun && s.notifier != nil {
		s.notifier.SyncComplete(ctx, false, results)
	}
	s.finishSync(ctx, sessionID, "FULL", "completed")
	return nil
}

// runSingle is the body of SyncSingleList.
func (s *Sessions) runSingle(ctx context.Context, sessionID string, syncID int64, list ListRef, opts RunOptions, results *Results) error {
	// A list's own requester wins; otherwise the run's default (the engine
	// passes overseerr_user_id here) and finally Python's "1".
	requester := strings.TrimSpace(opts.DefaultUserID)
	if requester == "" {
		requester = "1"
	}
	userID, err := s.st.GetListUserID(ctx, list.ListType, list.ListID)
	if err != nil {
		s.logger.Warn("load list requester", "list", listKey(list), "error", err)
	} else if userID != "" {
		requester = userID
	}

	items, err := s.fetch(ctx, list)
	if err != nil {
		s.logger.Error("fetch list", "list", listKey(list), "error", err)
		s.finishSync(ctx, sessionID, "SINGLE", "failed")
		return nil
	}
	if ctx.Err() != nil {
		s.cancelRun(ctx, sessionID, "SINGLE")
		return nil
	}
	if len(items) == 0 {
		s.logger.Info("single list sync: list is empty", "list", listKey(list))
		s.finishSync(ctx, sessionID, "SINGLE", "no_items")
		return nil
	}

	fallback := SourceList{ListType: list.ListType, ListID: list.ListID, UserID: requester}
	processOpts := ProcessOptions{
		SyncID:        syncID,
		DryRun:        opts.DryRun,
		Is4K:          opts.Is4K,
		DefaultUserID: requester,
		Fallback:      &fallback,
	}
	for _, item := range items {
		if ctx.Err() != nil {
			s.cancelRun(ctx, sessionID, "SINGLE")
			return nil
		}
		res := s.processItem(ctx, item, processOpts)
		results.Record(res, res.Year)
		s.logger.Debug("processed item", "title", res.Title, "status", res.Status)
		if res.Status == StatusCancelled || results.Cancelled {
			s.cancelRun(ctx, sessionID, "SINGLE")
			return nil
		}
	}

	if err := s.st.UpdateListSyncInfo(ctx, list.ListType, list.ListID, int64(len(items))); err != nil {
		s.logger.Warn("update list sync info", "list", listKey(list), "error", err)
	}
	if !opts.DryRun && s.notifier != nil {
		s.notifier.SyncComplete(ctx, true, results)
	}
	s.finishSync(ctx, sessionID, "SINGLE", "completed")
	return nil
}

// processItem runs one item and converts an unexpected processor fault into an
// error result, matching Python's per-item try/except.
func (s *Sessions) processItem(ctx context.Context, item Item, opts ProcessOptions) ItemResult {
	res, err := s.proc.ProcessItem(ctx, item, opts)
	if err == nil {
		return res
	}
	s.logger.Error("process item", "title", item.Title, "error", err)
	return ItemResult{
		Title:        item.Title,
		MediaType:    item.MediaType,
		Year:         item.Year,
		IMDBID:       item.IMDBID,
		TMDBID:       item.TMDBID,
		Status:       StatusError,
		ErrorMessage: err.Error(),
	}
}

// listFetch is one list's fetch outcome.
type listFetch struct {
	ref    ListRef
	count  int
	failed bool
}

// fetchAll loads every list in order, keeping the successful items.
//
// Each item is tagged with the list and requester it came from, and items
// that identify the same title across lists are merged (Python's
// fetch_all_lists). Without the source tags a full sync has no list context,
// so persistence skips synced_items/item_lists and the pipeline re-requests
// every item on each run.
func (s *Sessions) fetchAll(ctx context.Context, lists []ListRef, defaultUser string) ([]listFetch, []Item) {
	fetches := make([]listFetch, 0, len(lists))
	items := make([]Item, 0)
	for _, list := range lists {
		if ctx.Err() != nil {
			break
		}
		s.logger.Debug("fetching list", "list", listKey(list))
		listItems, err := s.fetch(ctx, list)
		if err != nil {
			s.logger.Error("fetch list", "list", listKey(list), "error", err)
			fetches = append(fetches, listFetch{ref: list, failed: true})
			continue
		}
		fetches = append(fetches, listFetch{ref: list, count: len(listItems)})
		source := SourceList{
			ListType: list.ListType,
			ListID:   list.ListID,
			UserID:   s.listRequester(ctx, list, defaultUser),
		}
		for _, item := range listItems {
			// Python strips backslashes and skips entries with an empty title.
			title := strings.TrimSpace(strings.ReplaceAll(item.Title, "\\", ""))
			if title == "" {
				s.logger.Warn("skipping item with empty title", "list", listKey(list))
				continue
			}
			item.Title = title
			item.SourceLists = appendSourceList(item.SourceLists, source)
			items = append(items, item)
		}
	}
	return fetches, dedupeItems(items)
}

// listRequester resolves the Seerr user a list's items request as: the list's
// stored user, then the run default, then Python's "1".
func (s *Sessions) listRequester(ctx context.Context, list ListRef, defaultUser string) string {
	userID, err := s.st.GetListUserID(ctx, list.ListType, list.ListID)
	if err != nil {
		s.logger.Warn("load list requester", "list", listKey(list), "error", err)
	} else if trimmed := strings.TrimSpace(userID); trimmed != "" {
		return trimmed
	}
	if trimmed := strings.TrimSpace(defaultUser); trimmed != "" {
		return trimmed
	}
	return "1"
}

// appendSourceList adds source unless an identical list/user entry is already
// present. It copies the slice so caller-owned item data is never mutated.
func appendSourceList(existing []SourceList, source SourceList) []SourceList {
	for _, item := range existing {
		if item.ListType == source.ListType && item.ListID == source.ListID && item.UserID == source.UserID {
			return existing
		}
	}
	out := make([]SourceList, len(existing), len(existing)+1)
	copy(out, existing)
	return append(out, source)
}

// dedupeItems merges items that identify the same title across lists, keeping
// first-seen order: IMDb id first, then TMDB id, then title|year|media type.
// Duplicate items contribute their source lists to the kept item.
func dedupeItems(items []Item) []Item {
	seenIMDb := make(map[string]int)
	seenTMDB := make(map[string]int)
	seenTitle := make(map[string]int)
	unique := make([]Item, 0, len(items))

	for _, item := range items {
		index := -1
		switch {
		case item.IMDBID != nil && *item.IMDBID != "":
			if existing, ok := seenIMDb[*item.IMDBID]; ok {
				index = existing
			} else {
				seenIMDb[*item.IMDBID] = len(unique)
			}
		case item.TMDBID != nil && *item.TMDBID != "":
			if existing, ok := seenTMDB[*item.TMDBID]; ok {
				index = existing
			} else {
				seenTMDB[*item.TMDBID] = len(unique)
			}
		default:
			year := ""
			if item.Year != nil {
				year = fmt.Sprintf("%d", *item.Year)
			}
			key := item.Title + "|" + year + "|" + item.MediaType
			if existing, ok := seenTitle[key]; ok {
				index = existing
			} else {
				seenTitle[key] = len(unique)
			}
		}

		if index >= 0 {
			for _, source := range item.SourceLists {
				unique[index].SourceLists = appendSourceList(unique[index].SourceLists, source)
			}
			continue
		}
		copied := item
		copied.SourceLists = append([]SourceList(nil), item.SourceLists...)
		unique = append(unique, copied)
	}
	return unique
}

// loadLists returns the configured lists.
func (s *Sessions) loadLists(ctx context.Context) ([]ListRef, error) {
	if s.listSource == nil {
		return nil, nil
	}
	return s.listSource.Lists(ctx)
}

// updateSyncLists stores Python's summary for a full sync.
func (s *Sessions) updateSyncLists(ctx context.Context, sessionID string, fetches []listFetch) {
	if len(fetches) == 0 {
		return
	}
	refs := make([]ListRef, len(fetches))
	for i, fetch := range fetches {
		refs[i] = fetch.ref
	}
	listType, listID := syncListSummary(refs)
	if err := s.st.UpdateSyncLists(ctx, sessionID, listType, listID); err != nil {
		s.logger.Warn("update sync lists", "session", sessionID, "error", err)
	}
}

// syncListSummary reproduces update_sync_lists_in_db from database.py: the
// type column is the single shared type, or "multiple(N types)"; the id column
// is every "type:id" joined with commas.
func syncListSummary(refs []ListRef) (string, string) {
	parts := make([]string, 0, len(refs))
	types := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		parts = append(parts, listKey(ref))
		types[ref.ListType] = struct{}{}
	}
	listID := strings.Join(parts, ",")

	if len(types) == 1 {
		for listType := range types {
			return listType, listID
		}
	}
	return fmt.Sprintf("multiple(%d types)", len(types)), listID
}

// cancelRun records a cancellation and closes the session.
func (s *Sessions) cancelRun(ctx context.Context, sessionID, kind string) {
	s.logger.Warn("sync cancelled", "session", sessionID)
	cleanup := context.WithoutCancel(ctx)
	if err := s.st.CancelSync(cleanup, sessionID); err != nil {
		s.logger.Error("cancel sync", "session", sessionID, "error", err)
	}
	s.finishSync(ctx, sessionID, kind, "cancelled")
}

// finishSync logs the end marker and closes the session row.
//
// store.EndSync only accepts a status: total_items, items_requested,
// items_skipped and items_errors are not parameters of the Go method (it was
// built that way deliberately), so those sync_history columns keep their
// database defaults instead of Python's counts.
func (s *Sessions) finishSync(ctx context.Context, sessionID, kind, status string) {
	cleanup := context.WithoutCancel(ctx)
	if err := s.st.EndSync(cleanup, sessionID, &status); err != nil {
		s.logger.Error("end sync", "session", sessionID, "status", status, "error", err)
	}
	s.logger.Info(fmt.Sprintf("========== SYNC COMPLETE [%s] - Session: %s - Status: %s ==========",
		kind, sessionID, strings.ToUpper(status)))
}

// newSessionID builds `YYYYMMDD_HHMMSS_` plus 8 lowercase hex characters,
// matching Python's strftime + uuid4()[:8].
func (s *Sessions) newSessionID() (string, error) {
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return s.now().Format("20060102_150405") + "_" + hex.EncodeToString(suffix), nil
}

// heartbeat keeps the session row alive until stopped.
type heartbeat struct {
	done chan struct{}
	wait func()
}

// startHeartbeat starts the 30-second heartbeat goroutine.
func (s *Sessions) startHeartbeat(sessionID string) *heartbeat {
	interval := s.heartbeatInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}

	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := s.st.HeartbeatSync(context.Background(), sessionID); err != nil {
					s.logger.Warn("sync heartbeat failed", "session", sessionID, "error", err)
				}
			}
		}
	}()

	return &heartbeat{
		done: done,
		wait: func() {
			close(done)
			<-finished
		},
	}
}

// stop ends the heartbeat and waits for the goroutine, so a finished session
// never leaves one behind.
func (h *heartbeat) stop() { h.wait() }

func listKey(list ListRef) string {
	return list.ListType + ":" + list.ListID
}
