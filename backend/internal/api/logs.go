package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/martynvdijke/listsync/backend/internal/store"
)

// Log viewer endpoints: GET /api/logs/live, /api/logs/backend, /api/logs/entries
// and GET /api/sync-history/{session_id}/raw-logs.
//
// They mirror list_sync/web/routers/logs.py, list_sync/web/services/logs.py and
// list_sync/web/routers/sync_history.py. SSE is deliberately not implemented:
// the frontend only calls the JSON endpoints above.

// logLinePattern is _LOG_LINE_RE from list_sync/web/common.py.
var logLinePattern = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}),\d+ - (DEBUG|INFO|ERROR|WARNING) - (.+)$`)

// logCategoryKeywords is _LOG_CATEGORY_KEYWORDS, in the same order.
var logCategoryKeywords = []struct {
	name     string
	keywords []string
}{
	{"sync", []string{"sync", "session"}},
	{"fetching", []string{"fetch", "list"}},
	{"items", []string{"request", "skipped", "available", "not found", "added"}},
	{"matching", []string{"match", "resolv"}},
	{"api", []string{"seerr", "trakt", "tmdb", "api request", "http"}},
	{"webhook", []string{"webhook", "gotify"}},
	{"process", []string{"process", "pid", "signal", "cancel"}},
}

// logDataDir is the server's configured data directory, falling back to the
// same resolution every other Go API route uses.
func (s *server) logDataDir() string {
	if s.dataDir != "" {
		return s.dataDir
	}
	return resolveSyncControlDataDir()
}

// logFilePath is the canonical backend log file.
func (s *server) logFilePath() string {
	return filepath.Join(s.logDataDir(), "list_sync.log")
}

// logEntry is one parsed log line (LogEntry in Python).
type logEntry struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Category  string `json:"category"`
	Message   string `json:"message"`
	RawLine   string `json:"raw_line"`
	MediaInfo any    `json:"media_info"`
	line      int
}

// parseLogEntries reproduces get_log_entries' parsing, categorisation and
// sorting. It returns the filtered, sorted entries and the raw line count.
func parseLogEntries(content string, levelFilter *string, categories []string, search *string, sortOrder string) ([]logEntry, int) {
	if content == "" {
		return []logEntry{}, 0
	}
	lines := strings.Split(content, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	entries := make([]logEntry, 0, len(lines))
	for i, raw := range lines {
		stripped := strings.TrimSpace(raw)
		match := logLinePattern.FindStringSubmatch(stripped)
		if match == nil {
			continue
		}
		timestamp := match[1]
		if parsed, err := time.Parse("2006-01-02 15:04:05", match[1]); err == nil {
			timestamp = parsed.Format("2006-01-02T15:04:05")
		}
		message := match[3]
		lowered := strings.ToLower(message)
		category := "general"
		for _, candidate := range logCategoryKeywords {
			matched := false
			for _, keyword := range candidate.keywords {
				if strings.Contains(lowered, keyword) {
					matched = true
					break
				}
			}
			if matched {
				category = candidate.name
				break
			}
		}
		entries = append(entries, logEntry{
			ID:        fmt.Sprintf("log-%d", i+1),
			Timestamp: timestamp,
			Level:     match[2],
			Category:  category,
			Message:   message,
			RawLine:   stripped,
			MediaInfo: nil,
			line:      i + 1,
		})
	}

	filtered := entries
	if levelFilter != nil {
		next := make([]logEntry, 0, len(filtered))
		for _, entry := range filtered {
			if entry.Level == *levelFilter {
				next = append(next, entry)
			}
		}
		filtered = next
	}
	if len(categories) > 0 {
		next := make([]logEntry, 0, len(filtered))
		for _, entry := range filtered {
			for _, category := range categories {
				if entry.Category == category {
					next = append(next, entry)
					break
				}
			}
		}
		filtered = next
	}
	if search != nil {
		lowered := strings.ToLower(*search)
		next := make([]logEntry, 0, len(filtered))
		for _, entry := range filtered {
			if strings.Contains(strings.ToLower(entry.Message), lowered) {
				next = append(next, entry)
			}
		}
		filtered = next
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		left, right := filtered[i], filtered[j]
		if left.Timestamp != right.Timestamp {
			if sortOrder == "desc" {
				return left.Timestamp > right.Timestamp
			}
			return left.Timestamp < right.Timestamp
		}
		if sortOrder == "desc" {
			return left.line > right.line
		}
		return left.line < right.line
	})

	return filtered, len(lines)
}

// logPagination is the pagination object the entries endpoint emits.
type logPagination struct {
	Page       int  `json:"page"`
	Limit      int  `json:"limit"`
	TotalItems int  `json:"total_items"`
	TotalPages int  `json:"total_pages"`
	HasNext    bool `json:"has_next"`
	HasPrev    bool `json:"has_prev"`
}

type logEntriesFilters struct {
	Level      *string  `json:"level"`
	Categories []string `json:"categories"`
	Search     *string  `json:"search"`
	SortOrder  string   `json:"sort_order"`
}

type logEntriesResponse struct {
	Entries      []logEntry        `json:"entries"`
	TotalCount   int               `json:"total_count"`
	HasMore      bool              `json:"has_more"`
	LastPosition int               `json:"last_position"`
	Pagination   logPagination     `json:"pagination"`
	Filters      logEntriesFilters `json:"filters"`
}

// validLogLevel reports whether a level query value is one Python accepts.
func validLogLevel(value string) bool {
	switch value {
	case "DEBUG", "INFO", "WARNING", "ERROR":
		return true
	}
	return false
}

// optionalQuery distinguishes an absent parameter (nil) from a present one.
func optionalQuery(r *http.Request, key string) *string {
	if !r.URL.Query().Has(key) {
		return nil
	}
	value := r.URL.Query().Get(key)
	return &value
}

// handleLogsEntries serves GET /api/logs/entries.
func (s *server) handleLogsEntries(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 50, 1, 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 100")
		return
	}

	query := r.URL.Query()
	level := optionalQuery(r, "level")
	if level != nil && !validLogLevel(*level) {
		writeError(w, http.StatusBadRequest, "level must be one of DEBUG, INFO, WARNING, ERROR")
		return
	}
	categories, categoriesPresent := query["category"]
	if !categoriesPresent {
		categories = nil
	}
	search := optionalQuery(r, "search")
	sortOrder := query.Get("sort_order")
	if sortOrder == "" {
		sortOrder = "desc"
	}
	if sortOrder != "asc" && sortOrder != "desc" {
		writeError(w, http.StatusBadRequest, "sort_order must be one of asc, desc")
		return
	}

	raw, err := os.ReadFile(s.logFilePath())
	content := ""
	if err == nil {
		content = string(raw)
	}
	entries, rawLines := parseLogEntries(content, level, categories, search, sortOrder)

	totalCount := len(entries)
	offset := (page - 1) * limit
	start := offset
	if start > totalCount {
		start = totalCount
	}
	end := start + limit
	if end > totalCount {
		end = totalCount
	}
	paginated := entries[start:end]
	if paginated == nil {
		paginated = []logEntry{}
	}
	totalPages := 0
	if totalCount > 0 {
		totalPages = (totalCount + limit - 1) / limit
	}

	writeJSON(w, http.StatusOK, logEntriesResponse{
		Entries:      paginated,
		TotalCount:   totalCount,
		HasMore:      end < totalCount,
		LastPosition: rawLines,
		Pagination: logPagination{
			Page:       page,
			Limit:      limit,
			TotalItems: totalCount,
			TotalPages: totalPages,
			HasNext:    end < totalCount,
			HasPrev:    page > 1,
		},
		Filters: logEntriesFilters{
			Level:      level,
			Categories: categories,
			Search:     search,
			SortOrder:  sortOrder,
		},
	})
}

// logLinesResponse is the shared body of /api/logs/live and /api/logs/backend.
type logLinesResponse struct {
	Success    bool     `json:"success"`
	Error      string   `json:"error,omitempty"`
	Lines      []string `json:"lines"`
	TotalLines int      `json:"total_lines"`
	FileSize   *int     `json:"file_size,omitempty"`
	FilePath   string   `json:"file_path,omitempty"`
	Page       int      `json:"page"`
	Limit      int      `json:"limit"`
	TotalPages int      `json:"total_pages"`
	HasNext    bool     `json:"has_next"`
	HasPrev    bool     `json:"has_prev"`
	SortOrder  string   `json:"sort_order,omitempty"`
}

// paginateLogLines is the exact slicing the Python log endpoints use.
func paginateLogLines(content string, page, limit int, sortOrder string) logLinesResponse {
	allLines := strings.Split(strings.TrimSpace(content), "\n")
	totalLines := len(allLines)
	totalPages := (totalLines + limit - 1) / limit
	start := (page - 1) * limit
	end := start + limit

	var lines []string
	if sortOrder == "desc" {
		reversed := make([]string, len(allLines))
		for i, line := range allLines {
			reversed[len(allLines)-1-i] = line
		}
		lines = slicePage(reversed, start, end)
	} else {
		lines = slicePage(allLines, start, end)
	}

	fileSize := utf8.RuneCountInString(content)
	return logLinesResponse{
		Success:    true,
		Lines:      lines,
		TotalLines: totalLines,
		FileSize:   &fileSize,
		Page:       page,
		Limit:      limit,
		TotalPages: totalPages,
		HasNext:    page < totalPages,
		HasPrev:    page > 1,
		SortOrder:  sortOrder,
	}
}

func slicePage(lines []string, start, end int) []string {
	if start > len(lines) {
		start = len(lines)
	}
	if end > len(lines) {
		end = len(lines)
	}
	if start > end {
		start = end
	}
	out := lines[start:end]
	if out == nil {
		return []string{}
	}
	return out
}

// handleLogsLive serves GET /api/logs/live.
func (s *server) handleLogsLive(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 200, 1, 500)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 500")
		return
	}
	sortOrder := r.URL.Query().Get("sort_order")
	if sortOrder == "" {
		sortOrder = "desc"
	}
	if sortOrder != "asc" && sortOrder != "desc" {
		writeError(w, http.StatusBadRequest, "sort_order must be one of asc, desc")
		return
	}

	paths := []string{
		"/var/log/supervisor/listsync-core.log",
		"logs/listsync-core.log",
		"/usr/src/app/logs/listsync-core.log",
		s.logFilePath(),
	}
	content := ""
	fileUsed := ""
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		content = string(raw)
		fileUsed = path
		break
	}

	if content == "" {
		writeJSON(w, http.StatusOK, logLinesResponse{
			Success:    false,
			Error:      "No log file found",
			Lines:      []string{},
			TotalLines: 0,
			Page:       page,
			Limit:      limit,
			TotalPages: 0,
			HasNext:    false,
			HasPrev:    false,
		})
		return
	}

	response := paginateLogLines(content, page, limit, sortOrder)
	response.FilePath = fileUsed
	writeJSON(w, http.StatusOK, response)
}

// handleLogsBackend serves GET /api/logs/backend.
func (s *server) handleLogsBackend(w http.ResponseWriter, r *http.Request) {
	page, ok := parseBoundedInt(r, "page", 1, 1, 1<<31-1)
	if !ok {
		writeError(w, http.StatusBadRequest, "page must be one or greater")
		return
	}
	limit, ok := parseBoundedInt(r, "limit", 200, 1, 500)
	if !ok {
		writeError(w, http.StatusBadRequest, "limit must be between 1 and 500")
		return
	}
	sortOrder := r.URL.Query().Get("sort_order")
	if sortOrder == "" {
		sortOrder = "desc"
	}
	if sortOrder != "asc" && sortOrder != "desc" {
		writeError(w, http.StatusBadRequest, "sort_order must be one of asc, desc")
		return
	}

	path := s.logFilePath()
	raw, err := os.ReadFile(path)
	if err != nil {
		message := "Backend log file not found"
		if !os.IsNotExist(err) {
			message = err.Error()
		}
		writeJSON(w, http.StatusOK, logLinesResponse{
			Success:    false,
			Error:      message,
			Lines:      []string{},
			TotalLines: 0,
			Page:       page,
			Limit:      limit,
			TotalPages: 0,
			HasNext:    false,
			HasPrev:    false,
		})
		return
	}
	response := paginateLogLines(string(raw), page, limit, sortOrder)
	response.FilePath = path
	writeJSON(w, http.StatusOK, response)
}

// rawLogsResponse is GET /api/sync-history/{session_id}/raw-logs.
type rawLogsResponse struct {
	SessionID      string   `json:"session_id"`
	Lines          []string `json:"lines"`
	LineCount      int      `json:"line_count"`
	StartTimestamp *string  `json:"start_timestamp"`
	EndTimestamp   *string  `json:"end_timestamp"`
}

// handleSyncHistoryRawLogs serves GET /api/sync-history/{session_id}/raw-logs.
func (s *server) handleSyncHistoryRawLogs(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("session_id")
	session, err := s.store.SyncSessionByID(r.Context(), sessionID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "Session not found")
		return
	}
	if err != nil {
		s.logger.Error("read sync session for raw logs", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	var startTime, endTime *time.Time
	startValid, endValid := true, true
	if session.StartTimestamp != nil {
		parsed, _, ok := parseSyncTimestamp(*session.StartTimestamp)
		if ok {
			startTime = &parsed
		} else {
			startValid = false
		}
	}
	if session.EndTimestamp != nil {
		parsed, _, ok := parseSyncTimestamp(*session.EndTimestamp)
		if ok {
			endTime = &parsed
		} else {
			endValid = false
		}
	}
	// Python drops both bounds when either conversion fails.
	if !startValid || !endValid {
		startTime, endTime = nil, nil
	}

	content, err := os.ReadFile(s.logFilePath())
	if err != nil {
		content = nil
	}
	entries, _ := parseLogEntries(string(content), nil, nil, nil, "asc")

	lines := make([]string, 0)
	for _, entry := range entries {
		lineTime, _, ok := parseSyncTimestamp(entry.Timestamp)
		if !ok {
			continue
		}
		if startTime != nil && lineTime.Before(*startTime) {
			continue
		}
		if endTime != nil && lineTime.After(*endTime) {
			continue
		}
		lines = append(lines, entry.RawLine)
	}

	writeJSON(w, http.StatusOK, rawLogsResponse{
		SessionID:      sessionID,
		Lines:          lines,
		LineCount:      len(lines),
		StartTimestamp: session.StartTimestamp,
		EndTimestamp:   session.EndTimestamp,
	})
}
