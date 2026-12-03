package main

import (
	"fmt"
	"os"
	"sync"
)

// logWriter appends to the log file and starts it over whenever a write would take it past
// its limit, so a daemon that runs for weeks cannot fill a small disk.
type logWriter struct {
	mu    sync.Mutex
	path  string
	limit int64
	f     *os.File
	size  int64
}

func openLog(path string) (*logWriter, error) {
	return openLogLimit(path, maxLogBytes)
}

func openLogLimit(path string, limit int64) (*logWriter, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("open log: %w", err)
	}
	return &logWriter{path: path, limit: limit, f: f, size: info.Size()}, nil
}

func (l *logWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > 0 && l.size+int64(len(p)) > l.limit {
		// On failure the line is still appended; the next write tries again.
		_ = l.startOver()
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

// startOver empties the file through its path and keeps the append-only handle, so this
// process and the elevated helper, which appends through its own handle, both keep writing at
// the end. Reopening with O_TRUNC is not an option: on Windows that handle ignores O_APPEND.
func (l *logWriter) startOver() error {
	if err := os.Truncate(l.path, 0); err != nil {
		return fmt.Errorf("start log over: %w", err)
	}
	l.size = 0
	return nil
}

func (l *logWriter) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}
