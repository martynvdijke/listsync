// Package sync implements the per-item sync pipeline: match a provider item to
// a Seerr title, decide whether to request it, submit one request per
// requesting user, and persist the outcome.
//
// It is a port of process_media_item from list_sync/main.py plus its
// persistence helpers (save_sync_result, persist_item). The three dependencies
// are narrow interfaces so the pipeline can be exercised without HTTP or
// SQLite.
package sync

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/seerr"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

// Status values that can appear on an ItemResult.
const (
	StatusRequested        = "requested"
	StatusAlreadyRequested = "already_requested"
	StatusAlreadyAvailable = "already_available"
	StatusSkipped          = "skipped"
	StatusNotFound         = "not_found"
	StatusError            = "error"
	StatusRequestFailed    = "request_failed"
	StatusWouldBeSynced    = "would_be_synced"

	// StatusCancelled is returned when ctx was already cancelled before the
	// item was processed. Python's process_media_item returns the same status
	// and writes nothing, so neither do we: no synced_items or sync_items
	// rows are touched for a cancelled item.
	StatusCancelled = "cancelled"
)

// SourceList is one list an item was seen in.
type SourceList struct {
	ListType string
	ListID   string
	UserID   string
}

// Item is one provider entry awaiting sync.
type Item struct {
	Title        string
	MediaType    string // "movie" | "tv" | "" (treated as unknown)
	Year         *int
	IMDBID       *string
	TMDBID       *string // may be a numeric string, as providers emit
	SeasonNumber *int
	SourceLists  []SourceList
}

// ItemResult is the outcome of processing one item.
type ItemResult struct {
	Title        string
	MediaType    string
	Year         *int
	IMDBID       *string
	TMDBID       *string
	OverseerrID  *int64
	Status       string
	ErrorMessage string
	ItemID       int64
	Sources      []SourceList
}

// ProcessOptions controls one item's processing.
type ProcessOptions struct {
	SyncID        int64 // 0 = no sync_items rows written
	DryRun        bool
	Is4K          bool
	DefaultUserID string // Seerr fallback requester, "1" when empty
	// Fallback supplies a source list when Item.SourceLists is empty, for
	// callers that process one list at a time and know the context.
	Fallback *SourceList
}

// MediaClient is the Seerr surface the pipeline needs.
type MediaClient interface {
	MediaByTMDBID(ctx context.Context, tmdbID int, mediaType string) (*seerr.MediaMatch, error)
	SearchMedia(ctx context.Context, title, mediaType string, year *int) (*seerr.MediaMatch, error)
	MediaState(ctx context.Context, mediaID int, mediaType string, is4K bool) (seerr.MediaState, error)
	RequestMovie(ctx context.Context, tmdbID int, userID string, is4K bool) (seerr.RequestResult, error)
	RequestTV(ctx context.Context, tmdbID int, numberOfSeasons int, userID string, is4K bool) (seerr.RequestResult, error)
	RequestSeason(ctx context.Context, tmdbID int, season int, userID string, is4K bool) (seerr.RequestResult, error)
}

// MetadataClient is the TMDB surface the pipeline needs.
type MetadataClient interface {
	Available() bool
	ResolveIMDBID(ctx context.Context, imdbID, mediaType string) (*tmdb.Found, error)
	SearchByTitle(ctx context.Context, title string, year *int, mediaType string) (*tmdb.Found, error)
}

// ItemStore is the persistence surface the pipeline needs.
type ItemStore interface {
	ShouldSyncItem(ctx context.Context, overseerrID int64) (bool, error)
	SaveSyncResult(ctx context.Context, p store.SaveSyncResultParams) (int64, error)
	AddSyncItem(ctx context.Context, p store.AddSyncItemParams) (int64, error)
}

// Processor runs the per-item pipeline.
type Processor struct {
	media    MediaClient
	metadata MetadataClient
	items    ItemStore
	logger   *slog.Logger
}

