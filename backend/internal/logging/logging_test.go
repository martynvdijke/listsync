package logging

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var logLineShape = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2},\d{3} - (DEBUG|INFO|WARNING|ERROR) - .+\n$`)

func TestHandlerWritesPythonLineShape(t *testing.T) {
	var stdout bytes.Buffer
	var file bytes.Buffer
	handler := NewHandler(
		slog.NewTextHandler(&stdout, &slog.HandlerOptions{Level: slog.LevelDebug}),
		&file,
	)
	logger := slog.New(handler).With("component", "test")

	logger.Debug("starting", "count", 1)
	logger.Info("hello world")
	logger.Warn("careful")
	logger.Error("failed", "error", "boom")

	lines := strings.Split(strings.TrimRight(file.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("file lines = %d, want 4: %q", len(lines), file.String())
	}
	for _, line := range lines {
		if !logLineShape.MatchString(line + "\n") {
			t.Errorf("line does not match the parser shape: %q", line)
		}
	}
	if !strings.Contains(lines[0], " - DEBUG - ") {
		t.Errorf("debug line = %q", lines[0])
	}
	if !strings.Contains(lines[1], " - INFO - hello world") {
		t.Errorf("info line = %q", lines[1])
	}
	if !strings.Contains(lines[2], " - WARNING - careful") {
		t.Errorf("warning line = %q", lines[2])
	}
	if !strings.Contains(lines[3], " - ERROR - failed") {
		t.Errorf("error line = %q", lines[3])
	}
	if !strings.Contains(lines[1], "component=test") {
		t.Errorf("with-attrs lost: %q", lines[1])
	}
}

func TestHandlerKeepsStdoutHumanFormat(t *testing.T) {
	var stdout bytes.Buffer
	var file bytes.Buffer
	logger := slog.New(NewHandler(
		slog.NewTextHandler(&stdout, &slog.HandlerOptions{Level: slog.LevelInfo}),
		&file,
	))

	logger.Info("to both sinks", "k", "v")

	if !strings.Contains(stdout.String(), "msg=\"to both sinks\"") || !strings.Contains(stdout.String(), "k=v") {
		t.Errorf("stdout = %q, want the unchanged slog text format", stdout.String())
	}
	if !strings.Contains(file.String(), " - INFO - to both sinks k=v") {
		t.Errorf("file = %q", file.String())
	}
}

func TestHandlerNilFileIsStdoutOnly(t *testing.T) {
	var stdout bytes.Buffer
	logger := slog.New(NewHandler(
		slog.NewTextHandler(&stdout, &slog.HandlerOptions{Level: slog.LevelInfo}),
		nil,
	))

	logger.Info("still logs")

	if !strings.Contains(stdout.String(), "still logs") {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestOpenFileFailsWhenDirectoryIsFile(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}

	_, err := OpenFile(filepath.Join(blocker, "list_sync.log"), 0, 0)
	if err == nil {
		t.Fatal("OpenFile succeeded under a regular file, want an error")
	}
}

func TestRotatingWriterRotatesAndDropsOldest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "list_sync.log")

	writer, err := OpenFile(path, 120, 2)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer writer.Close()

	logger := slog.New(NewHandler(
		slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelInfo}),
		writer,
	))
	for i := 0; i < 20; i++ {
		logger.Info("rotation test line with some padding", "n", i)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("live log missing: %v", err)
	}
	for _, backup := range []string{path + ".1", path + ".2"} {
		info, err := os.Stat(backup)
		if err != nil {
			t.Fatalf("backup %s missing: %v", backup, err)
		}
		if info.Size() == 0 {
			t.Errorf("backup %s is empty", backup)
		}
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Errorf("oldest backup .3 should have been dropped (err=%v)", err)
	}
}

func TestRotatingWriterRotatesBeforeCrossingLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "list_sync.log")

	writer, err := OpenFile(path, 40, 5)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer writer.Close()

	chunk := []byte("0123456789\n")
	for i := 0; i < 8; i++ {
		if _, err := writer.Write(chunk); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("expected a rotation backup: %v", err)
	}
}

func TestRecordTimestampIsPreserved(t *testing.T) {
	var file bytes.Buffer
	handler := NewHandler(
		slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelInfo}),
		&file,
	).WithAttrs(nil)
	record := slog.NewRecord(time.Date(2026, 1, 2, 3, 4, 5, 123_000_000, time.Local), slog.LevelInfo, "timed", 0)

	if err := handler.Handle(context.Background(), record); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !strings.HasPrefix(file.String(), "2026-01-02 03:04:05,123 - INFO - timed") {
		t.Errorf("line = %q", file.String())
	}
}
