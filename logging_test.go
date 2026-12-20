package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

// TestInitLoggingWritesZapLines checks the zap sink: initLogging opens the
// file, log lines carry level, caller, message and structured fields, and the
// returned cleanup restores the previous (no-op) logger.
func TestInitLoggingWritesZapLines(t *testing.T) {
	prev := logger
	path := filepath.Join(t.TempDir(), "logs", "mochi.log")
	cleanup, err := initLogging(path)
	if err != nil {
		t.Fatalf("initLogging: %v", err)
	}
	if logPath != path {
		t.Errorf("logPath = %q, want %q", logPath, path)
	}
	logger.Info("tool: call", zap.String("tool", "python_execute"), zap.String("args", `{"code":"print(1)"}`))
	logger.Warn("tool: failed", zap.String("tool", "request_get"), zap.Error(os.ErrNotExist))
	cleanup()
	if logger != prev {
		t.Error("cleanup did not restore the previous logger")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 2 {
		t.Fatalf("log lines = %d, want 2:\n%s", len(lines), text)
	}
	for _, want := range []string{"INFO", "logging_test.go:", "tool: call", `"tool": "python_execute"`, `"args": "{\"code\":\"print(1)\"}"`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("info line missing %q: %s", want, lines[0])
		}
	}
	for _, want := range []string{"WARN", "tool: failed", `"tool": "request_get"`, "file does not exist"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("warn line missing %q: %s", want, lines[1])
		}
	}
	// Appending: a second init on the same file keeps the earlier lines.
	cleanup2, err := initLogging(path)
	if err != nil {
		t.Fatal(err)
	}
	logger.Info("mochi: start")
	cleanup2()
	raw, _ = os.ReadFile(path)
	if n := len(strings.Split(strings.TrimSpace(string(raw)), "\n")); n != 3 {
		t.Errorf("lines after reopen = %d, want 3 (append mode):\n%s", n, raw)
	}
}

// TestInitLoggingRotates checks that an oversized log is moved aside to .1 at
// start-up and a fresh file is started.
func TestInitLoggingRotates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mochi.log")
	big := make([]byte, logMaxBytes+1)
	for i := range big {
		big[i] = 'x'
	}
	if err := os.WriteFile(path, big, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".1", []byte("older"), 0o644); err != nil {
		t.Fatal(err)
	}
	cleanup, err := initLogging(path)
	if err != nil {
		t.Fatal(err)
	}
	logger.Info("after rotate")
	cleanup()

	rotated, err := os.Stat(path + ".1")
	if err != nil || rotated.Size() != int64(len(big)) {
		t.Fatalf("rotated file = %v, %v; want the %d-byte log", rotated, err, len(big))
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "after rotate") || strings.Contains(string(raw), "xxxx") {
		t.Errorf("new log = %q, want only the new line", raw)
	}
}

func TestInitLoggingErrors(t *testing.T) {
	// A directory cannot be opened as a log file.
	if _, err := initLogging(t.TempDir()); err == nil {
		t.Error("initLogging on a directory returned nil error")
	}
	if logger == nil {
		t.Error("logger is nil after a failed init")
	}
}

func TestDefaultLogPath(t *testing.T) {
	got := defaultLogPath()
	if !strings.HasSuffix(filepath.ToSlash(got), "/mochi/logs/mochi.log") {
		t.Errorf("defaultLogPath = %q", got)
	}
}