// NewProcessor builds a Processor. A nil logger falls back to slog.Default.
func NewProcessor(media MediaClient, metadata MetadataClient, items ItemStore, logger *slog.Logger) *Processor {
	if logger == nil {
		logger = slog.Default()
	}
	return &Processor{media: media, metadata: metadata, items: items, logger: logger}
}

// trailingYear matches a trailing year, optionally parenthesised, with optional
// surrounding whitespace. It mirrors `\s*\(?(?:19|20)\d{2}\)?$` from Python.
var trailingYear = regexp.MustCompile(`\s*\(?(?:19|20)\d{2}\)?$`)

// ProcessItem runs the full pipeline for one item.
//
// A non-nil error is reserved for a programming fault; every expected failure
// (no match, Seerr rejecting a request, a store error while saving) is folded
// into a StatusError result, exactly as Python's outer try/except does.
func (p *Processor) ProcessItem(ctx context.Context, item Item, opts ProcessOptions) (ItemResult, error) {
	// 1. Cancellation: reported, but no rows are written.
	if ctx.Err() != nil {
		return ItemResult{
			Title:     strings.TrimSpace(item.Title),
			MediaType: defaultMediaType(item.MediaType),
			Year:      item.Year,
			IMDBID:    item.IMDBID,
			TMDBID:    item.TMDBID,
			Status:    StatusCancelled,
			Sources:   p.sources(item, opts),
		}, nil
	}

	// 2. Normalise.
	title := normaliseTitle(item.Title)
	mediaType := defaultMediaType(item.MediaType)
	year := item.Year
	imdbID := item.IMDBID
	tmdbID := item.TMDBID
	seasonNumber := item.SeasonNumber

	res := ItemResult{
		Title:     title,
		MediaType: mediaType,
		Year:      year,
		IMDBID:    imdbID,
		TMDBID:    tmdbID,
	}
	sources := p.sources(item, opts)
	res.Sources = sources

	// 3. Search title: drop a trailing year only when text remains.
	searchTitle := stripTrailingYear(title)

	// 4. Dry run: no Seerr/TMDB calls, no rows.
	if opts.DryRun {
		res.Status = StatusWouldBeSynced
		return res, nil
	}

	// 5. Match chain. First hit wins.
	match, err := p.findMatch(ctx, &res, mediaType, searchTitle, year, imdbID, tmdbID)
	if err != nil {
		return p.fail(ctx, res, opts, sources, err)
	}
	if match == nil {
		// 6. Not found: one synced_items result per source, one sync_items row
		// per source (Python writes no synced_items rows without a source).
		res.Status = StatusNotFound
		if persistErr := p.persist(ctx, &res, opts, sources, ""); persistErr != nil {
			return p.fail(ctx, res, opts, sources, persistErr)
		}
		return res, nil
	}

	// 7. Seerr's media id. MediaMatch.TMDBID carries it: Seerr reports the
	// TMDB id as the identifier on direct lookups, and the result id on a
	// search, which is what Python feeds to get_media_state/request_media.
	if match.TMDBID <= 0 {
		return p.fail(ctx, res, opts, sources,
			fmt.Errorf("invalid Seerr ID format: %d", match.TMDBID))
	}
	overseerrID := int64(match.TMDBID)
	res.OverseerrID = &overseerrID

	// 8. Source lists already built above; nothing more to do.
	if len(sources) == 0 {
		p.logger.Error("no source lists found for item; continuing without list linkage",
			"title", title, "tmdb_id", derefString(tmdbID))
	}

	// 9. Distinct requesters in first-seen order.
	requesters := collectRequesters(sources, opts.DefaultUserID)
	p.logger.Info("requesting item",
		"title", title, "overseerr_id", overseerrID, "users", requesters)

	// 10. Recently synced: record the skip, which preserves last_synced.
	shouldSync, err := p.items.ShouldSyncItem(ctx, overseerrID)
	if err != nil {
		return p.fail(ctx, res, opts, sources, err)
	}
	if !shouldSync {
		res.Status = StatusSkipped
		if persistErr := p.persist(ctx, &res, opts, sources, ""); persistErr != nil {
			return p.fail(ctx, res, opts, sources, persistErr)
		}
		return res, nil
	}

	// 11. Library/request state.
	state, err := p.media.MediaState(ctx, int(overseerrID), match.MediaType, opts.Is4K)
	if err != nil {
		return p.fail(ctx, res, opts, sources, err)
	}

	if state.Available {
		res.Status = StatusAlreadyAvailable
		if persistErr := p.persist(ctx, &res, opts, sources, ""); persistErr != nil {
			return p.fail(ctx, res, opts, sources, persistErr)
		}
		return res, nil
	}

	usersToRequest := missingRequesters(requesters, state.RequestedByUserIDs)
	if len(usersToRequest) == 0 {
		res.Status = StatusAlreadyRequested
		if persistErr := p.persist(ctx, &res, opts, sources, ""); persistErr != nil {
			return p.fail(ctx, res, opts, sources, persistErr)
		}
		return res, nil
	}

	// 12 + 13. One submit per missing user; aggregate the statuses.
	statuses := make([]seerr.RequestStatus, 0, len(usersToRequest))
	for _, userID := range usersToRequest {
		statuses = append(statuses, p.submit(ctx, match, overseerrID, state, seasonNumber, userID, opts.Is4K))
	}

	finalStatus := aggregate(statuses)
	res.Status = finalStatus

	// 14. Persist final status for every source.
	if persistErr := p.persist(ctx, &res, opts, sources, ""); persistErr != nil {
		return p.fail(ctx, res, opts, sources, persistErr)
	}
	return res, nil
}

