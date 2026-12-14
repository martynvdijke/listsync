package listsimport

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

func settingsFrom(values map[string]string) Settings {
	return func(key, def string) string {
		if value, ok := values[key]; ok {
			return value
		}
		return def
	}
}

type fakeTarget struct {
	rows    []store.List
	saved   []store.SaveListParams
	updates [][3]string
	err     error
	listErr error
}

func (f *fakeTarget) Lists(context.Context) ([]store.List, error) {
	return f.rows, f.listErr
}

func (f *fakeTarget) SaveList(_ context.Context, p store.SaveListParams) error {
	if f.err != nil {
		return f.err
	}
	f.saved = append(f.saved, p)
	return nil
}

func (f *fakeTarget) UpdateListUser(_ context.Context, listType, listID, userID string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	f.updates = append(f.updates, [3]string{listType, listID, userID})
	return true, nil
}

func TestParseListEntry(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantID   string
		wantUser string
	}{
		{"bare id", "ls123", "ls123", ""},
		{"user suffix", "ls123::7", "ls123", "7"},
		{"whitespace", "  ls123 :: 7 ", "ls123", "7"},
		{"empty tail", "ls123::", "ls123::", ""},
		{"non-numeric tail stays in id", "https://example.test/a::b", "https://example.test/a::b", ""},
		{"splits on the last separator", "ls::123::7", "ls::123", "7"},
		{"empty entry", "   ", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, user := parseListEntry(tc.input)
			if id != tc.wantID || user != tc.wantUser {
				t.Fatalf("parseListEntry(%q) = %q/%q, want %q/%q", tc.input, id, user, tc.wantID, tc.wantUser)
			}
		})
	}
}

func TestImportEmptySettings(t *testing.T) {
	target := &fakeTarget{}
	result, err := Import(context.Background(), settingsFrom(nil), target)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Configured != 0 || result.Inserted != 0 || len(target.saved) != 0 {
		t.Fatalf("result = %#v, saved = %#v", result, target.saved)
	}
}

func TestImportImdbListsAndDefaultRequester(t *testing.T) {
	target := &fakeTarget{}
	result, err := Import(context.Background(), settingsFrom(map[string]string{
		"overseerr_user_id": "7",
		"imdb_lists":        "ls001, https://www.imdb.com/list/ls002/::3",
	}), target)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Inserted != 2 || len(target.saved) != 2 {
		t.Fatalf("result = %#v, saved = %#v", result, target.saved)
	}
	first := target.saved[0]
	if first.ListType != "imdb" || first.ListID != "ls001" || first.UserID != "7" {
		t.Fatalf("first = %#v", first)
	}
	if first.ListURL != "https://www.imdb.com/list/ls001" {
		t.Fatalf("first URL = %q", first.ListURL)
	}
	second := target.saved[1]
	if second.UserID != "3" || second.ListID != "https://www.imdb.com/list/ls002/" ||
		second.ListURL != "https://www.imdb.com/list/ls002/" {
		t.Fatalf("second = %#v", second)
	}
}

func TestImportDefaultsRequesterToOne(t *testing.T) {
	target := &fakeTarget{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls001",
	}), target); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(target.saved) != 1 || target.saved[0].UserID != "1" {
		t.Fatalf("saved = %#v", target.saved)
	}
}

func TestImportTraktSpecialDetection(t *testing.T) {
	target := &fakeTarget{}
	result, err := Import(context.Background(), settingsFrom(map[string]string{
		"trakt_lists": "trending:movies,popular:shows,123:abc,456",
	}), target)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Inserted != 4 || len(target.saved) != 4 {
		t.Fatalf("result = %#v, saved = %#v", result, target.saved)
	}
	got := make(map[string]string, len(target.saved))
	for _, row := range target.saved {
		got[row.ListID] = row.ListType
	}
	if got["trending:movies"] != "trakt_special" || got["popular:shows"] != "trakt_special" {
		t.Fatalf("special detection = %#v", got)
	}
	if got["123:abc"] != "trakt" || got["456"] != "trakt" {
		t.Fatalf("plain trakt detection = %#v", got)
	}
}

func TestImportTraktSpecialSetting(t *testing.T) {
	target := &fakeTarget{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"trakt_special_lists": "trending:movies::9",
	}), target); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(target.saved) != 1 {
		t.Fatalf("saved = %#v", target.saved)
	}
	row := target.saved[0]
	if row.ListType != "trakt_special" || row.ListID != "trending:movies" || row.UserID != "9" {
		t.Fatalf("row = %#v", row)
	}
	if row.ListURL != "https://trakt.tv/movies/trending" {
		t.Fatalf("URL = %q", row.ListURL)
	}
}

func TestImportStevenluIsGated(t *testing.T) {
	target := &fakeTarget{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"stevenlu_lists": "popular",
	}), target); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(target.saved) != 0 {
		t.Fatalf("ungated stevenlu imported: %#v", target.saved)
	}

	target = &fakeTarget{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"stevenlu_lists": "StevenLu::4",
	}), target); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(target.saved) != 1 {
		t.Fatalf("saved = %#v", target.saved)
	}
	row := target.saved[0]
	if row.ListType != "stevenlu" || row.ListID != "stevenlu" || row.UserID != "4" {
		t.Fatalf("row = %#v", row)
	}
}

