// Package event defines the events daemons and canvases exchange as Server-Sent Events.
package event

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// MaxBytes is the largest event a reader accepts; a larger one ends the stream.
const MaxBytes = 4 << 20

// ErrIdle means the stream sent nothing, not even a ping, for the idle period.
var ErrIdle = errors.New("event stream idle")

type Event struct {
	Type    string          `json:"type"`
	Machine string          `json:"machine,omitempty"`
	Data    json.RawMessage `json:"data"`
}

// New builds an event. Data that cannot be encoded becomes null.
func New(typ string, data any) Event {
	raw, err := json.Marshal(data)
	if err != nil {
		raw = json.RawMessage("null")
	}
	return Event{Type: typ, Data: raw}
}

func Write(w io.Writer, e Event) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, raw)
	return err
}

func WritePing(w io.Writer) error {
	_, err := io.WriteString(w, ": ping\n\n")
	return err
}

// Read calls fn for each event until the stream ends (io.EOF), fails, or stays
// silent for idle (ErrIdle). The caller must close r afterwards; until then a
// reader goroutine may still be blocked on it.
func Read(r io.Reader, idle time.Duration, fn func(Event)) error {
	type line struct {
		text string
		err  error
	}
	lines := make(chan line)
	done := make(chan struct{})
	defer close(done)
	go func() {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64<<10), MaxBytes+1)
		for sc.Scan() {
			select {
			case lines <- line{text: sc.Text()}:
			case <-done:
				return
			}
		}
		err := sc.Err()
		if err == nil {
			err = io.EOF
		}
		select {
		case lines <- line{err: err}:
		case <-done:
		}
	}()

	timer := time.NewTimer(idle)
	defer timer.Stop()
	var data strings.Builder
	size := 0
	for {
		select {
		case <-timer.C:
			return ErrIdle
		case l := <-lines:
			if l.err != nil {
				return l.err
			}
			timer.Reset(idle)
			size += len(l.text) + 1
			if size > MaxBytes {
				return errors.New("event exceeds 4 MiB")
			}
			switch {
			case l.text == "":
				var e Event
				if data.Len() > 0 && json.Unmarshal([]byte(data.String()), &e) == nil && e.Type != "" {
					fn(e)
				}
				data.Reset()
				size = 0
			case strings.HasPrefix(l.text, "data:"):
				data.WriteString(strings.TrimPrefix(strings.TrimPrefix(l.text, "data:"), " "))
			}
		}
	}
}
