// Package listsimport ports the list-configuration half of Python's
// config.load_env_lists (list_sync/config.py): the *_LISTS settings are turned
// into rows in the lists table.
//
// It is deliberately narrow so it can be tested without SQLite: Import takes a
// settings getter and a store-shaped target. The production target is
// *store.Store, so normalisation and upsert behaviour stay in one place.
//
// Settings are the source of truth: Import runs on every start and after
// settings changes, additively. A configured entry missing from the database is
// inserted; an existing row is left untouched (list URL, item count, last sync
// and user) unless the settings entry carries an explicit ::<user> suffix that
// differs from the stored user. Deleting a list in the UI while it remains in a
// *_LISTS setting therefore re-adds it on the next start; that is intended.
package listsimport

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/settings"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

// Settings resolves a configuration value the same way the Python
// ConfigManager does (database, then environment, then default).
type Settings func(key, def string) string

// Target is the storage Import needs. *store.Store satisfies it.
type Target interface {
	Lists(ctx context.Context) ([]store.List, error)
	SaveList(ctx context.Context, p store.SaveListParams) error
	UpdateListUser(ctx context.Context, listType, listID, userID string) (bool, error)
}

// Result reports what one Import pass did.
type Result struct {
	Configured int
	Inserted   int
	Updated    int
	Unchanged  int
	Skipped    int
	Warnings   []string
}

// listSetting is one *_LISTS setting and the list type its entries become.
type listSetting struct {
	key      string
	listType string
}

// orderedListSettings follows the Python processing order up to mdblist;
// stevenlu, tmdb, simkl and tvdb are handled in their Python positions below.
var orderedListSettings = []listSetting{
	{"imdb_lists", "imdb"},
	{"trakt_lists", "trakt"},
	{"trakt_special_lists", "trakt_special"},
	{"letterboxd_lists", "letterboxd"},
	{"anilist_lists", "anilist"},
	{"mdblist_lists", "mdblist"},
}

// supportedListTypes are the list types Import knows how to store. A type
// outside this set is skipped with a warning rather than written.
var supportedListTypes = map[string]struct{}{
	"imdb":          {},
	"trakt":         {},
	"trakt_special": {},
	"letterboxd":    {},
	"anilist":       {},
	"mdblist":       {},
	"stevenlu":      {},
	"tmdb":          {},
	"simkl":         {},
	"tvdb":          {},
}

// specialTraktMedia are the second colon-part values that turn a trakt entry
// into a trakt_special one ("trending:movies", "popular:shows").
var specialTraktMedia = map[string]struct{}{
	"movies": {},
	"movie":  {},
	"shows":  {},
	"show":   {},
	"tv":     {},
}

// SettingsFromValues adapts a resolved settings snapshot to the getter Import
// expects. SIMKL credentials are environment-only in the Go port, matching
// internal/provider's engine wiring.
func SettingsFromValues(values settings.Values, getenv func(string) string) Settings {
	if getenv == nil {
		getenv = os.Getenv
	}
	return func(key, def string) string {
		var value string
		switch key {
		case "overseerr_user_id":
			value = values.OverseerrUserID
		case "imdb_lists":
			value = values.ImdbLists
		case "trakt_lists":
			value = values.TraktLists
		case "trakt_special_lists":
			value = values.TraktSpecialLists
		case "letterboxd_lists":
			value = values.LetterboxdLists
		case "anilist_lists":
			value = values.AnilistLists
		case "mdblist_lists":
			value = values.MdblistLists
		case "stevenlu_lists":
			value = values.StevenluLists
		case "tmdb_lists":
			value = values.TmdbLists
		case "tvdb_lists":
			value = values.TvdbLists
		case "simkl_lists":
			value = values.SimklLists
		case "simkl_client_id":
			value = getenv("SIMKL_CLIENT_ID")
		case "simkl_user_token":
			value = getenv("SIMKL_USER_TOKEN")
		}
		if value == "" {
			return def
		}
		return value
	}
}

