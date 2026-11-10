// Command agenttree runs the AgentTree daemon and manages its installation.
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/ShiQu1218/AgentTree/internal/daemon"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const (
	logFile     = "agenttree.log"
	maxLogBytes = 10 << 20
)

const usage = `AgentTree wires your computers, engines and agents together on one canvas.

Usage:
  agenttree run        run in this terminal
  agenttree open       open the canvas in your browser
  agenttree version    print the version
`

func main() {
	if err := dispatch(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "agenttree:", err)
		os.Exit(1)
	}
}

func dispatch(args []string) error {
	if len(args) != 1 {
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("expected one command")
	}
	switch args[0] {
	case "run":
		return runDaemon()
	case "open":
		return openCanvas()
	case "version":
		fmt.Println(version)
		return nil
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runDaemon() error {
	dir, err := daemon.DefaultDataDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create data folder: %w", err)
	}
	logs, err := openLog(filepath.Join(dir, logFile))
	if err != nil {
		return err
	}
	defer logs.Close()
	// The file comes first: with no console, writing to stderr fails and must not lose the line.
	log.SetOutput(io.MultiWriter(logs, os.Stderr))
	log.Printf("agenttree %s starting", version)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return daemon.Run(ctx, daemon.Options{
		DataDir: dir,
		Source:  tailnet.NewCLI(),
		Web:     web.FS(),
		Version: version,
		Ready:   func(url string) { log.Printf("serving on %s; run \"agenttree open\" to open the canvas", url) },
	})
}

// openLog appends to the log, starting it over once it grows past the limit.
func openLog(path string) (*os.File, error) {
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if info, err := os.Stat(path); err == nil && info.Size() > maxLogBytes {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log: %w", err)
	}
	return f, nil
}

func canvasURL() (string, error) {
	dir, err := daemon.DefaultDataDir()
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		return "", fmt.Errorf("AgentTree has not run on this computer yet; start it with \"agenttree run\"")
	}
	return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", daemon.DefaultPort, strings.TrimSpace(string(raw))), nil
}

func openCanvas() error {
	url, err := canvasURL()
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	} else {
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		// A headless machine has no browser; the address is still useful over SSH forwarding.
		fmt.Println("Open this address in a browser on this computer:")
		fmt.Println(url)
		return nil
	}
	return nil
}
