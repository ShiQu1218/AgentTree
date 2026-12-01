package session

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

func TestPTYHelper(t *testing.T) {
	if os.Getenv("AGENTTREE_PTY_HELPER") == "final" {
		fmt.Println("FINAL:agent completed")
		os.Exit(7)
	}
	if os.Getenv("AGENTTREE_PTY_HELPER") == "child" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if os.Getenv("AGENTTREE_PTY_HELPER") != "1" {
		return
	}
	fmt.Println("READY")
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		switch line := scan.Text(); line {
		case "exit":
			os.Exit(7)
		case "size":
			cols, rows := consoleSize()
			fmt.Printf("SIZE:%dx%d\n", cols, rows)
		case "tree":
			exe, _ := os.Executable()
			c := exec.Command(exe, "-test.run=TestPTYHelper")
			c.Env = append(os.Environ(), "AGENTTREE_PTY_HELPER=child")
			proc.HideWindow(c)
			if err := c.Start(); err != nil {
				panic(err)
			}
			fmt.Printf("CHILD:%d\n", c.Process.Pid)
		default:
			fmt.Println("ECHO:" + line)
		}
	}
	os.Exit(0)
}

func helperSpec(t *testing.T) Spec {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Spec{Command: []string{exe, "-test.run=TestPTYHelper"}, Env: append(os.Environ(), "AGENTTREE_PTY_HELPER=1"), Cols: 80, Rows: 25}
}

func await(t *testing.T, c *Client, want string) string {
	t.Helper()
	var text strings.Builder
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case e, ok := <-c.Events:
			if !ok {
				t.Fatalf("closed waiting for %q: %q", want, text.String())
			}
			text.Write(e.Data)
			if strings.Contains(text.String(), want) {
				return text.String()
			}
		case <-timer.C:
			t.Fatalf("waiting for %q: %q", want, text.String())
		}
	}
}

func TestSessionLifecycle(t *testing.T) {
	m := New(context.Background())
	t.Cleanup(m.Shutdown)
	s := helperSpec(t)
	if err := m.Open("a", s); err != nil {
		t.Fatal(err)
	}
	a, err := m.Attach("a")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	await(t, a, "READY")
	if err := m.Open("a", s); err != nil {
		t.Fatal(err)
	}
	b, err := m.Attach("a")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	await(t, b, "READY")
	if _, err := a.Write([]byte("台灣Ａ\r\n")); err != nil {
		t.Fatal(err)
	}
	await(t, a, "ECHO:台灣Ａ")
	await(t, b, "ECHO:台灣Ａ")
	if err := b.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	a.Write([]byte("size\r\n"))
	await(t, a, "SIZE:100x30")
	info, ok := m.Info("a")
	if !ok || !info.Running || info.Cols != 100 || info.Rows != 30 {
		t.Fatalf("info: %+v", info)
	}
	a.Write([]byte("exit\r\n"))
	deadline := time.After(10 * time.Second)
	for {
		select {
		case e := <-a.Events:
			if e.Exit != nil {
				if *e.Exit != 7 {
					t.Fatalf("exit: %d", *e.Exit)
				}
				goto exited
			}
		case <-deadline:
			t.Fatal("missing exit")
		}
	}
exited:
	replay, err := m.Attach("a")
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Close()
	await(t, replay, "ECHO:台灣Ａ")
	info, _ = m.Info("a")
	if info.Running || info.ExitCode == nil || *info.ExitCode != 7 {
		t.Fatalf("info: %+v", info)
	}
	if err := m.Open("a", s); err != nil {
		t.Fatal(err)
	}
	if err := m.Close("a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Info("a"); ok {
		t.Fatal("closed session retained")
	}
}

func TestBoundsAndSlowClient(t *testing.T) {
	m := New(context.Background())
	t.Cleanup(m.Shutdown)
	for _, s := range []Spec{{}, {Command: []string{"x"}, Cols: 0, Rows: 2}, {Command: []string{"x"}, Cols: 80, Rows: 1001}} {
		if m.Open("invalid", s) == nil {
			t.Fatal("invalid spec accepted")
		}
	}
	if _, err := m.Attach("missing"); err == nil {
		t.Fatal("missing session accepted")
	}
	s := &terminal{clients: map[*Client]struct{}{}, info: Info{Running: true}}
	c := s.attach()
	s.publish([]byte(strings.Repeat("x", scrollbackLimit+100)))
	for i := 0; i < clientQueue+1; i++ {
		s.publish([]byte("z"))
	}
	select {
	case <-c.Dropped:
	default:
		t.Fatal("slow client not dropped")
	}
	if len(s.scrollback) != scrollbackLimit {
		t.Fatal("scrollback not bounded")
	}
	replay := s.attach()
	if e := <-replay.Events; len(e.Data) != scrollbackLimit || !strings.HasSuffix(string(e.Data), "zz") {
		t.Fatal("not the latest scrollback")
	}
	replay.Close()
}

