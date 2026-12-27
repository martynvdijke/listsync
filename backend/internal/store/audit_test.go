package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func openAuditTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "audit.db"), "")
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestAuditRoundTripFiltersAndOrder(t *testing.T) {
	ctx := context.Background()
	st := openAuditTestStore(t)

	entries := []AuditEntry{
		{
			CreatedAt:     "2026-01-01T10:00:00Z",
			ActorType:     "user",
			ActorID:       "alice@example.test",
			ActorUsername: "alice@example.test",
			ActorName:     "Alice",
			ActorRole:     "admin",
			AuthMethod:    "oidc",
			IP:            "198.51.100.1",
			UserAgent:     "TestAgent/1.0",
			Action:        "list.create",
			EntityType:    "list",
			EntityID:      "imdb:ls1",
			Summary:       "Alice added imdb list ls1",
			Metadata:      `{"list_type":"imdb","list_id":"ls1"}`,
			Outcome:       "success",
			HTTPStatus:    200,
		},
		{
			CreatedAt:     "2026-01-02T10:00:00Z",
			ActorType:     "user",
			ActorID:       "bob@example.test",
			ActorUsername: "bob@example.test",
			ActorName:     "Bob",
			AuthMethod:    "forward",
			IP:            "198.51.100.2",
			Action:        "list.delete",
			EntityType:    "list",
			EntityID:      "trakt:l2",
			Summary:       "Bob deleted trakt list l2",
			Metadata:      `{"list_type":"trakt"}`,
			Outcome:       "success",
			HTTPStatus:    200,
		},
		{
			CreatedAt:  "2026-01-03T10:00:00Z",
			ActorType:  "anonymous",
			IP:         "203.0.113.9",
			Action:     "http.post.api.lists",
			EntityType: "list",
			EntityID:   "imdb:ls1",
			Summary:    "POST /api/lists -> 401",
			Metadata:   `{"http_status":401}`,
			Outcome:    "denied",
			HTTPStatus: 401,
		},
	}
	for _, entry := range entries {
		if _, err := st.RecordAudit(ctx, entry); err != nil {
			t.Fatalf("RecordAudit(%s) error = %v", entry.Action, err)
		}
	}

	t.Run("all newest first with pagination", func(t *testing.T) {
		page, err := st.ListAudit(ctx, AuditQuery{})
		if err != nil {
			t.Fatalf("ListAudit() error = %v", err)
		}
		if page.Total != 3 || len(page.Entries) != 3 || page.Limit != 50 {
			t.Fatalf("page = %#v", page)
		}
		if page.Entries[0].Action != "http.post.api.lists" || page.Entries[2].Action != "list.create" {
			t.Fatalf("order = %v, %v, %v", page.Entries[0].Action, page.Entries[1].Action, page.Entries[2].Action)
		}
		if page.Entries[2].Metadata != `{"list_type":"imdb","list_id":"ls1"}` ||
			page.Entries[2].ActorName != "Alice" || page.Entries[2].Status != "success" {
			t.Fatalf("roundtrip entry = %#v", page.Entries[2])
		}

		limited, err := st.ListAudit(ctx, AuditQuery{Limit: 1, Offset: 1})
		if err != nil {
			t.Fatalf("ListAudit paged error = %v", err)
		}
		if limited.Total != 3 || len(limited.Entries) != 1 || limited.Entries[0].Action != "list.delete" {
			t.Fatalf("paged = %#v", limited)
		}
	})

	t.Run("filters", func(t *testing.T) {
		cases := []struct {
			name  string
			query AuditQuery
			want  int
		}{
			{"actor username", AuditQuery{Actor: "alice"}, 1},
			{"actor name", AuditQuery{Actor: "bob"}, 1},
			{"action", AuditQuery{Action: "list.delete"}, 1},
			{"entity type and id", AuditQuery{EntityType: "list", EntityID: "imdb:ls1"}, 2},
			{"ip", AuditQuery{IP: "198.51.100.2"}, 1},
			{"status denied", AuditQuery{Status: "denied"}, 1},
			{"from date", AuditQuery{From: "2026-01-02"}, 2},
			{"to date inclusive", AuditQuery{To: "2026-01-02"}, 2},
			{"range", AuditQuery{From: "2026-01-02", To: "2026-01-02"}, 1},
			{"no match", AuditQuery{Actor: "nobody"}, 0},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				page, err := st.ListAudit(ctx, tc.query)
				if err != nil {
					t.Fatalf("ListAudit() error = %v", err)
				}
				if page.Total != tc.want || len(page.Entries) != tc.want {
					t.Fatalf("query %#v got total=%d len=%d", tc.query, page.Total, len(page.Entries))
				}
			})
		}
	})

	t.Run("clamps and defaults", func(t *testing.T) {
		id, err := st.RecordAudit(ctx, AuditEntry{
			Action:        "test.clamp",
			UserAgent:     strings.Repeat("a", 900),
			Metadata:      "",
			ActorUsername: strings.Repeat("u", 400),
		})
		if err != nil || id == 0 {
			t.Fatalf("RecordAudit clamp error = %v id = %d", err, id)
		}
		page, err := st.ListAudit(ctx, AuditQuery{Action: "test.clamp"})
		if err != nil || len(page.Entries) != 1 {
			t.Fatalf("ListAudit clamp error = %v page = %#v", err, page)
		}
		got := page.Entries[0]
		if len([]rune(got.UserAgent)) != 512 || len([]rune(got.ActorUsername)) != 256 {
			t.Fatalf("clamp lengths = %d, %d", len([]rune(got.UserAgent)), len([]rune(got.ActorUsername)))
		}
		if got.Metadata != "{}" || got.Outcome != "success" || got.Status != "success" || got.CreatedAt == "" {
			t.Fatalf("defaults = %#v", got)
		}
	})

	t.Run("rows survive reopen and schema is idempotent", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "reopen.db")
		first, err := Open(path, "")
		if err != nil {
			t.Fatalf("Open first error = %v", err)
		}
		if _, err := first.RecordAudit(ctx, AuditEntry{Action: "persist.check", ActorUsername: "alice"}); err != nil {
			t.Fatalf("RecordAudit error = %v", err)
		}
		if err := first.Close(); err != nil {
			t.Fatalf("Close error = %v", err)
		}
		second, err := Open(path, "")
		if err != nil {
			t.Fatalf("Open second error = %v", err)
		}
		defer second.Close()
		page, err := second.ListAudit(ctx, AuditQuery{Action: "persist.check"})
		if err != nil || page.Total != 1 || page.Entries[0].ActorUsername != "alice" {
			t.Fatalf("reopened page = %#v err = %v", page, err)
		}
	})
}
