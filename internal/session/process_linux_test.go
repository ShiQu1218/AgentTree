package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLinuxBackgroundHelper(t *testing.T) {
	mode := os.Getenv("AGENTTREE_LINUX_BACKGROUND")
	if mode == "child" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if mode != "root" && mode != "running" {
		return
	}
	exe, _ := os.Executable()
	c := exec.Command(exe, "-test.run=TestLinuxBackgroundHelper")
	c.Env = append(os.Environ(), "AGENTTREE_LINUX_BACKGROUND=child")
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		panic(err)
	}
	fmt.Printf("CHILD:%d\n", c.Process.Pid)
	if mode == "running" {
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func TestLinuxBackgroundGroupCleanup(t *testing.T) {
	for _, mode := range []string{"root", "running"} {
		t.Run(mode, func(t *testing.T) {
			m := New(context.Background())
			defer m.Shutdown()
			s := helperSpec(t)
			s.Command[1] = "-test.run=TestLinuxBackgroundHelper"
			s.Env = append(s.Env, "AGENTTREE_LINUX_BACKGROUND="+mode)
			if err := m.Open("background", s); err != nil {
				t.Fatal(err)
			}
			c, _ := m.Attach("background")
			defer c.Close()
			var output strings.Builder
			deadline := time.After(10 * time.Second)
			for {
				select {
				case e := <-c.Events:
					output.Write(e.Data)
					if mode == "running" && strings.Contains(output.String(), "CHILD:") {
						goto closeSession
					}
					if e.Exit != nil {
						goto closeSession
					}
				case <-deadline:
					t.Fatal("leader exit did not finish while background job held PTY")
				}
			}
		closeSession:
			if err := m.Close("background"); err != nil {
				t.Fatal(err)
			}
			match := regexp.MustCompile(`CHILD:(\d+)`).FindStringSubmatch(output.String())
			if match == nil {
				t.Fatalf("missing child: %q", output.String())
			}
			pid, _ := strconv.Atoi(match[1])
			until := time.Now().Add(5 * time.Second)
			for processAlive(pid) && time.Now().Before(until) {
				time.Sleep(10 * time.Millisecond)
			}
			if processAlive(pid) {
				t.Fatalf("background job %d survived", pid)
			}
		})
	}
}