// findMatch walks methods 1-4 and returns the first hit, or nil.
func (p *Processor) findMatch(
	ctx context.Context,
	res *ItemResult,
	mediaType, searchTitle string,
	year *int,
	imdbID, tmdbID *string,
) (*seerr.MediaMatch, error) {
	// M1: direct TMDB id lookup.
	if tmdbID != nil {
		if id, err := strconv.Atoi(strings.TrimSpace(*tmdbID)); err == nil && id != 0 {
			p.logger.Info("match method 1: direct TMDB id lookup", "tmdb_id", id)
			match, err := p.media.MediaByTMDBID(ctx, id, mediaType)
			if err != nil {
				return nil, err
			}
			if match != nil {
				return match, nil
			}
		} else if err != nil {
			p.logger.Warn("invalid TMDB id", "tmdb_id", *tmdbID)
		}
	}

	// M2: IMDb id -> TMDB /find -> Seerr.
	if imdbID != nil && *imdbID != "" && p.metadata.Available() {
		p.logger.Info("match method 2: IMDb id to TMDB", "imdb_id", *imdbID)
		found, err := p.metadata.ResolveIMDBID(ctx, *imdbID, mediaType)
		if err != nil {
			// TMDB lookups are best-effort; treat a failure as "no result".
			p.logger.Warn("TMDB could not resolve IMDb id", "imdb_id", *imdbID, "error", err)
		} else if found != nil {
			match, err := p.media.MediaByTMDBID(ctx, found.TMDBID, found.MediaType)
			if err != nil {
				return nil, err
			}
			if match != nil {
				resolved := strconv.Itoa(found.TMDBID)
				res.TMDBID = &resolved
				res.MediaType = found.MediaType
				return match, nil
			}
		}
	}

	// M3: title/year -> TMDB search -> Seerr.
	if p.metadata.Available() {
		p.logger.Info("match method 3: title search on TMDB", "title", searchTitle, "year", derefInt(year))
		found, err := p.metadata.SearchByTitle(ctx, searchTitle, year, mediaType)
		if err != nil {
			p.logger.Warn("TMDB title search failed", "title", searchTitle, "error", err)
		} else if found != nil {
			match, err := p.media.MediaByTMDBID(ctx, found.TMDBID, mediaType)
			if err != nil {
				return nil, err
			}
			if match != nil {
				resolved := strconv.Itoa(found.TMDBID)
				res.TMDBID = &resolved
				return match, nil
			}
		}
	}

	// M4: Seerr title search, least reliable.
	p.logger.Warn("match method 4: falling back to Seerr title search", "title", searchTitle)
	return p.media.SearchMedia(ctx, searchTitle, mediaType, year)
}

