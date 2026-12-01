package daemon

import (
	"strings"
	"testing"

	"github.com/ShiQu1218/AgentTree/internal/tailnet"
)

func TestWaitingAdviceSaysWhatToDo(t *testing.T) {
	seen := map[string]bool{}
	for _, cause := range []string{tailnet.CauseNotInstalled, tailnet.CauseStopped, tailnet.CauseSignedOut, tailnet.CauseStarting, ""} {
		en, zh := waitingAdvice(cause)
		if en == "" || zh == "" || seen[en] {
			t.Fatalf("%q: advice %q / %q", cause, en, zh)
		}
		seen[en] = true
	}
	if en, _ := waitingAdvice(tailnet.CauseNotInstalled); !strings.Contains(en, "https://tailscale.com/download") {
		t.Fatalf("not installed advice lacks the download link: %q", en)
	}
}

func TestWaitingPageEscapesTheReason(t *testing.T) {
	page := waitingPage(`<script>alert(1)</script>`, "")
	if strings.Contains(page, "<script>") || !strings.Contains(page, "Continue without Tailscale") {
		t.Fatalf("page = %s", page)
	}
}
