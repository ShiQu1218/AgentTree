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
		// On failure the line still goes to the old file; the next write tries again.
		_ = l.startOver()
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

// startOver opens the emptied file before closing the old handle, so a failure keeps the old one.
// Truncating the old handle is not an option: on Windows an append-only handle cannot truncate.
func (l *logWriter) startOver() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("start log over: %w", err)
	}
	_ = l.f.Close()
	l.f, l.size = f, 0
	return nil
}

func (l *logWriter) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}