// submit issues one request and converts a transport error into a failed
// status, matching Python's per-user error handling.
func (p *Processor) submit(
	ctx context.Context,
	match *seerr.MediaMatch,
	overseerrID int64,
	state seerr.MediaState,
	seasonNumber *int,
	userID string,
	is4K bool,
) seerr.RequestStatus {
	var (
		result seerr.RequestResult
		err    error
	)
	switch {
	case match.MediaType == "tv" && seasonNumber != nil:
		result, err = p.media.RequestSeason(ctx, int(overseerrID), *seasonNumber, userID, is4K)
	case match.MediaType == "tv":
		seasons := state.NumberOfSeasons
		if seasons <= 0 {
			seasons = 1
		}
		result, err = p.media.RequestTV(ctx, int(overseerrID), seasons, userID, is4K)
	default:
		result, err = p.media.RequestMovie(ctx, int(overseerrID), userID, is4K)
	}
	if err != nil {
		p.logger.Error("request failed", "overseerr_id", overseerrID, "user", userID, "error", err)
		return seerr.StatusError
	}
	return result.Status
}

// aggregate folds per-user request statuses into the item status.
func aggregate(statuses []seerr.RequestStatus) string {
	sawAlreadyRequested := false
	for _, status := range statuses {
		switch status {
		case seerr.StatusSuccess:
			return StatusRequested
		case seerr.StatusAlreadyRequested:
			sawAlreadyRequested = true
		}
	}
	if sawAlreadyRequested {
		return StatusAlreadyRequested
	}
	return StatusRequestFailed
}

// persist writes one synced_items result per source and one sync_items row per
// source (or a single row without list fields when there are no sources).
// It stops at the first error, which the caller turns into StatusError.
func (p *Processor) persist(ctx context.Context, res *ItemResult, opts ProcessOptions, sources []SourceList, errMsg string) error {
	for _, source := range sources {
		itemID, err := p.items.SaveSyncResult(ctx, store.SaveSyncResultParams{
			Title:       res.Title,
			MediaType:   res.MediaType,
			Year:        yearToInt64(res.Year),
			IMDBID:      res.IMDBID,
			TMDBID:      res.TMDBID,
			OverseerrID: res.OverseerrID,
			Status:      res.Status,
			Sources: []store.SyncSourceList{{
				ListType: source.ListType,
				ListID:   source.ListID,
				UserID:   source.UserID,
			}},
		})
		if err != nil {
			return err
		}
		res.ItemID = itemID
	}

	if opts.SyncID == 0 || opts.DryRun || res.Status == StatusWouldBeSynced || res.Status == StatusCancelled {
		return nil
	}

	if len(sources) == 0 {
		return p.addSyncItem(ctx, opts.SyncID, res, nil, errMsg)
	}
	for i := range sources {
		if err := p.addSyncItem(ctx, opts.SyncID, res, &sources[i], errMsg); err != nil {
			return err
		}
	}
	return nil
}

