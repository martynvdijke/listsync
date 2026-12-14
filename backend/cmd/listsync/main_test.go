package main

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/config"
	"github.com/martynvdijke/listsync/backend/internal/store"
)

func TestImportSettingsListsRunsAdditivelyOnEveryStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lists.db")
	db, err := store.Open(path, "")
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	if err := db.SaveList(ctx, store.SaveListParams{
		ListType: "imdb",
		ListID:   "ls001",
		ListURL:  "https://www.imdb.com/list/ls001",
		UserID:   "1",
	}); err != nil {
		t.Fatalf("SaveList() error = %v", err)
	}
	if err := db.UpdateListSyncInfo(ctx, "imdb", "ls001", 9); err != nil {
		t.Fatalf("UpdateListSyncInfo() error = %v", err)
	}

	t.Setenv("IMDB_LISTS", "ls001, ls002::4, ls003::bad")
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	importSettingsLists(ctx, config.Config{DatabasePath: path}, db, logger)

	logs := logBuf.String()
	if !strings.Contains(logs, "imported configured lists") ||
		!strings.Contains(logs, "configured=2") ||
		!strings.Contains(logs, "inserted=1") ||
		!strings.Contains(logs, "updated=0") ||
		!strings.Contains(logs, "unchanged=1") ||
		!strings.Contains(logs, "skipped=1") {
		t.Fatalf("startup log missing counts:\n%s", logs)
	}
	if !strings.Contains(logs, "skipped configured list entry") {
		t.Fatalf("startup log missing warning:\n%s", logs)
	}

	lists, err := db.Lists(ctx)
	if err != nil {
		t.Fatalf("Lists() error = %v", err)
	}
	if len(lists) != 2 {
		t.Fatalf("lists = %#v, want existing + one new", lists)
	}
	for _, list := range lists {
		switch list.ListID {
		case "ls001":
			if list.ItemCount != 9 || list.LastSynced == nil || list.UserID != "1" {
				t.Fatalf("existing row altered: %#v", list)
			}
		case "ls002":
			if list.UserID != "4" || list.ListURL != "https://www.imdb.com/list/ls002" {
				t.Fatalf("new row wrong: %#v", list)
			}
		default:
			t.Fatalf("unexpected list: %#v", list)
		}
	}

	// A second start inserts nothing and keeps the same rows.
	logBuf.Reset()
	importSettingsLists(ctx, config.Config{DatabasePath: path}, db, logger)
	logs = logBuf.String()
	if !strings.Contains(logs, "configured=2") ||
		!strings.Contains(logs, "inserted=0") ||
		!strings.Contains(logs, "unchanged=2") {
		t.Fatalf("second startup log missing counts:\n%s", logs)
	}
}
