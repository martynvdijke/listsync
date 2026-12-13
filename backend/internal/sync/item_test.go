package sync

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/seerr"
	"github.com/martynvdijke/listsync/backend/internal/store"
	"github.com/martynvdijke/listsync/backend/internal/tmdb"
)

// --- fakes ---------------------------------------------------------------

type tvRequest struct {
	ID      int
	Seasons int
	UserID  string
	Is4K    bool
}

type seasonRequest struct {
	ID     int
	Season int
	UserID string
	Is4K   bool
}

type fakeMedia struct {
	byIDFn   func(ctx context.Context, id int, mediaType string) (*seerr.MediaMatch, error)
	searchFn func(ctx context.Context, title, mediaType string, year *int) (*seerr.MediaMatch, error)
	stateFn  func(ctx context.Context, id int, mediaType string, is4K bool) (seerr.MediaState, error)
	movieFn  func(ctx context.Context, id int, userID string, is4K bool) (seerr.RequestResult, error)
	tvFn     func(ctx context.Context, id, seasons int, userID string, is4K bool) (seerr.RequestResult, error)
	seasonFn func(ctx context.Context, id, season int, userID string, is4K bool) (seerr.RequestResult, error)

	byIDCalls   [][2]any
	searchCalls []string
	stateCalls  []int
	movieCalls  []string
	tvCalls     []tvRequest
	seasonCalls []seasonRequest
}

func (f *fakeMedia) MediaByTMDBID(ctx context.Context, id int, mediaType string) (*seerr.MediaMatch, error) {
	f.byIDCalls = append(f.byIDCalls, [2]any{id, mediaType})
	if f.byIDFn == nil {
		return nil, nil
	}
	return f.byIDFn(ctx, id, mediaType)
}

func (f *fakeMedia) SearchMedia(ctx context.Context, title, mediaType string, year *int) (*seerr.MediaMatch, error) {
	f.searchCalls = append(f.searchCalls, title)
	if f.searchFn == nil {
		return nil, nil
	}
	return f.searchFn(ctx, title, mediaType, year)
}

func (f *fakeMedia) MediaState(ctx context.Context, id int, mediaType string, is4K bool) (seerr.MediaState, error) {
	f.stateCalls = append(f.stateCalls, id)
	if f.stateFn == nil {
		return seerr.MediaState{NumberOfSeasons: 1}, nil
	}
	return f.stateFn(ctx, id, mediaType, is4K)
}

func (f *fakeMedia) RequestMovie(ctx context.Context, id int, userID string, is4K bool) (seerr.RequestResult, error) {
	f.movieCalls = append(f.movieCalls, userID)
	if f.movieFn == nil {
		return seerr.RequestResult{Status: seerr.StatusSuccess}, nil
	}
	return f.movieFn(ctx, id, userID, is4K)
}

func (f *fakeMedia) RequestTV(ctx context.Context, id, seasons int, userID string, is4K bool) (seerr.RequestResult, error) {
	f.tvCalls = append(f.tvCalls, tvRequest{ID: id, Seasons: seasons, UserID: userID, Is4K: is4K})
	if f.tvFn == nil {
		return seerr.RequestResult{Status: seerr.StatusSuccess}, nil
	}
	return f.tvFn(ctx, id, seasons, userID, is4K)
}

func (f *fakeMedia) RequestSeason(ctx context.Context, id, season int, userID string, is4K bool) (seerr.RequestResult, error) {
	f.seasonCalls = append(f.seasonCalls, seasonRequest{ID: id, Season: season, UserID: userID, Is4K: is4K})
	if f.seasonFn == nil {
		return seerr.RequestResult{Status: seerr.StatusSuccess}, nil
	}
	return f.seasonFn(ctx, id, season, userID, is4K)
}

type fakeMetadata struct {
	available bool
	resolveFn func(ctx context.Context, imdbID, mediaType string) (*tmdb.Found, error)
	searchFn  func(ctx context.Context, title string, year *int, mediaType string) (*tmdb.Found, error)

	resolveCalls int
	searchCalls  []string
}

func (f *fakeMetadata) Available() bool { return f.available }

