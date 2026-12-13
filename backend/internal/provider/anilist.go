package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"

	"github.com/martynvdijke/listsync/backend/internal/sync"
)

// AniListGraphQLURL is AniList's single GraphQL endpoint.
const AniListGraphQLURL = "https://graphql.anilist.co"

var (
	aniListURLPattern      = regexp.MustCompile(`^https?://(?:www\.)?anilist\.co/user/([^/]+)/animelist/?([^/]*)`)
	aniListUsernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

// aniListStatuses are the statuses Python normalises to upper case.
var aniListStatuses = map[string]struct{}{
	"PLANNING":  {},
	"WATCHING":  {},
	"COMPLETED": {},
	"PAUSED":    {},
	"DROPPED":   {},
}

// AniList serves a user's anime list via GraphQL.
//
// Deliberate divergences from list_sync/providers/anilist.py:
//   - anilist_id and mal_id have no field on sync.Item and are dropped; the
//     TMDB resolution Python performs with the titles is preserved.
//   - GraphQL errors wrap ErrGraphQL and a 404 wraps ErrNotFound instead of
//     raising ValueError.
//   - TMDB search failures are logged and treated as "no result", matching the
//     Python helper, which never raises.
//   - The resolved TMDB id becomes *string on sync.Item.
type AniList struct {
	http    *http.Client
	baseURL string
	tmdb    Metadata
}

// NewAniList builds the anilist provider.
func NewAniList(opts Options) *AniList {
	return &AniList{
		http:    opts.client(aniListTimeout),
		baseURL: AniListGraphQLURL,
		tmdb:    opts.TMDB,
	}
}

// aniListParsed is parseAniListURL's result; Status is empty when absent.
type aniListParsed struct {
	Username string
	Status   string
}

// pythonCapitalize is Python's str.capitalize(): first character upper case,
// the rest lower case.
func pythonCapitalize(value string) string {
	if value == "" {
		return ""
	}
	runes := []rune(strings.ToLower(value))
	runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
	return string(runes)
}

// parseAniListURL accepts the full animelist URL (with optional status) or a
// bare username, mirroring Python's two patterns and its error.
func parseAniListURL(listID string) (aniListParsed, error) {
	if match := aniListURLPattern.FindStringSubmatch(listID); match != nil {
		status := strings.Trim(match[2], "/")
		if status != "" {
			if _, ok := aniListStatuses[strings.ToUpper(status)]; ok {
				status = strings.ToUpper(status)
			} else {
				status = pythonCapitalize(status)
			}
		}
		return aniListParsed{Username: match[1], Status: status}, nil
	}

	// Python's re.match with the anchored pattern requires the whole string.
	if aniListUsernamePattern.MatchString(listID) {
		return aniListParsed{Username: listID}, nil
	}

	return aniListParsed{}, invalidListID(
		"Invalid AniList list ID format: %s. Expected: https://anilist.co/user/{username}/animelist or just username",
		listID)
}

// aniListQuery is the exact GraphQL document Python sends.
const aniListQuery = `
    query ($userName: String!, $type: MediaType!) {
      MediaListCollection(userName: $userName, type: $type) {
        lists {
          name
          isCustomList
          status
          entries {
            id
            status
            score
            progress
            media {
              id
              idMal
              title {
                romaji
                english
                native
              }
              type
              format
              status
              startDate {
                year
              }
              episodes
              season
              seasonYear
            }
          }
        }
      }
    }
    `

// aniListMedia is one entry's media object; absent media decodes as nil.
type aniListMedia struct {
	ID    *int `json:"id"`
	IDMal *int `json:"idMal"`
	Title struct {
		Romaji  string `json:"romaji"`
		English string `json:"english"`
		Native  string `json:"native"`
	} `json:"title"`
	// StartDate stays raw: an absent key yields no year, while an explicit
	// null makes Python's `.get("startDate", {}).get(...)` raise and the
	// entry is skipped. The raw value lets both cases stay distinct.
	StartDate json.RawMessage `json:"startDate"`
}

type aniListEntry struct {
	ID     *int          `json:"id"`
	Status string        `json:"status"`
	Media  *aniListMedia `json:"media"`
}

type aniListList struct {
	Name         string         `json:"name"`
	Status       string         `json:"status"`
	IsCustomList bool           `json:"isCustomList"`
	Entries      []aniListEntry `json:"entries"`
}

type aniListResponse struct {
	// RawMessage distinguishes an absent "errors" key from an empty array,
	// which Python's `"errors" in data` does.
	Errors json.RawMessage `json:"errors"`
	Data   struct {
		MediaListCollection struct {
			Lists []aniListList `json:"lists"`
		} `json:"MediaListCollection"`
	} `json:"data"`
}

// fetchEntries runs the GraphQL query and returns the selected entries.
func (a *AniList) fetchEntries(ctx context.Context, username, statusFilter string) ([]aniListEntry, error) {
	payload, err := json.Marshal(map[string]any{
		"query": aniListQuery,
		"variables": map[string]string{
			"userName": username,
			"type":     "ANIME",
		},
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("AniList API request failed: %w", err)
	}
	body, err := responseBody(resp)
	if err != nil {
		return nil, fmt.Errorf("AniList API request failed: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, newHTTPError("anilist", resp.StatusCode, ErrNotFound,
			"AniList user '%s' not found", username)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, newHTTPError("anilist", resp.StatusCode, ErrUnexpectedStatus,
			"AniList API HTTP error: %d", resp.StatusCode)
	}

	var decoded aniListResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, fmt.Errorf("AniList API error: invalid JSON: %w", err)
	}

	if len(decoded.Errors) > 0 {
		var graphqlErrors []struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(decoded.Errors, &graphqlErrors)
		messages := make([]string, 0, len(graphqlErrors))
		for _, graphqlErr := range graphqlErrors {
			message := graphqlErr.Message
			if message == "" {
				message = "Unknown error"
			}
			messages = append(messages, message)
		}
		return nil, fmt.Errorf("AniList GraphQL errors: %s: %w",
			strings.Join(messages, ", "), ErrGraphQL)
	}

	lists := decoded.Data.MediaListCollection.Lists
	if len(lists) == 0 {
		log.Printf("provider/anilist: no anime lists found for user %q", username)
		return []aniListEntry{}, nil
	}

	// AniList calls the watching status CURRENT.
	if strings.EqualFold(statusFilter, "WATCHING") {
		statusFilter = "CURRENT"
	}

	entries := make([]aniListEntry, 0)
	for _, list := range lists {
		if statusFilter == "" {
			entries = append(entries, list.Entries...)
			continue
		}
		if list.Status != "" && strings.EqualFold(list.Status, statusFilter) {
			entries = append(entries, list.Entries...)
			continue
		}
		for _, entry := range list.Entries {
			if strings.EqualFold(entry.Status, statusFilter) {
				entries = append(entries, entry)
			}
		}
	}
	return entries, nil
}

// aniListYear decodes startDate. An absent key is fine (nil year); an explicit
// null means Python would raise and skip the entry, reported as ok=false.
func aniListYear(raw json.RawMessage) (*int, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if string(raw) == "null" {
		return nil, false
	}
	var startDate struct {
		Year *int `json:"year"`
	}
	if err := json.Unmarshal(raw, &startDate); err != nil {
		return nil, false
	}
	return startDate.Year, true
}

// Fetch resolves the user's anime list to sync items, enriching TMDB IDs by
// title. AniList's own ids (anilist_id, mal_id) have no field on sync.Item and
// are dropped; the TMDB resolution Python performs with them is preserved.
func (a *AniList) Fetch(ctx context.Context, listID string) ([]sync.Item, error) {
	parsed, err := parseAniListURL(listID)
	if err != nil {
		return nil, err
	}

	entries, err := a.fetchEntries(ctx, parsed.Username, parsed.Status)
	if err != nil {
		return nil, err
	}

	items := make([]sync.Item, 0, len(entries))
	for _, entry := range entries {
		media := entry.Media
		if media == nil {
			continue
		}
		year, ok := aniListYear(media.StartDate)
		if !ok {
			continue
		}
		title := media.Title.English
		if title == "" {
			title = media.Title.Romaji
		}
		if title == "" {
			continue
		}

		var tmdbID *string
		if a.tmdb != nil && a.tmdb.Available() {
			// English title first, then romaji when it differs.
			if media.Title.English != "" {
				if found, err := a.tmdb.SearchByTitle(ctx, media.Title.English, year, "tv"); err != nil {
					log.Printf("provider/anilist: TMDB search failed for %q: %v", media.Title.English, err)
				} else if found != nil && found.TMDBID != 0 {
					tmdbID = optionalIDValue(found.TMDBID)
				}
			}
			if tmdbID == nil && media.Title.Romaji != "" && media.Title.Romaji != media.Title.English {
				if found, err := a.tmdb.SearchByTitle(ctx, media.Title.Romaji, year, "tv"); err != nil {
					log.Printf("provider/anilist: TMDB search failed for %q: %v", media.Title.Romaji, err)
				} else if found != nil && found.TMDBID != 0 {
					tmdbID = optionalIDValue(found.TMDBID)
				}
			}
		}

		items = append(items, sync.Item{
			Title:     title,
			MediaType: "tv",
			Year:      year,
			TMDBID:    tmdbID,
		})
	}
	return items, nil
}
