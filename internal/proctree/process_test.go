package proctree

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

func TestHelper(t *testing.T) {
	if os.Getenv("AGENTTREE_PROCESS_HELPER") != "1" {
		return
	}
	if os.Getenv("AGENTTREE_GRANDCHILD") == "1" {
		for {
			_ = os.WriteFile(os.Getenv("AGENTTREE_HEARTBEAT"), []byte(time.Now().String()), 0600)
			time.Sleep(20 * time.Millisecond)
		}
	}
	p, err := Start(context.Background(), Spec{Command: []string{os.Args[0], "-test.run=^TestHelper$"}, Env: []string{"AGENTTREE_GRANDCHILD=1"}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	_ = p.Wait()
	os.Exit(0)
}

func TestOwnerHelper(t *testing.T) {
	if os.Getenv("AGENTTREE_OWNER_HELPER") != "1" {
		return
	}
	p, err := Start(context.Background(), Spec{Command: []string{os.Args[0], "-test.run=^TestHelper$"}, Env: []string{"AGENTTREE_PROCESS_HELPER=1"}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	_ = p.Wait()
	os.Exit(0)
}

func TestOwnerDeath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "heartbeat")
	cmd := exec.Command(os.Args[0], "-test.run=^TestOwnerHelper$")
	cmd.Env = append(os.Environ(), "AGENTTREE_OWNER_HELPER=1", "AGENTTREE_HEARTBEAT="+path)
	proc.HideWindow(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("grandchild did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	time.Sleep(200 * time.Millisecond)
	first, _ := os.ReadFile(path)
	time.Sleep(200 * time.Millisecond)
	last, _ := os.ReadFile(path)
	if string(first) != string(last) {
		t.Fatal("grandchild survived owner death")
	}
}

func TestTree(t *testing.T) {
	for _, cancelContext := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelContext), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			path := filepath.Join(t.TempDir(), "heartbeat")
			p, err := Start(ctx, Spec{Command: []string{os.Args[0], "-test.run=^TestHelper$"}, Env: []string{"AGENTTREE_PROCESS_HELPER=1", "AGENTTREE_HEARTBEAT=" + path}})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Stop(0)
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err := os.Stat(path); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("grandchild did not start")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if cancelContext {
				cancel()
			} else if err := p.Stop(30 * time.Millisecond); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { _ = p.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("tree survived stop")
			}
			if err := p.Stop(0); err != nil {
				t.Fatal(err)
			}
			first, _ := os.ReadFile(path)
			time.Sleep(150 * time.Millisecond)
			last, _ := os.ReadFile(path)
			if string(first) != string(last) {
				t.Fatal("grandchild survived")
			}
		})
	}
}

func TestMissing(t *testing.T) {
	_, err := Start(context.Background(), Spec{Command: []string{"agenttree-missing-program"}})
	if err == nil || !strings.Contains(err.Error(), "agenttree-missing-program") {
		t.Fatalf("error = %v", err)
	}
}