func (f *fakeMetadata) ResolveIMDBID(ctx context.Context, imdbID, mediaType string) (*tmdb.Found, error) {
	f.resolveCalls++
	if f.resolveFn == nil {
		return nil, nil
	}
	return f.resolveFn(ctx, imdbID, mediaType)
}

func (f *fakeMetadata) SearchByTitle(ctx context.Context, title string, year *int, mediaType string) (*tmdb.Found, error) {
	f.searchCalls = append(f.searchCalls, title)
	if f.searchFn == nil {
		return nil, nil
	}
	return f.searchFn(ctx, title, year, mediaType)
}

type fakeStore struct {
	shouldSync bool
	shouldErr  error
	saveErr    error
	addErr     error
	saves      []store.SaveSyncResultParams
	adds       []store.AddSyncItemParams
	nextID     int64
}

func (f *fakeStore) ShouldSyncItem(ctx context.Context, overseerrID int64) (bool, error) {
	if f.shouldErr != nil {
		return false, f.shouldErr
	}
	return f.shouldSync, nil
}

func (f *fakeStore) SaveSyncResult(ctx context.Context, p store.SaveSyncResultParams) (int64, error) {
	if f.saveErr != nil {
		return 0, f.saveErr
	}
	f.saves = append(f.saves, p)
	if f.nextID == 0 {
		f.nextID = 100
	}
	f.nextID++
	return f.nextID, nil
}

func (f *fakeStore) AddSyncItem(ctx context.Context, p store.AddSyncItemParams) (int64, error) {
	if f.addErr != nil {
		return 0, f.addErr
	}
	f.adds = append(f.adds, p)
	return int64(len(f.adds)), nil
}

func newFakeStore() *fakeStore { return &fakeStore{shouldSync: true} }