func TestImportSimklRequiresCredentials(t *testing.T) {
	target := &fakeTarget{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"simkl_lists": "watchlist",
	}), target); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(target.saved) != 0 {
		t.Fatalf("simkl imported without credentials: %#v", target.saved)
	}

	withCreds := map[string]string{
		"simkl_client_id":  "client",
		"simkl_user_token": "token",
	}
	target = &fakeTarget{}
	if _, err := Import(context.Background(), settingsFrom(withCreds), target); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(target.saved) != 1 {
		t.Fatalf("default watchlist = %#v", target.saved)
	}
	if row := target.saved[0]; row.ListType != "simkl" || row.ListID != "user_watchlist" || row.UserID != "1" {
		t.Fatalf("row = %#v", row)
	}

	withCreds["simkl_lists"] = "watchlist,plan::5"
	target = &fakeTarget{}
	if _, err := Import(context.Background(), settingsFrom(withCreds), target); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(target.saved) != 2 {
		t.Fatalf("simkl lists = %#v", target.saved)
	}
	if target.saved[1].UserID != "5" {
		t.Fatalf("simkl user = %#v", target.saved[1])
	}
}

func TestImportDeduplicatesNormalizedIDs(t *testing.T) {
	target := &fakeTarget{}
	result, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls123, https://www.imdb.com/list/ls123/::2",
	}), target)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Inserted != 1 || len(target.saved) != 1 {
		t.Fatalf("result = %#v, saved = %#v", result, target.saved)
	}
	if target.saved[0].ListID != "ls123" || target.saved[0].UserID != "1" {
		t.Fatalf("row = %#v", target.saved[0])
	}
}

func TestImportSkipsInvalidEntriesWithWarnings(t *testing.T) {
	target := &fakeTarget{}
	result, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls001, , ls002::notanumber, ls003::",
	}), target)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Inserted != 1 || len(target.saved) != 1 {
		t.Fatalf("result = %#v, saved = %#v", result, target.saved)
	}
	if result.Skipped != 3 || len(result.Warnings) != 3 {
		t.Fatalf("skipped = %d, warnings = %#v", result.Skipped, result.Warnings)
	}
	for _, warning := range result.Warnings {
		if strings.TrimSpace(warning) == "" {
			t.Fatalf("empty warning in %#v", result.Warnings)
		}
	}
}

func TestImportUnsupportedTypeIsSkipped(t *testing.T) {
	original := orderedListSettings
	orderedListSettings = append(append([]listSetting{}, original...),
		listSetting{"unsupported_lists", "unsupported"})
	t.Cleanup(func() { orderedListSettings = original })

	target := &fakeTarget{}
	result, err := Import(context.Background(), settingsFrom(map[string]string{
		"unsupported_lists": "ls123",
	}), target)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Inserted != 0 || len(target.saved) != 0 {
		t.Fatalf("unsupported type was written: result=%#v saved=%#v", result, target.saved)
	}
	if result.Skipped != 1 || len(result.Warnings) != 1 ||
		!strings.Contains(result.Warnings[0], "unsupported list type") {
		t.Fatalf("result = %#v", result)
	}
}

func TestImportLeavesExistingRowsUntouched(t *testing.T) {
	lastSynced := "2026-01-02 03:04:05"
	target := &fakeTarget{rows: []store.List{{
		ID:         1,
		ListType:   "imdb",
		ListID:     "https://www.imdb.com/list/ls123/",
		ListURL:    "https://www.imdb.com/list/ls123/",
		ItemCount:  42,
		LastSynced: &lastSynced,
		UserID:     "1",
	}}}
	result, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls123",
	}), target)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Configured != 1 || result.Unchanged != 1 || result.Inserted != 0 || result.Updated != 0 {
		t.Fatalf("result = %#v", result)
	}
	if len(target.saved) != 0 || len(target.updates) != 0 {
		t.Fatalf("existing row was written: saved=%#v updates=%#v", target.saved, target.updates)
	}
}

func TestImportUpdatesOnlyExplicitUserSuffix(t *testing.T) {
	target := &fakeTarget{rows: []store.List{{
		ID:       1,
		ListType: "imdb",
		ListID:   "ls123",
		ListURL:  "https://www.imdb.com/list/ls123",
		UserID:   "1",
	}}}
	result, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls123::7",
	}), target)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Updated != 1 || result.Unchanged != 0 || result.Inserted != 0 {
		t.Fatalf("result = %#v", result)
	}
	if len(target.saved) != 0 {
		t.Fatalf("SaveList called for existing row: %#v", target.saved)
	}
	if len(target.updates) != 1 || target.updates[0] != [3]string{"imdb", "ls123", "7"} {
		t.Fatalf("updates = %#v", target.updates)
	}

	// Same explicit suffix already stored: nothing to update.
	target = &fakeTarget{rows: []store.List{{
		ID:       1,
		ListType: "imdb",
		ListID:   "ls123",
		UserID:   "7",
	}}}
	result, err = Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls123::7",
	}), target)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Updated != 0 || result.Unchanged != 1 || len(target.updates) != 0 {
		t.Fatalf("result = %#v updates = %#v", result, target.updates)
	}
}

