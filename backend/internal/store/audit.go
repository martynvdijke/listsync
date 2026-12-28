package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AuditEntry is one append-only audit trail row. Account snapshots
// (username/name) are stored on the row so renaming or deleting an account
// never rewrites history.
type AuditEntry struct {
	ID            int64  `json:"id"`
	CreatedAt     string `json:"created_at"`
	ActorType     string `json:"actor_type"`
	ActorID       string `json:"actor_id"`
	ActorUsername string `json:"actor_username"`
	ActorName     string `json:"actor_name"`
	ActorRole     string `json:"actor_role"`
	AuthMethod    string `json:"auth_method"`
	IP            string `json:"ip"`
	UserAgent     string `json:"user_agent"`
	Action        string `json:"action"`
	EntityType    string `json:"entity_type"`
	EntityID      string `json:"entity_id"`
	Summary       string `json:"summary"`
	Metadata      string `json:"metadata"`
	Outcome       string `json:"outcome"`
	Status        string `json:"status"`
	HTTPStatus    int    `json:"http_status"`
}

// AuditQuery filters ListAudit. Empty fields are ignored. From/To accept
// RFC3339 timestamps or YYYY-MM-DD dates (To is inclusive for a date-only
// bound).
type AuditQuery struct {
	Actor      string
	Action     string
	EntityType string
	EntityID   string
	IP         string
	Status     string
	From       string
	To         string
	Limit      int
	Offset     int
}

// AuditPage is one page of audit rows, newest first.
type AuditPage struct {
	Entries []AuditEntry `json:"entries"`
	Total   int          `json:"total"`
	Limit   int          `json:"limit"`
	Offset  int          `json:"offset"`
}

const (
	auditDefaultLimit = 50
	auditMaxLimit     = 200
)

