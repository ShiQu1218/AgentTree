package main

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

func fakeElevationOps(elevated bool, calls *[]string) elevationOps {
	record := func(name string) func() error {
		return func() error { *calls = append(*calls, name); return nil }
	}
	return elevationOps{
		elevated:   func() bool { return elevated },
		canElevate: func() error { return nil },
		enable:     record("enable"),
		disable:    record("disable"),
		runAsAdmin: func(args ...string) error {
			*calls = append(*calls, "uac "+strings.Join(args, " "))
			return nil
		},
		installed:       func() (string, error) { return `C:\AgentTree\agenttree.exe`, nil },
		startStandard:   func(string) error { *calls = append(*calls, "start-standard"); return nil },
		startUnelevated: func(string) error { *calls = append(*calls, "start-unelevated"); return nil },
		out:             io.Discard,
	}
}

func TestSetElevatedMode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		on       bool
		elevated bool
		want     []string
	}{
		{"enable through UAC", true, false, []string{"uac elevate --uac"}},
		{"disable through UAC then start standard daemon here", false, false, []string{"uac unelevate --uac", "start-standard"}},
		{"enable from an administrator terminal", true, true, []string{"enable"}},
		{"disable from an administrator terminal starts the daemon unelevated", false, true, []string{"disable", "start-unelevated"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			if err := setElevatedMode(tc.on, fakeElevationOps(tc.elevated, &calls)); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(calls, tc.want) {
				t.Fatalf("calls = %v, want %v", calls, tc.want)
			}
		})
	}
}

func TestSetElevatedModeRefusesNonAdministratorAccount(t *testing.T) {
	var calls []string
	ops := fakeElevationOps(false, &calls)
	notAdmin := errors.New("not an administrator")
	ops.canElevate = func() error { return notAdmin }
	if err := setElevatedMode(true, ops); !errors.Is(err, notAdmin) {
		t.Fatalf("err = %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("nothing may run for a standard account: %v", calls)
	}
}

func TestSetElevatedModeDeclinedPromptStartsNothing(t *testing.T) {
	var calls []string
	ops := fakeElevationOps(false, &calls)
	ops.runAsAdmin = func(...string) error { return errors.New("declined") }
	if err := setElevatedMode(false, ops); err == nil {
		t.Fatal("expected an error")
	}
	if slices.Contains(calls, "start-standard") {
		t.Fatal("a declined prompt must leave the running daemon alone")
	}
}

func TestUninstallElevatedAsksUACOnlyWithoutRights(t *testing.T) {
	var calls []string
	if err := uninstallElevated(fakeElevationOps(false, &calls)); err != nil || !slices.Equal(calls, []string{"uac unelevate --uac"}) {
		t.Fatalf("calls = %v, err = %v", calls, err)
	}
	calls = nil
	if err := uninstallElevated(fakeElevationOps(true, &calls)); err != nil || len(calls) != 0 {
		t.Fatalf("calls = %v, err = %v", calls, err)
	}
}

func TestElevationCommandRejectsUnknownArguments(t *testing.T) {
	if err := runElevationCommand(true, []string{"--now"}); err == nil {
		t.Fatal("expected an error")
	}
}

func TestInstallBinaryRepeatsBehindUACInElevatedMode(t *testing.T) {
	for _, tc := range []struct {
		name              string
		enabled, elevated bool
		want              []string
	}{
		{"standard mode installs here", false, false, []string{"install"}},
		{"elevated mode from a standard terminal asks for UAC", true, false, []string{"uac install --uac"}},
		{"elevated mode from an administrator terminal installs here", true, true, []string{"install"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			ops := fakeElevationOps(tc.elevated, &calls)
			ops.enabled = func() bool { return tc.enabled }
			plain := func(string) (string, error) {
				calls = append(calls, "install")
				return `C:\AgentTree\agenttree.exe`, nil
			}
			got, err := installBinary(`C:\Downloads\agenttree.exe`, ops, plain)
			if err != nil {
				t.Fatal(err)
			}
			if got != `C:\AgentTree\agenttree.exe` || !slices.Equal(calls, tc.want) {
				t.Fatalf("installed = %q, calls = %v, want %v", got, calls, tc.want)
			}
		})
	}
}

func TestInstallBinaryDeclinedPromptFails(t *testing.T) {
	var calls []string
	ops := fakeElevationOps(false, &calls)
	ops.enabled = func() bool { return true }
	declined := errors.New("the administrator prompt was declined")
	ops.runAsAdmin = func(...string) error { return declined }
	if _, err := installBinary(`C:\Downloads\agenttree.exe`, ops, nil); !errors.Is(err, declined) {
		t.Fatalf("err = %v, want the declined prompt", err)
	}
}

func TestInstallCommandAcceptsOnlyUACFlag(t *testing.T) {
	if err := dispatch([]string{"install", "--bogus"}); err == nil {
		t.Fatal("expected an error")
	}
}