func TestCloseAndShutdownKillTree(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		t.Run(strconv.FormatBool(shutdown), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m := New(ctx)
			defer m.Shutdown()
			if err := m.Open("tree", helperSpec(t)); err != nil {
				t.Fatal(err)
			}
			c, _ := m.Attach("tree")
			await(t, c, "READY")
			c.Write([]byte("tree\r\n"))
			out := await(t, c, "CHILD:")
			start := strings.Index(out, "CHILD:") + len("CHILD:")
			rest := strings.Fields(out[start:])
			pid, err := strconv.Atoi(rest[0])
			if err != nil {
				t.Fatal(err)
			}
			if shutdown {
				cancel()
			} else if err := m.Close("tree"); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for processAlive(pid) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if processAlive(pid) {
				t.Fatalf("child %d survived", pid)
			}
		})
	}
}

func TestUnreadInputDoesNotBlockClientsOrShutdown(t *testing.T) {
	m := New(context.Background())
	defer m.Shutdown()
	s := helperSpec(t)
	s.Env = append(s.Env, "AGENTTREE_PTY_HELPER=child")
	if err := m.Open("blocked", s); err != nil {
		t.Fatal(err)
	}
	c, _ := m.Attach("blocked")
	other, _ := m.Attach("blocked")
	defer other.Close()
	saturated := false
	for i := 0; i < 1000; i++ {
		if _, err := c.Write(make([]byte, maxInputBytes)); err != nil {
			saturated = true
			break
		}
	}
	if !saturated {
		t.Fatal("input queue was not bounded")
	}
	c.Close()
	if err := other.Resize(90, 30); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- m.Close("blocked") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("unread input blocked session close")
	}
}

func TestResizeRacesCloseAndExit(t *testing.T) {
	for _, exit := range []bool{false, true} {
		t.Run(strconv.FormatBool(exit), func(t *testing.T) {
			m := New(context.Background())
			defer m.Shutdown()
			if err := m.Open("race", helperSpec(t)); err != nil {
				t.Fatal(err)
			}
			c, err := m.Attach("race")
			if err != nil {
				t.Fatal(err)
			}
			await(t, c, "READY")
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					default:
					}
					_ = c.Resize(80+i%20, 25)
				}
			}()
			if exit {
				c.Write([]byte("exit\r\n"))
				m.mu.Lock()
				term := m.sessions["race"]
				m.mu.Unlock()
				<-term.finished
			} else if err := m.Close("race"); err != nil {
				t.Fatal(err)
			}
			close(stop)
			<-done
			if err := c.Resize(90, 30); err == nil {
				t.Fatal("resize succeeded after the console was released")
			}
		})
	}
}

func TestOpenAdvancesGeneration(t *testing.T) {
	m := New(context.Background())
	defer m.Shutdown()
	s := helperSpec(t)
	if err := m.Open("gen", s); err != nil {
		t.Fatal(err)
	}
	first, _ := m.Info("gen")
	if err := m.Open("gen", s); err != nil {
		t.Fatal(err)
	}
	if same, _ := m.Info("gen"); same.Generation != first.Generation {
		t.Fatalf("idempotent open changed generation: %d -> %d", first.Generation, same.Generation)
	}
	c, _ := m.Attach("gen")
	await(t, c, "READY")
	c.Write([]byte("exit\r\n"))
	m.mu.Lock()
	term := m.sessions["gen"]
	m.mu.Unlock()
	<-term.finished
	if err := m.Open("gen", s); err != nil {
		t.Fatal(err)
	}
	if next, _ := m.Info("gen"); next.Generation <= first.Generation {
		t.Fatalf("restart did not advance generation: %d -> %d", first.Generation, next.Generation)
	}
}
