package proctree

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestExitHelper(t *testing.T) {
	if os.Getenv("AGENTTREE_EXIT_HELPER") != "1" {
		return
	}
	time.Sleep(100 * time.Millisecond)
	os.Exit(0)
}

func TestStopReturnsWhenProcessExits(t *testing.T) {
	p, err := Start(context.Background(), Spec{Command: []string{os.Args[0], "-test.run=^TestExitHelper$"}, Env: []string{"AGENTTREE_EXIT_HELPER=1"}})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_ = p.Stop(5 * time.Second)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("Stop waited %s after the process exited", elapsed)
	}
}
