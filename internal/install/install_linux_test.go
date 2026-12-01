package install

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDesktopFile(t *testing.T) {
	entry := desktopFile("/home/user name/.local/bin/agenttree")
	for _, want := range []string{
		"[Desktop Entry]",
		"Name=AgentTree",
		`Exec="/home/user name/.local/bin/agenttree" open`,
		"Terminal=false",
	} {
		if !strings.Contains(entry, want) {
			t.Errorf("desktop file missing %q:\n%s", want, entry)
		}
	}
}

func TestDesktopFileEscapesSpecialCharacters(t *testing.T) {
	entry := desktopFile(`/home/a$b/x"y/agenttree`)
	if want := `Exec="/home/a\\$b/x\\"y/agenttree" open`; !strings.Contains(entry, want) {
		t.Errorf("desktop file missing %s:\n%s", want, entry)
	}
}

type fakeDaemon struct {
	ignoreTerm bool
	signals    []syscall.Signal
	running    bool
}

func (f *fakeDaemon) SendSignal(s syscall.Signal) error {
	f.signals = append(f.signals, s)
	if s == syscall.SIGKILL || !f.ignoreTerm {
		f.running = false
	}
	return nil
}
func (f *fakeDaemon) IsRunning() (bool, error) { return f.running, nil }

func TestStopDaemonsTerminatesThenKills(t *testing.T) {
	polite := &fakeDaemon{running: true}
	stubborn := &fakeDaemon{running: true, ignoreTerm: true}
	stopDaemons([]daemonProcess{polite, stubborn}, 100*time.Millisecond)
	if len(polite.signals) != 1 || polite.signals[0] != syscall.SIGTERM {
		t.Fatalf("polite daemon signals = %v", polite.signals)
	}
	if len(stubborn.signals) != 2 || stubborn.signals[1] != syscall.SIGKILL || stubborn.running {
		t.Fatalf("stubborn daemon signals = %v", stubborn.signals)
	}
}

func TestStopRunningStopsDetachedDaemons(t *testing.T) {
	daemon := &fakeDaemon{running: true}
	original := findDaemons
	findDaemons = func(string) []daemonProcess { return []daemonProcess{daemon} }
	defer func() { findDaemons = original }()
	stopRunning("/home/user/.local/bin/agenttree")
	if daemon.running {
		t.Fatal("detached daemon still running")
	}
}
