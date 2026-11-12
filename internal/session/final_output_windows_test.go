package session

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestFinalOutputBeforeExit(t *testing.T) {
	m := New(context.Background())
	defer m.Shutdown()
	spec := helperSpec(t)
	spec.Env[len(spec.Env)-1] = "AGENTTREE_PTY_HELPER=final"
	if err := m.Open("final", spec); err != nil {
		t.Fatal(err)
	}
	client, err := m.Attach("final")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var output strings.Builder
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-client.Events:
			output.Write(event.Data)
			if event.Exit != nil {
				if *event.Exit != 7 || !strings.Contains(output.String(), "FINAL:agent completed") {
					t.Fatalf("exit %d before final output: %q", *event.Exit, output.String())
				}
				replay, err := m.Attach("final")
				if err != nil {
					t.Fatal(err)
				}
				defer replay.Close()
				await(t, replay, "FINAL:agent completed")
				return
			}
		case <-timer.C:
			t.Fatal("terminal did not flush and exit")
		}
	}
}
