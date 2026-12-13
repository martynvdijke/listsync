// Package logging provides the process log sink the log-viewer endpoints read.
//
// The service logs through slog to stdout, but /api/logs/* and
// /api/sync-history/{id}/raw-logs read <data>/list_sync.log and parse lines in
// the old Python format:
//
//	2026-01-01 12:00:00,123 - INFO - message
//
// NewHandler fans a record out to the existing stdout handler (human text,
// untouched) and to a file writer that renders that Python-compatible shape.
// The timestamp uses the record's own time, which is the local wall clock
// (matching Python logging's default formatter); the parser in
// internal/api/logs.go accepts it because it only reads the wall-clock fields.
package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// DefaultMaxBytes is the size at which list_sync.log is rotated (20 MB).
	DefaultMaxBytes int64 = 20 * 1024 * 1024
	// DefaultMaxBackups is how many rotated files list_sync.log.1 … .5 are kept.
	DefaultMaxBackups = 5
)

// Handler is a slog.Handler that writes every record to stdout through the
// supplied handler and to file in the Python-compatible log-line format.
//
// A nil file degrades to stdout-only; that is the fallback used when the log
// file cannot be opened.
type Handler struct {
	stdout slog.Handler
	file   io.Writer
	attrs  []slog.Attr
	groups []string
}

// NewHandler builds a fan-out handler. stdout must not be nil; file may be nil.
func NewHandler(stdout slog.Handler, file io.Writer) slog.Handler {
	return &Handler{stdout: stdout, file: file}
}

// Enabled delegates to the stdout handler so both sinks share one level.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	if h.stdout == nil {
		return true
	}
	return h.stdout.Enabled(ctx, level)
}

// Handle writes the record to stdout unchanged and to the file in the
// Python-compatible format. A stdout failure does not suppress the file line,
// and vice versa.
func (h *Handler) Handle(ctx context.Context, record slog.Record) error {
	var firstErr error
	if h.stdout != nil {
		if err := h.stdout.Handle(ctx, record.Clone()); err != nil {
			firstErr = err
		}
	}
	if h.file != nil {
		if _, err := io.WriteString(h.file, formatLine(record, h.attrs, h.groups)); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// WithAttrs returns a handler whose file lines include attrs. The stdout
// handler keeps its own attribute handling.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := &Handler{
		stdout: h.stdout,
		file:   h.file,
		attrs:  append(append([]slog.Attr{}, h.attrs...), attrs...),
		groups: append([]string{}, h.groups...),
	}
	if h.stdout != nil {
		next.stdout = h.stdout.WithAttrs(attrs)
	}
	return next
}

// WithGroup returns a handler that prefixes subsequent attributes with name.
func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := &Handler{
		stdout: h.stdout,
		file:   h.file,
		attrs:  append([]slog.Attr{}, h.attrs...),
		groups: append(append([]string{}, h.groups...), name),
	}
	if h.stdout != nil {
		next.stdout = h.stdout.WithGroup(name)
	}
	return next
}

// formatLine renders one Python-compatible log line.
func formatLine(record slog.Record, attrs []slog.Attr, groups []string) string {
	var body strings.Builder
	body.WriteString(record.Message)

	for _, attr := range groupAttrs(attrs, groups) {
		appendAttr(&body, attr)
	}
	record.Attrs(func(attr slog.Attr) bool {
		appendAttr(&body, qualifyAttr(attr, groups))
		return true
	})

	message := body.String()
	if message == "" {
		message = "-"
	}
	millis := record.Time.Nanosecond() / int(1e6)
	return fmt.Sprintf("%s,%03d - %s - %s\n",
		record.Time.Format("2006-01-02 15:04:05"),
		millis,
		levelName(record.Level),
		message,
	)
}

// groupAttrs qualifies handler-level attributes with the active groups.
func groupAttrs(attrs []slog.Attr, groups []string) []slog.Attr {
	if len(groups) == 0 {
		return attrs
	}
	qualified := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		qualified = append(qualified, qualifyAttr(attr, groups))
	}
	return qualified
}

// qualifyAttr prefixes a non-group attribute key with the active group path.
func qualifyAttr(attr slog.Attr, groups []string) slog.Attr {
	if len(groups) == 0 || attr.Key == "" {
		return attr
	}
	attr.Key = strings.Join(groups, ".") + "." + attr.Key
	return attr
}

// appendAttr writes one key=value pair (or a flattened group) to the body.
func appendAttr(body *strings.Builder, attr slog.Attr) {
	attr.Value = attr.Value.Resolve()
	if attr.Equal(slog.Attr{}) {
		return
	}
	if attr.Value.Kind() == slog.KindGroup {
		for _, inner := range attr.Value.Group() {
			appendAttr(body, inner)
		}
		return
	}
	body.WriteByte(' ')
	body.WriteString(attr.Key)
	body.WriteByte('=')
	body.WriteString(attr.Value.String())
}

// levelName maps slog levels onto the four names the log parser accepts.
func levelName(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return "ERROR"
	case level >= slog.LevelWarn:
		return "WARNING"
	case level >= slog.LevelInfo:
		return "INFO"
	default:
		return "DEBUG"
	}
}

// RotatingWriter is an io.Writer that appends to a file and rotates it when a
// write would cross maxBytes: the oldest backup is dropped, the rest shift up
// by one, and the live file becomes .1. It is safe for concurrent use and the
// rotation state is checked on every write.
type RotatingWriter struct {
	path       string
	maxBytes   int64
	maxBackups int

	mu   sync.Mutex
	file *os.File
	size int64
}

// OpenFile opens (creating the directory and file as needed) the live log file
// described by path. A maxBytes <= 0 uses DefaultMaxBytes; maxBackups < 1 uses
// DefaultMaxBackups.
func OpenFile(path string, maxBytes int64, maxBackups int) (*RotatingWriter, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxBackups < 1 {
		maxBackups = DefaultMaxBackups
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return &RotatingWriter{
		path:       path,
		maxBytes:   maxBytes,
		maxBackups: maxBackups,
		file:       file,
		size:       info.Size(),
	}, nil
}

// Write appends p, rotating first when the addition would exceed the limit.
func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return 0, errors.New("logging: log file is closed")
	}
	if w.maxBytes > 0 && w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

// rotate shifts backups and reopens the live file. The caller holds mu.
func (w *RotatingWriter) rotate() error {
	if err := w.file.Close(); err != nil {
		return err
	}
	w.file = nil

	// Drop the oldest backup, then shift .(n-1) -> .n down to .1 -> .2.
	for i := w.maxBackups; i >= 1; i-- {
		backup := fmt.Sprintf("%s.%d", w.path, i)
		if i == w.maxBackups {
			if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if _, err := os.Stat(backup); err == nil {
			if err := os.Rename(backup, fmt.Sprintf("%s.%d", w.path, i+1)); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	if err := os.Rename(w.path, w.path+".1"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	w.file = file
	w.size = 0
	return nil
}

// Close closes the live file. It is safe to call once at shutdown.
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}
