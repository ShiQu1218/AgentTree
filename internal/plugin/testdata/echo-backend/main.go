// Echo backend exercises both directions of the line-based JSON-RPC protocol.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func main() {
	if len(os.Args) > 1 && os.Args[1] == "child" {
		for {
			time.Sleep(time.Second)
		}
	}
	enc := json.NewEncoder(os.Stdout)
	send := func(m message) { m.Version = "2.0"; _ = enc.Encode(m) }
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	var waiting json.RawMessage
	var waitingNode string
	var removed string
	for scanner.Scan() {
		var m message
		if json.Unmarshal(scanner.Bytes(), &m) != nil {
			continue
		}
		if m.Method == "" {
			if len(waiting) > 0 {
				send(message{ID: waiting, Result: m.Result, Error: m.Error})
				waiting = nil
			}
			continue
		}
		var p struct {
			Node struct {
				ID string `json:"id"`
			} `json:"node"`
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
			ID   string          `json:"id"`
		}
		_ = json.Unmarshal(m.Params, &p)
		switch m.Method {
		case "node.resolve":
			cwd, _ := os.Getwd()
			send(message{ID: m.ID, Result: raw(map[string]any{"outputs": map[string]any{"echo": map[string]any{"pid": os.Getpid(), "dir": cwd}}, "status": map[string]string{"state": "ok"}})})
		case "node.remove":
			removed = p.ID
		case "node.call":
			switch p.Name {
			case "removed":
				send(message{ID: m.ID, Result: raw(removed)})
			case "hang":
				continue
			case "crash":
				fmt.Fprintln(os.Stderr, "echo backend crashed deliberately")
				os.Exit(7)
			case "echo":
				send(message{ID: m.ID, Result: p.Args})
			case "emit":
				send(message{Method: "host.emit", Params: raw(map[string]any{"id": p.Node.ID, "outputs": map[string]any{"echo": "emitted"}, "status": map[string]string{"state": "ok"}})})
				send(message{ID: m.ID, Result: raw(true)})
			case "log":
				fmt.Fprintln(os.Stderr, "stderr line")
				send(message{Method: "host.log", Params: raw(map[string]any{"id": p.Node.ID, "line": "node line"})})
				send(message{ID: m.ID, Result: raw(true)})
			case "malformed", "oversized", "unknown", "foreign", "start", "stop":
				waiting = m.ID
				waitingNode = p.Node.ID
				switch p.Name {
				case "malformed":
					fmt.Fprintln(os.Stdout, "{broken")
				case "oversized":
					fmt.Fprintln(os.Stdout, strings.Repeat("x", (1<<20)+1))
				case "unknown":
					send(message{ID: raw("host"), Method: "host.unknown", Params: raw(map[string]string{"id": waitingNode})})
				case "foreign":
					send(message{ID: raw("host"), Method: "host.log", Params: raw(map[string]string{"id": "foreign", "line": "no"})})
				case "start":
					send(message{ID: raw("host"), Method: "host.process.start", Params: raw(map[string]any{"id": waitingNode, "command": []string{os.Args[0], "child"}})})
				case "stop":
					send(message{ID: raw("host"), Method: "host.process.stop", Params: raw(map[string]string{"id": waitingNode})})
				}
			default:
				send(message{ID: m.ID, Error: raw(map[string]any{"code": -32601, "message": "Unknown action"})})
			}
		}
	}
}
