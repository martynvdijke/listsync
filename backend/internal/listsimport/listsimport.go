// Package listsimport ports the list-configuration half of Python's
// config.load_env_lists (list_sync/config.py): the *_LISTS settings are turned
// into rows in the lists table.
//
// It is deliberately narrow so it can be tested without SQLite: Import takes a
// settings getter and a SaveList-shaped writer. The production writer is
// *store.Store, so normalisation and upsert behaviour stay in one place.
package listsimport

import (
	"context"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// Settings resolves a configuration value the same way the Python
// ConfigManager does (database, then environment, then default).
type Settings func(key, def string) string

// ListWriter is the one write Import needs. *store.Store satisfies it.
type ListWriter interface {
	SaveList(ctx context.Context, p store.SaveListParams) error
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

// specialTraktMedia are the second colon-part values that turn a trakt entry
// into a trakt_special one ("trending:movies", "popular:shows").
var specialTraktMedia = map[string]struct{}{
	"movies": {},
	"movie":  {},
	"shows":  {},
	"show":   {},
	"tv":     {},
}

// Import adds the lists configured in settings to target and returns how many
// rows were written. Callers use it only for an empty lists table, so it never
// resurrects a list the user deleted.
func Import(ctx context.Context, get Settings, target ListWriter) (int, error) {
	if get == nil || target == nil {
		return 0, nil
	}

	defaultUser := strings.TrimSpace(get("overseerr_user_id", ""))
	if defaultUser == "" {
		defaultUser = "1"
	}

	seen := make(map[string]struct{})
	added := 0

	write := func(listID, listType, userID string) error {
		requester := defaultUser
		if userID != "" {
			requester = userID
		}
		key := listType + "\x00" + store.NormalizeListID(listType, listID)
		if _, ok := seen[key]; ok {
			return nil
		}
		seen[key] = struct{}{}

		if err := target.SaveList(ctx, store.SaveListParams{
			ListType: listType,
			ListID:   listID,
			ListURL:  store.ConstructListURL(listType, listID),
			UserID:   requester,
		}); err != nil {
			return err
		}
		added++
		return nil
	}

	writeSetting := func(text, listType string) error {
		for _, rawEntry := range strings.Split(text, ",") {
			listID, userID := parseListEntry(rawEntry)
			if listID == "" {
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
			return added, err
		}
	}

	// Steven Lu is one fixed list; Python only honours the setting when the
	// text actually names stevenlu, and takes the requester from "::user".
	if text := get("stevenlu_lists", ""); strings.Contains(strings.ToLower(text), "stevenlu") {
		_, userID := parseListEntry(text)
		if err := write("stevenlu", "stevenlu", userID); err != nil {
			return added, err
		}
	}

	if text := get("tmdb_lists", ""); strings.TrimSpace(text) != "" {
		if err := writeSetting(text, "tmdb"); err != nil {
			return added, err
		}
	}

	// SIMKL is API-only: without both credentials no list is imported, and an
	// empty list selection means the authenticated user's watchlist.
	clientID := get("simkl_client_id", "")
	userToken := get("simkl_user_token", "")
	if clientID != "" && userToken != "" {
		if text := get("simkl_lists", ""); strings.TrimSpace(text) != "" {
			if err := writeSetting(text, "simkl"); err != nil {
				return added, err
			}
		} else if err := write("user_watchlist", "simkl", ""); err != nil {
			return added, err
		}
	}

	if text := get("tvdb_lists", ""); strings.TrimSpace(text) != "" {
		if err := writeSetting(text, "tvdb"); err != nil {
			return added, err
		}
	}

	return added, nil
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