// addSyncItem writes a single sync_items row.
func (p *Processor) addSyncItem(ctx context.Context, syncID int64, res *ItemResult, source *SourceList, errMsg string) error {
	title := res.Title
	mediaType := res.MediaType
	status := res.Status
	var listType, listID *string
	if source != nil {
		// A provided list is written as-is; Python stores the value it has,
		// including an empty string. nil means "no list context at all".
		listType = &source.ListType
		listID = &source.ListID
	}
	var itemID *int64
	if res.ItemID != 0 {
		id := res.ItemID
		itemID = &id
	}
	_, err := p.items.AddSyncItem(ctx, store.AddSyncItemParams{
		SyncID:       syncID,
		ItemID:       itemID,
		Title:        &title,
		MediaType:    &mediaType,
		Year:         yearToInt64(res.Year),
		IMDBID:       res.IMDBID,
		TMDBID:       res.TMDBID,
		OverseerrID:  res.OverseerrID,
		Status:       &status,
		ListType:     listType,
		ListID:       listID,
		ErrorDetails: stringPtr(errMsg),
	})
	return err
}

// fail mirrors Python's outer except: mark the result as an error and try to
// persist it with a nil Seerr id. A failure to save the error is logged only.
func (p *Processor) fail(ctx context.Context, res ItemResult, opts ProcessOptions, sources []SourceList, cause error) (ItemResult, error) {
	p.logger.Error("item processing failed", "title", res.Title, "error", cause)
	res.Status = StatusError
	res.ErrorMessage = cause.Error()
	res.OverseerrID = nil
	res.ItemID = 0
	if err := p.persist(ctx, &res, opts, sources, cause.Error()); err != nil {
		p.logger.Error("failed to persist error outcome", "title", res.Title, "error", err)
	}
	return res, nil
}

// sources returns the item's source lists, or the caller-supplied fallback.
func (p *Processor) sources(item Item, opts ProcessOptions) []SourceList {
	if len(item.SourceLists) > 0 {
		out := make([]SourceList, len(item.SourceLists))
		copy(out, item.SourceLists)
		return out
	}
	if opts.Fallback != nil {
		return []SourceList{*opts.Fallback}
	}
	return nil
}

// collectRequesters returns distinct user ids in first-seen order, using
// defaultUserID for lists with no user and when no sources exist at all.
func collectRequesters(sources []SourceList, defaultUserID string) []string {
	fallback := strings.TrimSpace(defaultUserID)
	if fallback == "" {
		fallback = "1"
	}
	seen := make(map[string]struct{}, len(sources))
	userIDs := make([]string, 0, len(sources))
	for _, source := range sources {
		userID := strings.TrimSpace(source.UserID)
		if userID == "" {
			userID = fallback
		}
		if _, ok := seen[userID]; ok {
			continue
		}
		seen[userID] = struct{}{}
		userIDs = append(userIDs, userID)
	}
	if len(userIDs) == 0 {
		userIDs = append(userIDs, fallback)
	}
	return userIDs
}

// missingRequesters is requesters minus the users Seerr already has a request
// from, preserving requesters order.
func missingRequesters(requesters, existing []string) []string {
	have := make(map[string]struct{}, len(existing))
	for _, userID := range existing {
		have[userID] = struct{}{}
	}
	missing := make([]string, 0, len(requesters))
	for _, userID := range requesters {
		if _, ok := have[userID]; ok {
			continue
		}
		missing = append(missing, userID)
	}
	return missing
}

// normaliseTitle trims and strips backslashes.
func normaliseTitle(title string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.TrimSpace(title), "\\", ""))
}

// stripTrailingYear removes a trailing (19xx)/(20xx) when text remains.
func stripTrailingYear(title string) string {
	stripped := strings.TrimSpace(trailingYear.ReplaceAllString(title, ""))
	if stripped == "" {
		return title
	}
	return stripped
}

func defaultMediaType(mediaType string) string {
	mediaType = strings.TrimSpace(mediaType)
	if mediaType == "" {
		return "unknown"
	}
	return mediaType
}

func yearToInt64(year *int) *int64 {
	if year == nil {
		return nil
	}
	value := int64(*year)
	return &value
}

func stringPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func derefString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func derefInt(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}