func newProcessor(media MediaClient, meta MetadataClient, items ItemStore) *Processor {
	return NewProcessor(media, meta, items, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// --- helpers -------------------------------------------------------------

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

func match(id int, mediaType string) *seerr.MediaMatch {
	return &seerr.MediaMatch{TMDBID: id, MediaType: mediaType, Title: "Title"}
}

func movieItem(sources ...SourceList) Item {
	return Item{Title: "The Matrix", MediaType: "movie", Year: intPtr(1999), TMDBID: strPtr("10"), SourceLists: sources}
}

func source(listType, listID, userID string) SourceList {
	return SourceList{ListType: listType, ListID: listID, UserID: userID}
}

// --- tests ---------------------------------------------------------------

func TestDryRunMakesNoCallsAndWritesNothing(t *testing.T) {
	media := &fakeMedia{}
	meta := &fakeMetadata{available: true}
	items := newFakeStore()

	res, err := newProcessor(media, meta, items).ProcessItem(context.Background(),
		Item{Title: "  The Matrix ", MediaType: "movie", TMDBID: strPtr("603"), IMDBID: strPtr("tt0133093"),
			SourceLists: []SourceList{source("imdb", "ls1", "7")}},
		ProcessOptions{DryRun: true, SyncID: 9})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusWouldBeSynced {
		t.Fatalf("status = %q, want %q", res.Status, StatusWouldBeSynced)
	}
	if len(media.byIDCalls)+len(media.searchCalls)+len(media.stateCalls)+len(media.movieCalls) != 0 {
		t.Fatalf("dry run made Seerr calls: %+v", media)
	}
	if meta.resolveCalls != 0 || len(meta.searchCalls) != 0 {
		t.Fatalf("dry run made TMDB calls")
	}
	if len(items.saves) != 0 || len(items.adds) != 0 {
		t.Fatalf("dry run wrote rows: saves=%d adds=%d", len(items.saves), len(items.adds))
	}
}

func TestMatchMethod1DirectTMDBID(t *testing.T) {
	media := &fakeMedia{byIDFn: func(_ context.Context, id int, mt string) (*seerr.MediaMatch, error) {
		if id != 603 || mt != "movie" {
			t.Fatalf("MediaByTMDBID(%d, %q), want (603, movie)", id, mt)
		}
		return match(603, "movie"), nil
	}}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		Item{Title: "The Matrix", MediaType: "movie", TMDBID: strPtr("603"),
			SourceLists: []SourceList{source("imdb", "ls1", "7")}},
		ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested {
		t.Fatalf("status = %q, want requested", res.Status)
	}
	if len(media.movieCalls) != 1 || media.movieCalls[0] != "7" {
		t.Fatalf("movie calls = %v, want [7]", media.movieCalls)
	}
	if res.OverseerrID == nil || *res.OverseerrID != 603 {
		t.Fatalf("overseerr id = %v, want 603", res.OverseerrID)
	}
	if len(items.saves) != 1 || items.saves[0].Status != StatusRequested {
		t.Fatalf("saves = %+v", items.saves)
	}
	if items.saves[0].OverseerrID == nil || *items.saves[0].OverseerrID != 603 {
		t.Fatalf("saved overseerr id = %v", items.saves[0].OverseerrID)
	}
	if len(items.adds) != 1 || items.adds[0].Status == nil || *items.adds[0].Status != StatusRequested {
		t.Fatalf("adds = %+v", items.adds)
	}
}

func TestMatchMethod2IMDBToTMDB(t *testing.T) {
	media := &fakeMedia{byIDFn: func(_ context.Context, id int, mt string) (*seerr.MediaMatch, error) {
		if id == 999 {
			return nil, nil // M1 misses
		}
		if id != 4242 || mt != "tv" {
			t.Fatalf("resolved lookup = (%d, %q), want (4242, tv)", id, mt)
		}
		return match(4242, "tv"), nil
	}}
	meta := &fakeMetadata{available: true, resolveFn: func(_ context.Context, imdbID, mt string) (*tmdb.Found, error) {
		if imdbID != "tt1234567" {
			t.Fatalf("imdb id = %q", imdbID)
		}
		return &tmdb.Found{TMDBID: 4242, MediaType: "tv"}, nil
	}}
	res, err := newProcessor(media, meta, newFakeStore()).ProcessItem(context.Background(),
		Item{Title: "Show", MediaType: "movie", TMDBID: strPtr("999"), IMDBID: strPtr("tt1234567"),
			SourceLists: []SourceList{source("imdb", "ls1", "1")}},
		ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested {
		t.Fatalf("status = %q, want requested", res.Status)
	}
	if res.TMDBID == nil || *res.TMDBID != "4242" {
		t.Fatalf("adopted tmdb id = %v, want 4242", res.TMDBID)
	}
	if res.MediaType != "tv" {
		t.Fatalf("adopted media type = %q, want tv", res.MediaType)
	}
	if len(media.tvCalls) != 1 {
		t.Fatalf("tv calls = %v", media.tvCalls)
	}
}

func TestMatchMethod3TitleSearch(t *testing.T) {
	media := &fakeMedia{byIDFn: func(_ context.Context, id int, mt string) (*seerr.MediaMatch, error) {
		if id != 77 {
			t.Fatalf("id = %d, want 77", id)
		}
		return match(77, "movie"), nil
	}}
	meta := &fakeMetadata{available: true, searchFn: func(_ context.Context, title string, year *int, mt string) (*tmdb.Found, error) {
		if title != "Cinderella" {
			t.Fatalf("search title = %q, want Cinderella", title)
		}
		return &tmdb.Found{TMDBID: 77, MediaType: "movie"}, nil
	}}
	res, err := newProcessor(media, meta, newFakeStore()).ProcessItem(context.Background(),
		Item{Title: "Cinderella (2021)", MediaType: "movie",
			SourceLists: []SourceList{source("trakt", "l1", "1")}},
		ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested || res.TMDBID == nil || *res.TMDBID != "77" {
		t.Fatalf("res = %+v", res)
	}
}

func TestMatchMethod4SeerrSearchFallback(t *testing.T) {
	media := &fakeMedia{searchFn: func(_ context.Context, title, mt string, year *int) (*seerr.MediaMatch, error) {
		return match(88, "movie"), nil
	}}
	res, err := newProcessor(media, &fakeMetadata{available: false}, newFakeStore()).ProcessItem(context.Background(),
		Item{Title: "Obscure", MediaType: "movie",
			SourceLists: []SourceList{source("imdb", "l1", "1")}},
		ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested {
		t.Fatalf("status = %q", res.Status)
	}
	if len(media.searchCalls) != 1 {
		t.Fatalf("search calls = %v", media.searchCalls)
	}
}

func TestInvalidOverseerrIDBecomesError(t *testing.T) {
	media := &fakeMedia{searchFn: func(_ context.Context, _, _ string, _ *int) (*seerr.MediaMatch, error) {
		return match(-5, "movie"), nil
	}}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		Item{Title: "Bad", MediaType: "movie", SourceLists: []SourceList{source("imdb", "l1", "1")}},
		ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusError || !strings.Contains(res.ErrorMessage, "invalid Seerr ID") {
		t.Fatalf("res = %+v", res)
	}
	if res.OverseerrID != nil {
		t.Fatalf("overseerr id = %v, want nil", res.OverseerrID)
	}
	if len(items.saves) != 1 || items.saves[0].OverseerrID != nil || items.saves[0].Status != StatusError {
		t.Fatalf("saves = %+v", items.saves)
	}
	if len(items.adds) != 1 || items.adds[0].ErrorDetails == nil {
		t.Fatalf("adds = %+v", items.adds)
	}
}

func TestSkipPathWritesRows(t *testing.T) {
	media := &fakeMedia{byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
		return match(10, "movie"), nil
	}}
	items := newFakeStore()
	items.shouldSync = false
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		Item{Title: "Skipme", MediaType: "movie", TMDBID: strPtr("10"),
			SourceLists: []SourceList{source("imdb", "l1", "1")}},
		ProcessOptions{SyncID: 3})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusSkipped {
		t.Fatalf("status = %q, want skipped", res.Status)
	}
	if res.OverseerrID == nil || *res.OverseerrID != 10 {
		t.Fatalf("overseerr id = %v", res.OverseerrID)
	}
	if len(items.saves) != 1 || items.saves[0].Status != StatusSkipped {
		t.Fatalf("saves = %+v", items.saves)
	}
	if len(items.adds) != 1 || items.adds[0].Status == nil || *items.adds[0].Status != StatusSkipped {
		t.Fatalf("adds = %+v", items.adds)
	}
	if len(media.stateCalls) != 0 {
		t.Fatalf("skipped item still checked state")
	}
}

func TestAlreadyAvailable(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(10, "movie"), nil },
		stateFn: func(context.Context, int, string, bool) (seerr.MediaState, error) {
			return seerr.MediaState{Available: true, NumberOfSeasons: 1}, nil
		},
	}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		movieItem(source("imdb", "l1", "1")), ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusAlreadyAvailable {
		t.Fatalf("status = %q", res.Status)
	}
	if len(media.movieCalls) != 0 || len(items.saves) != 1 || items.saves[0].Status != StatusAlreadyAvailable {
		t.Fatalf("unexpected calls/saves: %v %+v", media.movieCalls, items.saves)
	}
}

func TestAlreadyRequestedByAllUsers(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(10, "movie"), nil },
		stateFn: func(context.Context, int, string, bool) (seerr.MediaState, error) {
			return seerr.MediaState{Requested: true, NumberOfSeasons: 1, RequestedByUserIDs: []string{"5", "6"}}, nil
		},
	}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		Item{Title: "X", MediaType: "movie", TMDBID: strPtr("10"), SourceLists: []SourceList{
			source("imdb", "l1", "5"), source("trakt", "l2", "6"),
		}}, ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusAlreadyRequested {
		t.Fatalf("status = %q", res.Status)
	}
	if len(media.movieCalls) != 0 {
		t.Fatalf("requests submitted: %v", media.movieCalls)
	}
}