func TestImportPropagatesWriteError(t *testing.T) {
	target := &fakeTarget{err: errors.New("disk full")}
	_, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls123",
	}), target)
	if err == nil {
		t.Fatal("Import() expected the writer error")
	}
}

func TestImportPropagatesListReadError(t *testing.T) {
	target := &fakeTarget{listErr: errors.New("db down")}
	_, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls123",
	}), target)
	if err == nil {
		t.Fatal("Import() expected the read error")
	}
}

func TestImportSQLiteRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lists.db")
	st, err := store.Open(path, "")
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	settings3 := settingsFrom(map[string]string{
		"overseerr_user_id": "2",
		"imdb_lists":        "ls123::4, top, moviemeter",
		"trakt_lists":       "trending:movies",
	})
	result, err := Import(ctx, settings3, st)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if result.Inserted != 4 || result.Configured != 4 {
		t.Fatalf("result = %#v", result)
	}

	lists, err := st.Lists(ctx)
	if err != nil {
		t.Fatalf("Lists() error = %v", err)
	}
	if len(lists) != 4 {
		t.Fatalf("lists = %#v", lists)
	}
	type row struct{ listType, listID, userID, listURL string }
	rows := map[string]row{}
	for _, list := range lists {
		rows[list.ListType+":"+list.ListID] = row{list.ListType, list.ListID, list.UserID, list.ListURL}
	}
	if got := rows["imdb:ls123"]; got.listID != "ls123" || got.userID != "4" || got.listURL != "https://www.imdb.com/list/ls123" {
		t.Fatalf("imdb row = %#v", got)
	}
	if got := rows["trakt_special:trending:movies"]; got.listID != "trending:movies" || got.userID != "2" || got.listURL != "https://trakt.tv/movies/trending" {
		t.Fatalf("trakt_special row = %#v", got)
	}

	// Touch sync state so we can prove a second run leaves it alone.
	if err := st.UpdateListSyncInfo(ctx, "imdb", "ls123", 17); err != nil {
		t.Fatalf("UpdateListSyncInfo() error = %v", err)
	}

	// Second run: everything unchanged, nothing written.
	result, err = Import(ctx, settings3, st)
	if err != nil {
		t.Fatalf("second Import() error = %v", err)
	}
	if result.Inserted != 0 || result.Updated != 0 || result.Unchanged != 4 {
		t.Fatalf("second result = %#v", result)
	}
	lists, _ = st.Lists(ctx)
	for _, list := range lists {
		if list.ListType == "imdb" && list.ListID == "ls123" {
			if list.ItemCount != 17 || list.LastSynced == nil {
				t.Fatalf("sync state changed: %#v", list)
			}
		}
	}

	// Add a fourth/fifth entry: only the missing one is inserted.
	settings4 := settingsFrom(map[string]string{
		"overseerr_user_id": "2",
		"imdb_lists":        "ls123::4, top, moviemeter, ls999",
		"trakt_lists":       "trending:movies",
	})
	result, err = Import(ctx, settings4, st)
	if err != nil {
		t.Fatalf("fourth-entry Import() error = %v", err)
	}
	if result.Inserted != 1 || result.Unchanged != 4 {
		t.Fatalf("fourth-entry result = %#v", result)
	}

	// ::7 on an existing entry updates only the user.
	settingsUser := settingsFrom(map[string]string{
		"overseerr_user_id": "2",
		"imdb_lists":        "ls123::7, top, moviemeter, ls999",
		"trakt_lists":       "trending:movies",
	})
	result, err = Import(ctx, settingsUser, st)
	if err != nil {
		t.Fatalf("user-update Import() error = %v", err)
	}
	if result.Updated != 1 || result.Unchanged != 4 {
		t.Fatalf("user-update result = %#v", result)
	}
	lists, _ = st.Lists(ctx)
	for _, list := range lists {
		if list.ListType == "imdb" && list.ListID == "ls123" {
			if list.UserID != "7" || list.ItemCount != 17 || list.LastSynced == nil ||
				list.ListURL != "https://www.imdb.com/list/ls123" {
				t.Fatalf("user update touched other fields: %#v", list)
			}
		}
	}

	// Deleting a row while still configured re-adds it on the next import.
	if _, err := st.DeleteList(ctx, "imdb", "ls999"); err != nil {
		t.Fatalf("DeleteList() error = %v", err)
	}
	result, err = Import(ctx, settingsUser, st)
	if err != nil {
		t.Fatalf("re-add Import() error = %v", err)
	}
	if result.Inserted != 1 || result.Unchanged != 4 {
		t.Fatalf("re-add result = %#v", result)
	}
}
