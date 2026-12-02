// Command agenttree runs the AgentTree daemon and manages its installation.
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/cloudflare"
	"github.com/ShiQu1218/AgentTree/internal/daemon"
	"github.com/ShiQu1218/AgentTree/internal/install"
	"github.com/ShiQu1218/AgentTree/internal/proc"
	"github.com/ShiQu1218/AgentTree/internal/tailnet"
	"github.com/ShiQu1218/AgentTree/internal/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const (
	logFile     = "agenttree.log"
	maxLogBytes = 10 << 20
	startWait   = 10 * time.Second
)

const usage = `AgentTree wires your computers, engines and agents together on one canvas.

Usage:
  agenttree            install or start in the background, and open the canvas
  agenttree install    install for this user, start at sign-in, open the canvas
  agenttree update     download, verify and install the latest release
  agenttree uninstall  stop and remove it (your settings are kept)
  agenttree open       open the canvas in your browser (starts if needed)
  agenttree run        run in this terminal
  agenttree start      run in the background
  agenttree stop       stop the background service
  agenttree restart    restart the background service
  agenttree elevate    Windows: run with administrator rights so remote control
                       reaches elevated windows such as Task Manager (asks for UAC)
  agenttree unelevate  Windows: run without administrator rights again (the default)
  agenttree version    print the version
`

func main() {
	if err := dispatch(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "agenttree:", err)
		os.Exit(1)
	}
}