func TestOneMissingUserRequests(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(10, "movie"), nil },
		stateFn: func(context.Context, int, string, bool) (seerr.MediaState, error) {
			return seerr.MediaState{NumberOfSeasons: 1, RequestedByUserIDs: []string{"5"}}, nil
		},
	}
	res, err := newProcessor(media, &fakeMetadata{}, newFakeStore()).ProcessItem(context.Background(),
		Item{Title: "X", MediaType: "movie", TMDBID: strPtr("10"), SourceLists: []SourceList{
			source("imdb", "l1", "5"), source("trakt", "l2", "6"),
		}}, ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested {
		t.Fatalf("status = %q", res.Status)
	}
	if len(media.movieCalls) != 1 || media.movieCalls[0] != "6" {
		t.Fatalf("movie calls = %v, want [6]", media.movieCalls)
	}
}

func TestMultipleMissingUsersRequestedInOrder(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(10, "movie"), nil },
		stateFn: func(context.Context, int, string, bool) (seerr.MediaState, error) {
			return seerr.MediaState{NumberOfSeasons: 1, RequestedByUserIDs: []string{"6"}}, nil
		},
	}
	res, err := newProcessor(media, &fakeMetadata{}, newFakeStore()).ProcessItem(context.Background(),
		Item{Title: "X", MediaType: "movie", TMDBID: strPtr("10"), SourceLists: []SourceList{
			source("imdb", "l1", "5"), source("trakt", "l2", "6"), source("letterboxd", "l3", "7"),
		}}, ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested {
		t.Fatalf("status = %q", res.Status)
	}
	want := []string{"5", "7"}
	if len(media.movieCalls) != len(want) {
		t.Fatalf("movie calls = %v, want %v", media.movieCalls, want)
	}
	for i := range want {
		if media.movieCalls[i] != want[i] {
			t.Fatalf("movie calls = %v, want %v", media.movieCalls, want)
		}
	}
}