// Import additively reconciles the lists configured in settings with target and
// reports per-category counts. Existing rows keep their stored list ID form,
// URL, item count and last sync; only an explicit ::<user> suffix that differs
// from the stored user updates user_id. Invalid entries are skipped with a
// warning. Settings remain the source of truth, so a list deleted in the UI
// while still configured is re-inserted here on the next start.
func Import(ctx context.Context, get Settings, target Target) (Result, error) {
	var result Result
	if get == nil || target == nil {
		return result, nil
	}

	existing, err := target.Lists(ctx)
	if err != nil {
		return result, err
	}
	byKey := make(map[string]store.List, len(existing))
	for _, row := range existing {
		key := listKey(row.ListType, row.ListID)
		if _, ok := byKey[key]; !ok {
			byKey[key] = row
		}
	}

	defaultUser := strings.TrimSpace(get("overseerr_user_id", ""))
	if defaultUser == "" {
		defaultUser = "1"
	}

	seen := make(map[string]struct{})
	skip := func(reason string) {
		result.Skipped++
		result.Warnings = append(result.Warnings, reason)
	}

	write := func(listID, listType, userID string) error {
		if _, ok := supportedListTypes[listType]; !ok {
			skip(fmt.Sprintf("unsupported list type %q for %q", listType, listID))
			return nil
		}
		key := listKey(listType, listID)
		if _, ok := seen[key]; ok {
			return nil
		}
		seen[key] = struct{}{}
		result.Configured++

		if row, ok := byKey[key]; ok {
			if userID != "" && row.UserID != userID {
				if _, err := target.UpdateListUser(ctx, listType, listID, userID); err != nil {
					return err
				}
				result.Updated++
			} else {
				result.Unchanged++
			}
			return nil
		}

		requester := defaultUser
		if userID != "" {
			requester = userID
		}
		if err := target.SaveList(ctx, store.SaveListParams{
			ListType: listType,
			ListID:   listID,
			ListURL:  store.ConstructListURL(listType, listID),
			UserID:   requester,
		}); err != nil {
			return err
		}
		result.Inserted++
		return nil
	}

	writeSetting := func(text, listType string) error {
		for _, rawEntry := range strings.Split(text, ",") {
			listID, userID, warning := parseEntry(rawEntry)
			if warning != "" {
				skip(warning)
				continue
			}
			entryType := listType
			if listType == "trakt" && isSpecialTrakt(listID) {
				entryType = "trakt_special"
			}
			if err := write(listID, entryType, userID); err != nil {
				return err
			}
		}
		return nil
	}

	for _, setting := range orderedListSettings {
		text := get(setting.key, "")
		if strings.TrimSpace(text) == "" {
			continue
		}
		if err := writeSetting(text, setting.listType); err != nil {
			return result, err
		}
	}

	// Steven Lu is one fixed list; Python only honours the setting when the
	// text actually names stevenlu, and takes the requester from "::user".
	if text := get("stevenlu_lists", ""); strings.Contains(strings.ToLower(text), "stevenlu") {
		_, userID := parseListEntry(text)
		if err := write("stevenlu", "stevenlu", userID); err != nil {
			return result, err
		}
	}

	if text := get("tmdb_lists", ""); strings.TrimSpace(text) != "" {
		if err := writeSetting(text, "tmdb"); err != nil {
			return result, err
		}
	}

	// SIMKL is API-only: without both credentials no list is imported, and an
	// empty list selection means the authenticated user's watchlist.
	clientID := get("simkl_client_id", "")
	userToken := get("simkl_user_token", "")
	if clientID != "" && userToken != "" {
		if text := get("simkl_lists", ""); strings.TrimSpace(text) != "" {
			if err := writeSetting(text, "simkl"); err != nil {
				return result, err
			}
		} else if err := write("user_watchlist", "simkl", ""); err != nil {
			return result, err
		}
	}

	if text := get("tvdb_lists", ""); strings.TrimSpace(text) != "" {
		if err := writeSetting(text, "tvdb"); err != nil {
			return result, err
		}
	}

	return result, nil
}

// listKey is the normalised identity used to match a configured entry against
// an existing row, tolerating bare-ID and full-URL forms.
func listKey(listType, listID string) string {
	return listType + "\x00" + store.NormalizeListID(listType, listID)
}

// parseEntry validates one comma-separated entry. A blank entry or a "::"
// separator with no numeric user tail is skipped with a warning instead of
// being stored as a bogus list ID.
func parseEntry(rawEntry string) (string, string, string) {
	entry := strings.TrimSpace(rawEntry)
	if entry == "" {
		return "", "", "empty list entry skipped"
	}
	listID, userID := parseListEntry(entry)
	if strings.Contains(entry, "::") && userID == "" {
		return "", "", fmt.Sprintf("invalid list entry %q: expected ::<numeric user id> suffix", entry)
	}
	if listID == "" {
		return "", "", fmt.Sprintf("invalid list entry %q", entry)
	}
	return listID, userID, ""
}

// parseListEntry splits one comma-separated entry into list ID and optional
// Seerr user. The separator is "::" and the user tail must be digits only, so a
// stray separator inside a URL leaves the whole entry as the list ID.
func parseListEntry(rawEntry string) (string, string) {
	entry := strings.TrimSpace(rawEntry)
	if entry == "" {
		return "", ""
	}
	index := strings.LastIndex(entry, "::")
	if index < 0 {
		return entry, ""
	}
	listPart := strings.TrimSpace(entry[:index])
	userPart := strings.TrimSpace(entry[index+2:])
	if listPart != "" && isDigits(userPart) {
		return listPart, userPart
	}
	return entry, ""
}

// isSpecialTrakt reports whether a trakt list ID is the shorthand form
// "trending:movies" that the trakt_special provider handles.
func isSpecialTrakt(listID string) bool {
	parts := strings.Split(listID, ":")
	if len(parts) != 2 {
		return false
	}
	_, ok := specialTraktMedia[strings.ToLower(parts[1])]
	return ok
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}