// RecordAudit appends one audit row and returns its id. It never updates an
// existing row: the table is append-only.
func (s *Store) RecordAudit(ctx context.Context, entry AuditEntry) (int64, error) {
	entry.CreatedAt = strings.TrimSpace(entry.CreatedAt)
	if entry.CreatedAt == "" {
		entry.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	entry.Outcome = strings.TrimSpace(entry.Outcome)
	if entry.Outcome == "" {
		entry.Outcome = "success"
	}
	if strings.TrimSpace(entry.Status) == "" {
		entry.Status = entry.Outcome
	}
	entry.Metadata = strings.TrimSpace(entry.Metadata)
	if entry.Metadata == "" {
		entry.Metadata = "{}"
	}

	entry.ActorType = clampAudit(entry.ActorType, 64)
	entry.ActorID = clampAudit(entry.ActorID, 256)
	entry.ActorUsername = clampAudit(entry.ActorUsername, 256)
	entry.ActorName = clampAudit(entry.ActorName, 256)
	entry.ActorRole = clampAudit(entry.ActorRole, 128)
	entry.AuthMethod = clampAudit(entry.AuthMethod, 64)
	entry.IP = clampAudit(entry.IP, 128)
	entry.UserAgent = clampAudit(entry.UserAgent, 512)
	entry.Action = clampAudit(entry.Action, 128)
	entry.EntityType = clampAudit(entry.EntityType, 128)
	entry.EntityID = clampAudit(entry.EntityID, 256)
	entry.Summary = clampAudit(entry.Summary, 2000)
	entry.Metadata = clampAudit(entry.Metadata, 65536)
	entry.Outcome = clampAudit(entry.Outcome, 32)
	entry.Status = clampAudit(entry.Status, 32)

	result, err := s.db.ExecContext(ctx, `
		INSERT INTO audit_log (
			created_at, actor_type, actor_id, actor_username, actor_name,
			actor_role, auth_method, ip, user_agent, action, entity_type,
			entity_id, summary, metadata, outcome, status, http_status
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		entry.CreatedAt, entry.ActorType, entry.ActorID, entry.ActorUsername,
		entry.ActorName, entry.ActorRole, entry.AuthMethod, entry.IP,
		entry.UserAgent, entry.Action, entry.EntityType, entry.EntityID,
		entry.Summary, entry.Metadata, entry.Outcome, entry.Status,
		entry.HTTPStatus,
	)
	if err != nil {
		return 0, fmt.Errorf("insert audit log: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("audit log id: %w", err)
	}
	return id, nil
}

// ListAudit returns audit rows matching q newest first.
func (s *Store) ListAudit(ctx context.Context, q AuditQuery) (AuditPage, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = auditDefaultLimit
	}
	if limit > auditMaxLimit {
		limit = auditMaxLimit
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}

	conditions := make([]string, 0, 8)
	args := make([]any, 0, 16)

	if actor := strings.TrimSpace(q.Actor); actor != "" {
		pattern := "%" + strings.ToLower(actor) + "%"
		conditions = append(conditions, "(LOWER(actor_username) LIKE ? OR LOWER(actor_name) LIKE ? OR LOWER(actor_id) LIKE ?)")
		args = append(args, pattern, pattern, pattern)
	}
	if action := strings.TrimSpace(q.Action); action != "" {
		conditions = append(conditions, "action = ?")
		args = append(args, action)
	}
	if entityType := strings.TrimSpace(q.EntityType); entityType != "" {
		conditions = append(conditions, "entity_type = ?")
		args = append(args, entityType)
	}
	if entityID := strings.TrimSpace(q.EntityID); entityID != "" {
		conditions = append(conditions, "entity_id = ?")
		args = append(args, entityID)
	}
	if ip := strings.TrimSpace(q.IP); ip != "" {
		conditions = append(conditions, "ip = ?")
		args = append(args, ip)
	}
	if status := strings.TrimSpace(q.Status); status != "" {
		conditions = append(conditions, "outcome = ?")
		args = append(args, status)
	}
	if from, ok := parseAuditBound(q.From, false); ok {
		conditions = append(conditions, "created_at >= ?")
		args = append(args, from)
	}
	if to, ok := parseAuditBound(q.To, true); ok {
		conditions = append(conditions, "created_at < ?")
		args = append(args, to)
	}

	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_log"+where, args...).Scan(&total); err != nil {
		return AuditPage{}, fmt.Errorf("count audit log: %w", err)
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, created_at, actor_type, actor_id, actor_username, actor_name,
		       actor_role, auth_method, ip, user_agent, action, entity_type,
		       entity_id, summary, metadata, outcome, status, http_status
		FROM audit_log`+where+`
		ORDER BY created_at DESC, id DESC
		LIMIT ? OFFSET ?
	`, append(args, limit, offset)...)
	if err != nil {
		return AuditPage{}, fmt.Errorf("query audit log: %w", err)
	}
	defer rows.Close()

	entries := make([]AuditEntry, 0)
	for rows.Next() {
		var entry AuditEntry
		if err := rows.Scan(
			&entry.ID, &entry.CreatedAt, &entry.ActorType, &entry.ActorID,
			&entry.ActorUsername, &entry.ActorName, &entry.ActorRole,
			&entry.AuthMethod, &entry.IP, &entry.UserAgent, &entry.Action,
			&entry.EntityType, &entry.EntityID, &entry.Summary, &entry.Metadata,
			&entry.Outcome, &entry.Status, &entry.HTTPStatus,
		); err != nil {
			return AuditPage{}, fmt.Errorf("scan audit log: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return AuditPage{}, fmt.Errorf("iterate audit log: %w", err)
	}

	return AuditPage{
		Entries: entries,
		Total:   total,
		Limit:   limit,
		Offset:  offset,
	}, nil
}

// parseAuditBound turns an RFC3339 timestamp or YYYY-MM-DD date into the UTC
// text form stored in audit_log.created_at. A date-only upper bound (endOfDay)
// becomes the exclusive start of the next day, so the whole day is included.
func parseAuditBound(value string, endOfDay bool) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed.UTC().Format(time.RFC3339Nano), true
	}
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		parsed = parsed.UTC()
		if endOfDay {
			parsed = parsed.AddDate(0, 0, 1)
		}
		return parsed.Format(time.RFC3339Nano), true
	}
	return "", false
}

func clampAudit(value string, max int) string {
	if len(value) <= max {
		return value
	}
	// Trim on a rune boundary so truncated UTF-8 never corrupts the row.
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}