func TestPartialSuccessCountsAsRequested(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(10, "movie"), nil },
		movieFn: func(_ context.Context, _ int, userID string, _ bool) (seerr.RequestResult, error) {
			if userID == "6" {
				return seerr.RequestResult{Status: seerr.StatusError, Message: "nope"}, nil
			}
			return seerr.RequestResult{Status: seerr.StatusSuccess}, nil
		},
	}
	res, err := newProcessor(media, &fakeMetadata{}, newFakeStore()).ProcessItem(context.Background(),
		Item{Title: "X", MediaType: "movie", TMDBID: strPtr("10"), SourceLists: []SourceList{
			source("imdb", "l1", "5"), source("trakt", "l2", "6"),
		}}, ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested {
		t.Fatalf("status = %q, want requested", res.Status)
	}
}

func TestAllRequestsFailIsRequestFailed(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(10, "movie"), nil },
		movieFn: func(context.Context, int, string, bool) (seerr.RequestResult, error) {
			return seerr.RequestResult{Status: seerr.StatusError}, nil
		},
	}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		movieItem(source("imdb", "l1", "5")), ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequestFailed {
		t.Fatalf("status = %q, want request_failed", res.Status)
	}
	if len(items.saves) != 1 || items.saves[0].Status != StatusRequestFailed {
		t.Fatalf("saves = %+v", items.saves)
	}
}

func TestTVSeriesRequestUsesNumberOfSeasons(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(20, "tv"), nil },
		stateFn: func(context.Context, int, string, bool) (seerr.MediaState, error) {
			return seerr.MediaState{NumberOfSeasons: 3}, nil
		},
	}
	res, err := newProcessor(media, &fakeMetadata{}, newFakeStore()).ProcessItem(context.Background(),
		Item{Title: "Show", MediaType: "tv", TMDBID: strPtr("20"), SourceLists: []SourceList{source("imdb", "l1", "5")}},
		ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested {
		t.Fatalf("status = %q", res.Status)
	}
	if len(media.tvCalls) != 1 || media.tvCalls[0].Seasons != 3 {
		t.Fatalf("tv calls = %+v, want one with 3 seasons", media.tvCalls)
	}
	if len(media.seasonCalls) != 0 {
		t.Fatalf("season calls = %+v", media.seasonCalls)
	}
}

