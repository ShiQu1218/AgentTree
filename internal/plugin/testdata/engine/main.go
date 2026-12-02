// A standalone fake engine for process lifecycle tests.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

func main() {
	switch os.Args[1] {
	case "daemonize":
		cmd := exec.Command(os.Args[0], append([]string{"serve"}, os.Args[2:]...)...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		proc.HideWindow(cmd)
		if err := cmd.Start(); err != nil {
			panic(err)
		}
		fmt.Println("launcher exited", os.Getpid())
	case "wait":
		if err := os.WriteFile(os.Args[2], []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			panic(err)
		}
		for {
			time.Sleep(time.Second)
		}
	case "ls":
		fmt.Println(`["plain",{"id":"by-id"},{"name":"by-name"},{"path":"by-path"}]`)
	case "json":
		raw, err := os.ReadFile(os.Args[2])
		if err != nil {
			panic(err)
		}
		fmt.Println(string(raw))
	case "load":
		raw, _ := json.Marshal(os.Args[3:])
		if err := os.WriteFile(os.Args[2], raw, 0600); err != nil {
			panic(err)
		}
		fmt.Println("loaded", os.Args[3:])
	case "unload":
		// Append the identifier to a log, so tests see every unload in order.
		f, err := os.OpenFile(os.Args[2], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			panic(err)
		}
		fmt.Fprintln(f, os.Args[3])
		f.Close()
		fmt.Println("unloaded", os.Args[3])
	case "exists":
		// Mimic "lms load" when the identifier is taken: the model shows up as loaded, and load fails.
		if err := os.WriteFile(os.Args[2], []byte(`[{"identifier":"`+os.Args[3]+`"}]`), 0600); err != nil {
			panic(err)
		}
		fmt.Fprintln(os.Stderr, "Error: A model with identifier", os.Args[3], "already exists")
		os.Exit(1)
	case "stop", "notify":
		target := os.Args[2]
		if os.Args[1] == "stop" {
			target += "/stop"
		}
		res, err := http.Get(target)
		if err != nil {
			panic(err)
		}
		res.Body.Close()
		fmt.Println(os.Args[1], "completed")
	case "serve", "unhealthy":
		if err := os.WriteFile(os.Args[3], []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			panic(err)
		}
		fmt.Println("fake engine started")
		http.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
			if os.Args[1] == "unhealthy" {
				w.WriteHeader(503)
			}
			fmt.Fprintln(w, `{"model":"fake","speed":42}`)
		})
		http.HandleFunc("/stop", func(w http.ResponseWriter, r *http.Request) { os.Exit(0) })
		if err := http.ListenAndServe(os.Args[2], nil); err != nil {
			panic(err)
		}
	default:
		panic("unknown command")
	}
}
