package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readLog(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func writeLog(t *testing.T, l *logWriter, s string) {
	t.Helper()
	if _, err := l.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
}

func TestLogStartsOverWhileRunning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agenttree.log")
	l, err := openLogLimit(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	writeLog(t, l, strings.Repeat("a", 60))
	writeLog(t, l, strings.Repeat("b", 60))

	if got := readLog(t, path); got != strings.Repeat("b", 60) {
		t.Fatalf("log = %q, want only the line that crossed the limit", got)
	}
	writeLog(t, l, "c")
	if got := readLog(t, path); got != strings.Repeat("b", 60)+"c" {
		t.Fatalf("log = %q, want appends after the restart", got)
	}
}

func TestLogKeepsEarlierRunsUnderTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agenttree.log")
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := openLogLimit(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	writeLog(t, l, "new\n")
	l.Close()

	if got := readLog(t, path); got != "old\nnew\n" {
		t.Fatalf("log = %q, want the earlier run kept", got)
	}
}

func TestLogCountsWhatAnEarlierRunLeft(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agenttree.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 90)), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := openLogLimit(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	writeLog(t, l, strings.Repeat("y", 20))
	if got := readLog(t, path); got != strings.Repeat("y", 20) {
		t.Fatalf("log = %q, want it started over", got)
	}
}

// The elevated helper appends its own line through a second handle; once the daemon's log
// has started over, both must still write at the end of the file.
func TestLogAppendsAfterAnotherWriterOnceStartedOver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agenttree.log")
	l, err := openLogLimit(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	writeLog(t, l, strings.Repeat("a", 60))
	writeLog(t, l, strings.Repeat("b", 60))

	other, err := openLog(path)
	if err != nil {
		t.Fatal(err)
	}
	writeLog(t, other, "elevated\n")
	other.Close()
	writeLog(t, l, "c")

	if got, want := readLog(t, path), strings.Repeat("b", 60)+"elevated\nc"; got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
}