func TestTVSeasonRequestUsesSpecificSeason(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(20, "tv"), nil },
	}
	item := Item{Title: "Show", MediaType: "tv", TMDBID: strPtr("20"), SeasonNumber: intPtr(2),
		SourceLists: []SourceList{source("imdb", "l1", "5")}}
	res, err := newProcessor(media, &fakeMetadata{}, newFakeStore()).ProcessItem(context.Background(),
		item, ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested {
		t.Fatalf("status = %q", res.Status)
	}
	if len(media.seasonCalls) != 1 || media.seasonCalls[0].Season != 2 {
		t.Fatalf("season calls = %+v", media.seasonCalls)
	}
	if len(media.tvCalls) != 0 {
		t.Fatalf("tv calls = %+v", media.tvCalls)
	}
}

func TestTVZeroSeasonsDefaultsToOne(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(20, "tv"), nil },
		stateFn: func(context.Context, int, string, bool) (seerr.MediaState, error) {
			return seerr.MediaState{NumberOfSeasons: 0}, nil
		},
	}
	if _, err := newProcessor(media, &fakeMetadata{}, newFakeStore()).ProcessItem(context.Background(),
		Item{Title: "Show", MediaType: "tv", TMDBID: strPtr("20"), SourceLists: []SourceList{source("imdb", "l1", "5")}},
		ProcessOptions{SyncID: 1}); err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if len(media.tvCalls) != 1 || media.tvCalls[0].Seasons != 1 {
		t.Fatalf("tv calls = %+v, want one with 1 season", media.tvCalls)
	}
}

func TestNotFoundPersistsPerSource(t *testing.T) {
	media := &fakeMedia{}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		Item{Title: "Missing", MediaType: "movie", SourceLists: []SourceList{
			source("imdb", "l1", "1"), source("trakt", "l2", "2"),
		}}, ProcessOptions{SyncID: 4})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusNotFound {
		t.Fatalf("status = %q, want not_found", res.Status)
	}
	if len(items.saves) != 2 {
		t.Fatalf("saves = %d, want 2", len(items.saves))
	}
	for _, save := range items.saves {
		if save.Status != StatusNotFound || save.OverseerrID != nil {
			t.Fatalf("save = %+v", save)
		}
	}
	if len(items.adds) != 2 {
		t.Fatalf("adds = %d, want 2", len(items.adds))
	}
}

func TestExceptionPathWritesErrorWithNilOverseerrID(t *testing.T) {
	media := &fakeMedia{
		byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) { return match(10, "movie"), nil },
		stateFn: func(context.Context, int, string, bool) (seerr.MediaState, error) {
			return seerr.MediaState{}, errors.New("seerr is down")
		},
	}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		movieItem(source("imdb", "l1", "1")), ProcessOptions{SyncID: 2})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusError || res.ErrorMessage != "seerr is down" {
		t.Fatalf("res = %+v", res)
	}
	if res.OverseerrID != nil {
		t.Fatalf("overseerr id = %v, want nil", res.OverseerrID)
	}
	if len(items.saves) != 1 || items.saves[0].Status != StatusError || items.saves[0].OverseerrID != nil {
		t.Fatalf("saves = %+v", items.saves)
	}
	if len(items.adds) != 1 || items.adds[0].ErrorDetails == nil || *items.adds[0].ErrorDetails != "seerr is down" {
		t.Fatalf("adds = %+v", items.adds)
	}
}

func TestSourceListsFanOut(t *testing.T) {
	media := &fakeMedia{byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
		return match(10, "movie"), nil
	}}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		Item{Title: "X", MediaType: "movie", SourceLists: []SourceList{
			source("imdb", "l1", "5"), source("trakt", "l2", "6"),
		}}, ProcessOptions{SyncID: 8})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if len(items.saves) != 2 || len(items.adds) != 2 {
		t.Fatalf("saves=%d adds=%d, want 2/2", len(items.saves), len(items.adds))
	}
	if items.saves[0].Sources[0].ListType != "imdb" || items.saves[1].Sources[0].ListType != "trakt" {
		t.Fatalf("saves = %+v", items.saves)
	}
	if items.adds[0].ListType == nil || *items.adds[0].ListType != "imdb" {
		t.Fatalf("adds = %+v", items.adds)
	}
	if items.adds[1].ListType == nil || *items.adds[1].ListType != "trakt" {
		t.Fatalf("adds = %+v", items.adds)
	}
	if res.ItemID == 0 {
		t.Fatalf("item id not set")
	}
}

