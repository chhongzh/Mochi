package main

import (
	"os"
	"path/filepath"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// logger is the process-wide zap logger. It is a no-op until initLogging runs
// (main does that first thing), so tests and helpers can log without nil
// checks.
var logger = zap.NewNop()

// logPath is the sink initLogging chose: a file path, or "stderr".
var logPath string

// logMaxBytes rotates mochi.log to mochi.log.1 at start-up once it grows past
// 5 MB, so the log stays small without a rotation dependency.
const logMaxBytes = 5 << 20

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

// initLogging installs the zap logger. Empty, "-" and "stderr" log to stderr;
// an explicit path logs to that file and rotates it at start-up. If the file
// cannot be opened, the logger falls back to stderr, logPath reports "stderr",
// and the error is returned. The returned function flushes the logger and
// restores the previous one.
func initLogging(path string) (func(), error) {
	stderr := zapcore.Lock(os.Stderr)
	ws := stderr
	var f *os.File
	var fileErr error
	logPath = "stderr"
	if path != "" && path != "-" && path != "stderr" {
		fileErr = os.MkdirAll(filepath.Dir(path), 0o755)
		if fileErr == nil {
			rotateLog(path)
			f, fileErr = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		}
		if fileErr != nil {
			f = nil
		} else {
			ws = zapcore.Lock(zapcore.AddSync(f))
			logPath = path
		}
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
	}, fileErr
}

func rotateLog(path string) {
	info, err := os.Stat(path)
	if err != nil || info.Size() < logMaxBytes {
		return
	}
	_ = os.Remove(path + ".1")
	_ = os.Rename(path, path+".1")
}
