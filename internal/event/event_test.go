package event

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

func TestWriteRead(t *testing.T) {
	var buf bytes.Buffer
	first := New("node", map[string]string{"id": "a"})
	second := New("node.deleted", map[string]string{"id": "b"})
	second.Machine = "nB"
	for _, step := range []func() error{
		func() error { return Write(&buf, first) },
		func() error { return WritePing(&buf) },
		func() error { return Write(&buf, second) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.HasPrefix(buf.String(), "event: node\ndata: {") || !strings.Contains(buf.String(), ": ping\n\n") {
		t.Fatalf("wire format = %q", buf.String())
	}
	var got []Event
	err := Read(&buf, time.Second, func(e Event) { got = append(got, e) })
	if err != io.EOF {
		t.Fatalf("err = %v, want io.EOF at end of stream", err)
	}
	if len(got) != 2 || got[0].Type != "node" || got[1].Type != "node.deleted" || got[1].Machine != "nB" {
		t.Fatalf("events = %+v", got)
	}
	if string(got[0].Data) != `{"id":"a"}` {
		t.Fatalf("data = %s", got[0].Data)
	}
}

func TestReadIdleTimeout(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	done := make(chan error, 1)
	go func() { done <- Read(r, 50*time.Millisecond, func(Event) {}) }()
	select {
	case err := <-done:
		if err != ErrIdle {
			t.Fatalf("err = %v, want ErrIdle", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Read did not return")
	}
}

func TestReadPingKeepsAlive(t *testing.T) {
	r, w := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- Read(r, 150*time.Millisecond, func(Event) {}) }()
	for i := 0; i < 6; i++ {
		time.Sleep(50 * time.Millisecond)
		if err := WritePing(w); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-done:
		t.Fatalf("Read returned %v while pings were arriving", err)
	default:
	}
	w.Close()
	if err := <-done; err != io.EOF {
		t.Fatalf("err = %v", err)
	}
}

func TestReadSkipsMalformed(t *testing.T) {
	raw := "event: node\ndata: not json\n\n" + "event: node\ndata: {\"type\":\"node\",\"data\":1}\n\n"
	var got []Event
	_ = Read(strings.NewReader(raw), time.Second, func(e Event) { got = append(got, e) })
	if len(got) != 1 {
		t.Fatalf("events = %+v", got)
	}
}

func TestReadCapsWholeEvent(t *testing.T) {
	for _, raw := range []string{
		"data: " + strings.Repeat("x", (4<<20)+1) + "\n\n",
		strings.Repeat("data: "+strings.Repeat("x", 1024)+"\n", 4097) + "\n",
		strings.Repeat(": ignored\n", 500000) + "\n",
	} {
		if err := Read(strings.NewReader(raw), time.Second, func(Event) { t.Fatal("oversized event delivered") }); err == nil || err == io.EOF {
			t.Fatalf("oversized event: %v", err)
		}
	}
}

func TestReadEventSizeBoundary(t *testing.T) {
	prefix, suffix := `data: {"type":"node","data":"`, "\"}\n\n"
	for _, extra := range []int{0, 1} {
		raw := prefix + strings.Repeat("x", maxEventBytes-len(prefix)-len(suffix)+extra) + suffix
		count := 0
		err := Read(strings.NewReader(raw), time.Second, func(Event) { count++ })
		if extra == 0 && (err != io.EOF || count != 1) {
			t.Fatalf("boundary rejected: %v, count %d", err, count)
		}
		if extra == 1 && (err == io.EOF || count != 0) {
			t.Fatalf("oversized accepted: %v, count %d", err, count)
		}
	}
}
