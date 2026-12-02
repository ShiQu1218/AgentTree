package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/ShiQu1218/AgentTree/internal/daemon"
	"github.com/ShiQu1218/AgentTree/internal/install"
)

// uacFlag marks the copy of "agenttree elevate" or "unelevate" that a UAC prompt started.
// It has no console, so its errors go to the log instead.
const uacFlag = "--uac"

type elevationOps struct {
	elevated        func() bool
	canElevate      func() error
	enable          func() error
	disable         func() error
	runAsAdmin      func(args ...string) error
	installed       func() (string, error)
	startStandard   func(exe string) error
	startUnelevated func(exe string) error
	out             io.Writer
}

func defaultElevationOps() elevationOps {
	return elevationOps{
		elevated:   install.ProcessElevated,
		canElevate: install.CanElevate,
		enable:     install.EnableElevatedMode,
		disable:    install.DisableElevatedMode,
		runAsAdmin: func(args ...string) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			return install.RunAsAdmin(exe, args...)
		},
		installed:       install.Target,
		startStandard:   install.StartDetached,
		startUnelevated: install.StartUnelevated,
		out:             os.Stdout,
	}
}

// setElevatedMode turns elevated mode on or off. Without administrator rights it repeats
// itself behind a UAC prompt; the standard daemon is then started from this unelevated
// process so it does not inherit administrator rights.
func setElevatedMode(on bool, ops elevationOps) error {
	command := "unelevate"
	if on {
		command = "elevate"
	}
	if ops.elevated() {
		if on {
			if err := ops.enable(); err != nil {
				return err
			}
			fmt.Fprintln(ops.out, "Elevated mode is on: AgentTree runs with administrator rights and starts that way at sign-in.")
			return nil
		}
		if err := ops.disable(); err != nil {
			return err
		}
		exe, err := ops.installed()
		if err != nil {
			return err
		}
		fmt.Fprintln(ops.out, "Elevated mode is off: AgentTree starts without administrator rights at sign-in.")
		return ops.startUnelevated(exe)
	}
	if err := ops.canElevate(); err != nil {
		return err
	}
	fmt.Fprintln(ops.out, "Approve the administrator prompt to continue.")
	if err := ops.runAsAdmin(command, uacFlag); err != nil {
		dir, _ := daemon.DefaultDataDir()
		return fmt.Errorf("%w; see %s", err, filepath.Join(dir, logFile))
	}
	if on {
		fmt.Fprintln(ops.out, "Elevated mode is on: AgentTree runs with administrator rights and starts that way at sign-in.")
		fmt.Fprintln(ops.out, "Remote control now reaches elevated windows such as Task Manager.")
		return nil
	}
	exe, err := ops.installed()
	if err != nil {
		return err
	}
	if err := ops.startStandard(exe); err != nil {
		return err
	}
	fmt.Fprintln(ops.out, "Elevated mode is off: AgentTree runs without administrator rights again.")
	return nil
}

// runElevationCommand runs "agenttree elevate|unelevate [--uac]".
func runElevationCommand(on bool, args []string) error {
	if len(args) > 1 || (len(args) == 1 && args[0] != uacFlag) {
		return fmt.Errorf("unexpected arguments %q", args)
	}
	ops := defaultElevationOps()
	if len(args) == 0 {
		return setElevatedMode(on, ops)
	}
	// The UAC copy only does the privileged half; the copy that asked starts the daemon.
	ops.out = io.Discard
	var err error
	if on {
		err = ops.enable()
	} else {
		err = ops.disable()
	}
	if err != nil {
		logElevationError(err)
	}
	return err
}

func logElevationError(err error) {
	dir, dirErr := daemon.DefaultDataDir()
	if dirErr != nil {
		return
	}
	f, openErr := openLog(filepath.Join(dir, logFile))
	if openErr != nil {
		return
	}
	defer f.Close()
	log.New(f, "", log.LstdFlags).Printf("elevated mode: %v", err)
}

// requestElevation is the canvas's administrator-mode switch: a detached "agenttree elevate"
// or "unelevate" asks for UAC on this computer and restarts the daemon, so this returns at once.
func requestElevation(on bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	command := "unelevate"
	if on {
		command = "elevate"
	}
	return install.SpawnDetached(exe, command)
}

// uninstallElevated removes the elevated task through UAC before a standard uninstall,
// which cannot end an elevated daemon or delete its task by itself.
func uninstallElevated(ops elevationOps) error {
	if ops.elevated() {
		return nil // Uninstall itself can remove the task and end the daemon
	}
	fmt.Fprintln(ops.out, "Elevated mode is on; approve the administrator prompt to remove it.")
	if err := ops.runAsAdmin("unelevate", uacFlag); err != nil {
		return fmt.Errorf("turn off elevated mode before uninstalling: %w", err)
	}
	return nil
}
