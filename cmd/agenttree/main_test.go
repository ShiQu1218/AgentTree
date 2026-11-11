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