func dispatch(args []string) error {
	if len(args) == 0 {
		return quickLaunch()
	}
	switch args[0] {
	case "elevate":
		return runElevationCommand(true, args[1:])
	case "unelevate":
		return runElevationCommand(false, args[1:])
	case "install":
		if len(args) == 2 && args[1] == uacFlag {
			return runUACInstall()
		}
	}
	if len(args) != 1 {
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("expected one command")
	}
	switch args[0] {
	case "run":
		return runDaemon()
	case "open":
		return openCanvas()
	case "start":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return install.StartDetached(exe)
	case "stop":
		if err := stopSelf(); err != nil {
			return err
		}
		fmt.Println("AgentTree is stopped.")
		return nil
	case "restart":
		return restartSelf()
	case "install":
		return installSelf()
	case "update":
		return updateSelf()
	case "uninstall":
		if install.ElevatedModeEnabled() {
			if err := uninstallElevated(defaultElevationOps()); err != nil {
				return err
			}
		}
		if err := install.Uninstall(); err != nil {
			return err
		}
		fmt.Println("AgentTree is removed. Your settings are kept in the data folder.")
		return nil
	case "version":
		fmt.Println(version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprint(os.Stdout, usage)
		return nil
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

type launchOps struct {
	serving        func() bool
	isInstalled    func() bool
	installedNewer func() bool
	install        func() error
	startAndOpen   func() error
	open           func() error
}

func quickLaunch() error {
	return runQuickLaunch(launchOps{
		serving:        isServingNow,
		isInstalled:    install.IsCurrentInstalled,
		installedNewer: installedIsNewer,
		install:        installSelf,
		startAndOpen:   startAndOpen,
		open:           openCanvas,
	})
}

func runQuickLaunch(ops launchOps) error {
	if !ops.isInstalled() {
		if ops.installedNewer == nil || !ops.installedNewer() {
			return ops.install()
		}
		fmt.Println("A newer AgentTree is already installed; opening it instead of replacing it.")
	}
	if ops.serving() {
		return ops.open()
	}
	return ops.startAndOpen()
}

// installedIsNewer reports whether the installed copy is a newer release than this binary,
// so double-clicking an old download does not downgrade it.
func installedIsNewer() bool {
	exe, err := install.Target()
	if err != nil || !install.IsInstalled() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "version")
	proc.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return newerVersion(strings.TrimSpace(string(out)), version)
}

// newerVersion reports a > b for "vX.Y.Z" versions; unparsable ones such as "dev" never compare newer.
func newerVersion(a, b string) bool {
	pa, okA := parseVersion(a)
	pb, okB := parseVersion(b)
	if !okA || !okB {
		return false
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var parsed [3]int
	parts := strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3)
	if len(parts) != 3 {
		return parsed, false
	}
	for i, part := range parts {
		part, _, _ = strings.Cut(part, "-")
		n, err := strconv.Atoi(part)
		if err != nil {
			return parsed, false
		}
		parsed[i] = n
	}
	return parsed, true
}

type stopOps struct {
	signalTray func() bool
	isRunning  func() bool
	stopForce  func() error
	waitStep   time.Duration
}

func stopSelf() error {
	return runStop(stopOps{
		signalTray: signalTrayClose,
		isRunning: func() bool {
			dir, err := daemon.DefaultDataDir()
			return err == nil && daemon.CheckRunning(dir) == nil
		},
		stopForce: install.Stop,
		waitStep:  100 * time.Millisecond,
	})
}

func runStop(ops stopOps) error {
	if ops.signalTray != nil && ops.signalTray() {
		deadline := time.Now().Add(2 * time.Second)
		for ops.isRunning != nil && ops.isRunning() && time.Now().Before(deadline) {
			time.Sleep(ops.waitStep)
		}
	}
	if ops.stopForce != nil {
		return ops.stopForce()
	}
	return nil
}

func restartSelf() error {
	if err := stopSelf(); err != nil {
		return err
	}
	exe, err := install.Target()
	if err != nil || !install.IsInstalled() {
		exe, err = os.Executable()
		if err != nil {
			return err
		}
	}
	return install.StartDetached(exe)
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
	stopTray := startTray(stop)
	defer stopTray()
	p := &providers{}
	defer func() {
		if p.host != nil {
			_ = p.host.Close()
		}
	}()
	return daemon.Run(ctx, daemon.Options{
		DataDir: dir,
		Source:  tailnet.NewCLI(),
		Web:     web.FS(),
		Version: version,
		Setup:   p.setup,
		Plugins: p.plugins,
		NodeLog: p.nodeLog,
		Ready: func(url string) {
			p.ready(url)
			log.Printf("serving on %s; run \"agenttree open\" to open the canvas", url)
		},
		InstallPlugin:   p.installPlugin,
		UninstallPlugin: p.uninstallPlugin,
		Elevation:       install.ElevationState,
		SetElevation:    requestElevation,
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
	if err := daemon.CheckRunning(dir); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		return "", fmt.Errorf("AgentTree has not run on this computer yet; start it with \"agenttree run\"")
	}
	return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", daemon.DefaultPort, strings.TrimSpace(string(raw))), nil
}

// installSelf installs this binary, waits for the daemon to answer and opens the canvas.
func installSelf() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := tailnet.NewCLI().Status(ctx); err != nil && !cloudflareOnly() {
		fmt.Println("Note: Tailscale is not signed in yet. You can sign in later or continue in local mode from the browser.")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	installed, err := installBinary(exe, defaultElevationOps(), install.Install)
	if err != nil {
		return err
	}
	fmt.Println("Installed to", installed)
	if !waitUntilServing(startWait) {
		dir, _ := daemon.DefaultDataDir()
		return fmt.Errorf("AgentTree was installed but is not answering yet; see %s", filepath.Join(dir, logFile))
	}
	fmt.Println("AgentTree is running and will start when you sign in.")
	return openCanvasDirect()
}

// cloudflareOnly reports that cloudflare.json sets this computer up without Tailscale.
func cloudflareOnly() bool {
	dir, err := daemon.DefaultDataDir()
	if err != nil {
		return false
	}
	cfg, err := cloudflare.Load(dir)
	return err == nil && cfg != nil && cfg.WithoutTailscale
}

func isServingNow() bool {
	url, err := canvasURL()
	if err != nil {
		return false
	}
	client := &http.Client{Timeout: 500 * time.Millisecond}
	res, err := client.Get(url)
	if err != nil {
		return false
	}
	res.Body.Close()
	return true
}

func waitUntilServing(limit time.Duration) bool {
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if url, err := canvasURL(); err == nil {
			// Any answer from the token exchange means the daemon is up.
			if res, err := client.Get(url); err == nil {
				res.Body.Close()
				return true
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

func startAndOpen() error {
	exe, err := install.Target()
	if err != nil || !install.IsInstalled() {
		exe, err = os.Executable()
		if err != nil {
			return err
		}
	}
	if err := install.StartDetached(exe); err != nil {
		return err
	}
	if !waitUntilServing(startWait) {
		dir, _ := daemon.DefaultDataDir()
		return fmt.Errorf("AgentTree was started but is not answering yet; see %s", filepath.Join(dir, logFile))
	}
	return openCanvasDirect()
}

func openCanvas() error {
	if _, err := canvasURL(); err != nil {
		fmt.Println("Starting AgentTree...")
		return startAndOpen()
	}
	return openCanvasDirect()
}

func openCanvasDirect() error {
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
	return launchBrowser(cmd, url, os.Stdout)
}

func launchBrowser(cmd *exec.Cmd, url string, out io.Writer) error {
	proc.HideWindow(cmd)
	if err := cmd.Run(); err != nil {
		// A headless machine has no browser; the address is still useful over SSH forwarding.
		fmt.Fprintln(out, "Open this address in a browser on this computer:")
		fmt.Fprintln(out, url)
		return nil
	}
	return nil
}