func TestEmptySourcesFallBackToDefaultUser(t *testing.T) {
	media := &fakeMedia{byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
		return match(10, "movie"), nil
	}}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		Item{Title: "X", MediaType: "movie", TMDBID: strPtr("10")}, ProcessOptions{SyncID: 5, DefaultUserID: "9"})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusRequested {
		t.Fatalf("status = %q", res.Status)
	}
	if len(media.movieCalls) != 1 || media.movieCalls[0] != "9" {
		t.Fatalf("movie calls = %v, want [9]", media.movieCalls)
	}
	if len(items.saves) != 0 {
		t.Fatalf("saves = %+v, want none", items.saves)
	}
	if len(items.adds) != 1 || items.adds[0].ListType != nil || items.adds[0].ListID != nil {
		t.Fatalf("adds = %+v", items.adds)
	}
}

func TestEmptySourcesDefaultUserFallsBackToOne(t *testing.T) {
	media := &fakeMedia{byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
		return match(10, "movie"), nil
	}}
	_, err := newProcessor(media, &fakeMetadata{}, newFakeStore()).ProcessItem(context.Background(),
		Item{Title: "X", MediaType: "movie", TMDBID: strPtr("10")}, ProcessOptions{})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if len(media.movieCalls) != 1 || media.movieCalls[0] != "1" {
		t.Fatalf("movie calls = %v, want [1]", media.movieCalls)
	}
}

func TestFallbackSourceUsedWhenItemHasNone(t *testing.T) {
	media := &fakeMedia{byIDFn: func(context.Context, int, string) (*seerr.MediaMatch, error) {
		return match(10, "movie"), nil
	}}
	items := newFakeStore()
	fallback := source("imdb", "l9", "3")
	_, err := newProcessor(media, &fakeMetadata{}, items).ProcessItem(context.Background(),
		Item{Title: "X", MediaType: "movie", TMDBID: strPtr("10")}, ProcessOptions{SyncID: 1, Fallback: &fallback})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if len(items.saves) != 1 || items.saves[0].Sources[0].ListID != "l9" {
		t.Fatalf("saves = %+v", items.saves)
	}
	if len(media.movieCalls) != 1 || media.movieCalls[0] != "3" {
		t.Fatalf("movie calls = %v", media.movieCalls)
	}
}

func TestTitleNormalisation(t *testing.T) {
	cases := []struct {
		name       string
		title      string
		wantTitle  string
		wantSearch string
	}{
		{name: "whitespace and backslash", title: `  Foo\Bar  `, wantTitle: "FooBar", wantSearch: "FooBar"},
		{name: "year suffix", title: "Cinderella (2021)", wantTitle: "Cinderella (2021)", wantSearch: "Cinderella"},
		{name: "bare year suffix", title: "Blade Runner 2049", wantTitle: "Blade Runner 2049", wantSearch: "Blade Runner"},
		{name: "title is a year", title: "1917", wantTitle: "1917", wantSearch: "1917"},
		{name: "parenthesised year title", title: "(2021)", wantTitle: "(2021)", wantSearch: "(2021)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			media := &fakeMedia{}
			res, err := newProcessor(media, &fakeMetadata{}, newFakeStore()).ProcessItem(context.Background(),
				Item{Title: tc.title, MediaType: "movie",
					SourceLists: []SourceList{source("imdb", "l1", "1")}},
				ProcessOptions{})
			if err != nil {
				t.Fatalf("ProcessItem: %v", err)
			}
			if res.Title != tc.wantTitle {
				t.Fatalf("title = %q, want %q", res.Title, tc.wantTitle)
			}
			if len(media.searchCalls) != 1 || media.searchCalls[0] != tc.wantSearch {
				t.Fatalf("search title = %v, want %q", media.searchCalls, tc.wantSearch)
			}
		})
	}
}

func TestCancelledContextWritesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	media := &fakeMedia{}
	items := newFakeStore()
	res, err := newProcessor(media, &fakeMetadata{available: true}, items).ProcessItem(ctx,
		Item{Title: " X ", MediaType: "movie", TMDBID: strPtr("1"),
			SourceLists: []SourceList{source("imdb", "l1", "1")}},
		ProcessOptions{SyncID: 1})
	if err != nil {
		t.Fatalf("ProcessItem: %v", err)
	}
	if res.Status != StatusCancelled {
		t.Fatalf("status = %q, want cancelled", res.Status)
	}
	if len(items.saves) != 0 || len(items.adds) != 0 {
		t.Fatalf("cancelled item wrote rows")
	}
	if len(media.byIDCalls)+len(media.searchCalls)+len(media.stateCalls) != 0 {
		t.Fatalf("cancelled item made calls")
	}
}

func TestResultsRecordAndMapInitialisation(t *testing.T) {
	var results Results // zero value; maps must be created lazily

	results.Record(ItemResult{Title: "A", MediaType: "movie", Status: StatusRequested}, intPtr(1999))
	results.Record(ItemResult{Title: "B", MediaType: "tv", Status: StatusAlreadyRequested}, intPtr(2005))
	results.Record(ItemResult{Title: "C", MediaType: "movie", Status: StatusAlreadyAvailable}, nil)
	results.Record(ItemResult{Title: "D", MediaType: "movie", Status: StatusSkipped}, nil)
	results.Record(ItemResult{Title: "E", MediaType: "movie", Status: StatusNotFound}, intPtr(2021))
	results.Record(ItemResult{Title: "F", MediaType: "movie", Status: StatusError, ErrorMessage: "boom"}, nil)
	results.Record(ItemResult{Title: "G", MediaType: "tv", Status: StatusRequestFailed}, nil)
	results.Record(ItemResult{Title: "H", MediaType: "tv", Status: StatusWouldBeSynced}, nil)
	results.Record(ItemResult{Title: "I", MediaType: "tv", Status: "weird"}, nil)
	results.Record(ItemResult{Title: "J", MediaType: "tv", Status: StatusCancelled}, nil)

	if results.Requested != 1 || results.AlreadyRequested != 1 || results.AlreadyAvailable != 1 ||
		results.Skipped != 1 || results.NotFound != 1 || results.WouldBeSynced != 1 {
		t.Fatalf("counters = %+v", results)
	}
	if results.Errors != 3 { // error + request_failed + unknown
		t.Fatalf("errors = %d, want 3", results.Errors)
	}
	if !results.Cancelled {
		t.Fatalf("cancelled flag not set")
	}
	if len(results.NotFoundItems) != 1 || results.NotFoundItems[0] != "E (2021)" {
		t.Fatalf("not found items = %v", results.NotFoundItems)
	}
	if len(results.ErrorItems) != 3 {
		t.Fatalf("error items = %v", results.ErrorItems)
	}
	if results.MediaTypeCounts == nil || results.YearDistribution == nil {
		t.Fatalf("maps not initialised")
	}
	if results.MediaTypeCounts["movie"] != 5 || results.MediaTypeCounts["tv"] != 4 {
		t.Fatalf("media type counts = %v", results.MediaTypeCounts)
	}
	if results.YearDistribution[1999] != 1 || results.YearDistribution[2021] != 1 {
		t.Fatalf("year distribution = %v", results.YearDistribution)
	}
	// 1 requested + 1 already_requested + 1 already_available + 1 skipped +
	// 1 not_found + 3 errors + 1 would_be_synced; cancelled is not counted.
	if results.Total() != 9 {
		t.Fatalf("total = %d, want 9", results.Total())
	}
}

func TestNewResultsHasNonNilMaps(t *testing.T) {
	results := NewResults()
	if results.MediaTypeCounts == nil || results.YearDistribution == nil {
		t.Fatalf("maps = %v %v", results.MediaTypeCounts, results.YearDistribution)
	}
	if results.Total() != 0 {
		t.Fatalf("total = %d", results.Total())
	}
}
