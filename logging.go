package main

import (
	"os"
	"path/filepath"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// logger is the process-wide zap logger. It is a no-op until initLogging runs
// (main does that first thing), so tests and helpers can log without nil
// checks. The app writes a human-readable console-encoded log to a file:
// chat sends and completions, backend switches, every tool call and result
// (the same events the debug panel's Tool audit section shows), and errors.
var logger = zap.NewNop()

// logPath is the sink initLogging chose: a file path, or "stderr".
var logPath string

// logMaxBytes rotates mochi.log to mochi.log.1 at start-up once it grows past
// 5 MB, so the log stays small without a rotation dependency.
const logMaxBytes = 5 << 20

// defaultLogPath is where the app writes its log when -log is not given:
// <user cache dir>/mochi/logs/mochi.log (on Windows
// %LOCALAPPDATA%\mochi\logs\mochi.log).
func defaultLogPath() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "mochi", "logs", "mochi.log")
}

func newLogEncoder() zapcore.Encoder {
	encCfg := zap.NewProductionEncoderConfig()
	encCfg.TimeKey = "ts"
	encCfg.EncodeTime = zapcore.ISO8601TimeEncoder
	encCfg.EncodeLevel = zapcore.CapitalLevelEncoder
	encCfg.EncodeDuration = zapcore.StringDurationEncoder
	return zapcore.NewConsoleEncoder(encCfg)
}

func newStderrLogger() *zap.Logger {
	ws := zapcore.Lock(os.Stderr)
	core := zapcore.NewCore(newLogEncoder(), ws, zapcore.InfoLevel)
	return zap.New(core, zap.AddCaller())
}

// initLogging opens the log sink and installs the zap logger. path "-" or
// "stderr" logs to stderr only; an empty path uses defaultLogPath. The
// returned function flushes the logger and restores the previous one.
func initLogging(path string) (func(), error) {
	var ws zapcore.WriteSyncer
	var f *os.File // owned file sink, closed by the cleanup
	if path == "-" || path == "stderr" {
		ws = zapcore.Lock(os.Stderr)
		logPath = "stderr"
	} else {
		if path == "" {
			path = defaultLogPath()
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		rotateLog(path)
		var err error
		f, err = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, err
		}
		ws = zapcore.Lock(zapcore.AddSync(f))
		logPath = path
	}
	core := zapcore.NewCore(newLogEncoder(), ws, zapcore.InfoLevel)
	l := zap.New(core, zap.AddCaller(), zap.ErrorOutput(ws))
	old := logger
	logger = l
	return func() {
		logger = old
		_ = l.Sync()
		if f != nil {
			_ = f.Close()
		}
	}, nil
}

// rotateLog renames an oversized log to <path>.1.
func rotateLog(path string) {
	info, err := os.Stat(path)
	if err != nil || info.Size() < logMaxBytes {
		return
	}
	_ = os.Remove(path + ".1")
	_ = os.Rename(path, path+".1")
}
