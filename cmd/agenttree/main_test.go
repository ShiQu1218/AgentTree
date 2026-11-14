package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestBrowserHelper(t *testing.T) {
	if os.Getenv("AGENTTREE_TEST_BROWSER_EXIT") == "1" {
		os.Exit(1)
	}
}

func TestBrowserFailurePrintsURL(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestBrowserHelper")
	cmd.Env = append(os.Environ(), "AGENTTREE_TEST_BROWSER_EXIT=1")
	var out bytes.Buffer
	url := "http://127.0.0.1:4186/?token=test"
	if err := launchBrowser(cmd, url, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), url) {
		t.Fatalf("missing URL: %q", out.String())
	}
}

func TestDispatchAndQuickLaunch(t *testing.T) {
	if err := dispatch([]string{"help"}); err != nil {
		t.Fatalf("help failed: %v", err)
	}
	if err := dispatch([]string{"version"}); err != nil {
		t.Fatalf("version failed: %v", err)
	}
	if err := dispatch([]string{"a", "b"}); err == nil {
		t.Fatal("expected error for two arguments")
	}
	if err := dispatch([]string{"nonexistent"}); err == nil {
		t.Fatal("expected error for unknown command")
	}

	var action string
	ops := func(serving, installed bool) launchOps {
		action = ""
		return launchOps{
			serving:      func() bool { return serving },
			isInstalled:  func() bool { return installed },
			install:      func() error { action = "install"; return nil },
			startAndOpen: func() error { action = "startAndOpen"; return nil },
			open:         func() error { action = "open"; return nil },
		}
	}
	if err := runQuickLaunch(ops(true, true)); err != nil || action != "open" {
		t.Fatalf("serving: err=%v action=%q", err, action)
	}
	if err := runQuickLaunch(ops(true, false)); err != nil || action != "install" {
		t.Fatalf("newer binary while old serving: err=%v action=%q", err, action)
	}
	if err := runQuickLaunch(ops(false, false)); err != nil || action != "install" {
		t.Fatalf("fresh: err=%v action=%q", err, action)
	}
	if err := runQuickLaunch(ops(false, true)); err != nil || action != "startAndOpen" {
		t.Fatalf("installed stopped: err=%v action=%q", err, action)
	}

	newer := ops(false, false)
	newer.installedNewer = func() bool { return true }
	if err := runQuickLaunch(newer); err != nil || action != "startAndOpen" {
		t.Fatalf("older download must not downgrade: err=%v action=%q", err, action)
	}

	var calls []string
	checks := 0
	err := runStop(stopOps{
		signalTray: func() bool { calls = append(calls, "tray"); return true },
		isRunning:  func() bool { checks++; return checks < 2 },
		stopForce:  func() error { calls = append(calls, "force"); return nil },
		waitStep:   1,
	})
	if err != nil || len(calls) != 2 || calls[0] != "tray" || calls[1] != "force" || checks != 2 {
		t.Fatalf("stop: err=%v calls=%v checks=%d", err, calls, checks)
	}
}

func TestNewerVersion(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"v1.2.0", "v1.1.9", true},
		{"v1.10.0", "v1.9.0", true},
		{"v1.2.0", "v1.2.0", false},
		{"v1.1.0", "v1.2.0", false},
		{"v2.0.0-rc1", "v1.9.9", true},
		{"dev", "v1.0.0", false},
		{"v1.0.0", "dev", false},
	} {
		if got := newerVersion(tc.a, tc.b); got != tc.want {
			t.Errorf("newerVersion(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
