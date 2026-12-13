package listsimport

import (
	"context"
	"errors"
	"path/filepath"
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

type fakeWriter struct {
	saved []store.SaveListParams
	err   error
}

func (f *fakeWriter) SaveList(_ context.Context, p store.SaveListParams) error {
	if f.err != nil {
		return f.err
	}
	f.saved = append(f.saved, p)
	return nil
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
	writer := &fakeWriter{}
	added, err := Import(context.Background(), settingsFrom(nil), writer)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if added != 0 || len(writer.saved) != 0 {
		t.Fatalf("added = %d, saved = %#v", added, writer.saved)
	}
}

func TestImportImdbListsAndDefaultRequester(t *testing.T) {
	writer := &fakeWriter{}
	added, err := Import(context.Background(), settingsFrom(map[string]string{
		"overseerr_user_id": "7",
		"imdb_lists":        "ls001, https://www.imdb.com/list/ls002/::3",
	}), writer)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if added != 2 || len(writer.saved) != 2 {
		t.Fatalf("added = %d, saved = %#v", added, writer.saved)
	}
	first := writer.saved[0]
	if first.ListType != "imdb" || first.ListID != "ls001" || first.UserID != "7" {
		t.Fatalf("first = %#v", first)
	}
	if first.ListURL != "https://www.imdb.com/list/ls001" {
		t.Fatalf("first URL = %q", first.ListURL)
	}
	second := writer.saved[1]
	if second.UserID != "3" || second.ListID != "https://www.imdb.com/list/ls002/" ||
		second.ListURL != "https://www.imdb.com/list/ls002/" {
		t.Fatalf("second = %#v", second)
	}
}

func TestImportDefaultsRequesterToOne(t *testing.T) {
	writer := &fakeWriter{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls001",
	}), writer); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(writer.saved) != 1 || writer.saved[0].UserID != "1" {
		t.Fatalf("saved = %#v", writer.saved)
	}
}

func TestImportTraktSpecialDetection(t *testing.T) {
	writer := &fakeWriter{}
	added, err := Import(context.Background(), settingsFrom(map[string]string{
		"trakt_lists": "trending:movies,popular:shows,123:abc,456",
	}), writer)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if added != 4 || len(writer.saved) != 4 {
		t.Fatalf("added = %d, saved = %#v", added, writer.saved)
	}
	got := make(map[string]string, len(writer.saved))
	for _, row := range writer.saved {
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
	writer := &fakeWriter{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"trakt_special_lists": "trending:movies::9",
	}), writer); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(writer.saved) != 1 {
		t.Fatalf("saved = %#v", writer.saved)
	}
	row := writer.saved[0]
	if row.ListType != "trakt_special" || row.ListID != "trending:movies" || row.UserID != "9" {
		t.Fatalf("row = %#v", row)
	}
	if row.ListURL != "https://trakt.tv/movies/trending" {
		t.Fatalf("URL = %q", row.ListURL)
	}
}

func TestImportStevenluIsGated(t *testing.T) {
	writer := &fakeWriter{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"stevenlu_lists": "popular",
	}), writer); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(writer.saved) != 0 {
		t.Fatalf("ungated stevenlu imported: %#v", writer.saved)
	}

	writer = &fakeWriter{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"stevenlu_lists": "StevenLu::4",
	}), writer); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(writer.saved) != 1 {
		t.Fatalf("saved = %#v", writer.saved)
	}
	row := writer.saved[0]
	if row.ListType != "stevenlu" || row.ListID != "stevenlu" || row.UserID != "4" {
		t.Fatalf("row = %#v", row)
	}
}

func TestImportSimklRequiresCredentials(t *testing.T) {
	writer := &fakeWriter{}
	if _, err := Import(context.Background(), settingsFrom(map[string]string{
		"simkl_lists": "watchlist",
	}), writer); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(writer.saved) != 0 {
		t.Fatalf("simkl imported without credentials: %#v", writer.saved)
	}

	withCreds := map[string]string{
		"simkl_client_id":  "client",
		"simkl_user_token": "token",
	}
	writer = &fakeWriter{}
	if _, err := Import(context.Background(), settingsFrom(withCreds), writer); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(writer.saved) != 1 {
		t.Fatalf("default watchlist = %#v", writer.saved)
	}
	if row := writer.saved[0]; row.ListType != "simkl" || row.ListID != "user_watchlist" || row.UserID != "1" {
		t.Fatalf("row = %#v", row)
	}

	withCreds["simkl_lists"] = "watchlist,plan::5"
	writer = &fakeWriter{}
	if _, err := Import(context.Background(), settingsFrom(withCreds), writer); err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if len(writer.saved) != 2 {
		t.Fatalf("simkl lists = %#v", writer.saved)
	}
	if writer.saved[1].UserID != "5" {
		t.Fatalf("simkl user = %#v", writer.saved[1])
	}
}

func TestImportDeduplicatesNormalizedIDs(t *testing.T) {
	writer := &fakeWriter{}
	added, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls123, https://www.imdb.com/list/ls123/::2",
	}), writer)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if added != 1 || len(writer.saved) != 1 {
		t.Fatalf("added = %d, saved = %#v", added, writer.saved)
	}
	if writer.saved[0].ListID != "ls123" || writer.saved[0].UserID != "1" {
		t.Fatalf("row = %#v", writer.saved[0])
	}
}

func TestImportPropagatesWriteError(t *testing.T) {
	writer := &fakeWriter{err: errors.New("disk full")}
	_, err := Import(context.Background(), settingsFrom(map[string]string{
		"imdb_lists": "ls123",
	}), writer)
	if err == nil {
		t.Fatal("Import() expected the writer error")
	}
}

func TestImportSQLiteRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lists.db")
	st, err := store.Open(path, "")
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer st.Close()

	added, err := Import(context.Background(), settingsFrom(map[string]string{
		"overseerr_user_id": "2",
		"imdb_lists":        "ls123::4",
		"trakt_lists":       "trending:movies",
	}), st)
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	if added != 2 {
		t.Fatalf("added = %d", added)
	}

	lists, err := st.Lists(context.Background())
	if err != nil {
		t.Fatalf("Lists() error = %v", err)
	}
	if len(lists) != 2 {
		t.Fatalf("lists = %#v", lists)
	}
	type row struct{ listType, listID, userID, listURL string }
	rows := map[string]row{}
	for _, list := range lists {
		rows[list.ListType] = row{list.ListType, list.ListID, list.UserID, list.ListURL}
	}
	if got := rows["imdb"]; got.listID != "ls123" || got.userID != "4" || got.listURL != "https://www.imdb.com/list/ls123" {
		t.Fatalf("imdb row = %#v", got)
	}
	if got := rows["trakt_special"]; got.listID != "trending:movies" || got.userID != "2" || got.listURL != "https://trakt.tv/movies/trending" {
		t.Fatalf("trakt_special row = %#v", got)
	}
}
