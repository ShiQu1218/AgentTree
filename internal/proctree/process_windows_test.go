package proctree

import (
	"bytes"
	"context"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWithoutConsole(t *testing.T) {
	if os.Getenv("AGENTTREE_CONSOLE_HELPER") == "1" {
		if hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call(); hwnd != 0 {
			t.Fatal("background child has a console window")
		}
		return
	}
	var output bytes.Buffer
	p, err := Start(context.Background(), Spec{Command: []string{os.Args[0], "-test.run=^TestWithoutConsole$"}, Env: []string{"AGENTTREE_CONSOLE_HELPER=1"}, Stdout: &output, Stderr: &output})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop(0)
	if err := p.Wait(); err != nil {
		t.Fatalf("child: %v %s", err, output.String())
	}
}
