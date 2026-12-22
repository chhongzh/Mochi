package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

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
	cleanup, err := initLogging(t.TempDir())
	if err == nil {
		t.Error("initLogging on a directory returned nil error")
	}
	if logPath != "stderr" {
		t.Errorf("logPath = %q after failed file open, want \"stderr\"", logPath)
	}
	if logger == nil {
		t.Error("logger is nil after a failed init")
	}
	cleanup()
}

func TestInitLoggingDefaultsToStderr(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origStderr := os.Stderr
	os.Stderr = w
	cleanup, err := initLogging("")
	if err != nil {
		os.Stderr = origStderr
		t.Fatalf("initLogging: %v", err)
	}
	if logPath != "stderr" {
		t.Errorf("logPath = %q, want stderr", logPath)
	}
	logger.Info("terminal line")
	cleanup()
	_ = w.Close()
	os.Stderr = origStderr

	buf := make([]byte, 4096)
	n, err := r.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	if !strings.Contains(string(buf[:n]), "terminal line") {
		t.Errorf("stderr missing the log line: %q", buf[:n])
	}
}
