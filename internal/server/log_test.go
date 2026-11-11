package server

import (
	"net/http"
	"testing"
)

func TestNodeLog(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.NodeLog = func(id string) []string { return []string{"line for " + id} } })
	for _, path := range []string{"/api/v1/local/nodes/computer/log", "/api/v1/m/" + self + "/nodes/computer/log"} {
		status, raw := f.do("GET", path, "")
		if status != 200 || string(raw) != "{\"lines\":[\"line for computer\"]}\n" {
			t.Fatalf("%s: %d %s", path, status, raw)
		}
	}
	if status, _ := f.do("GET", "/api/v1/local/nodes/missing/log", ""); status != 404 {
		t.Fatal(status)
	}
	empty := newFixture(t, nil)
	if status, raw := empty.do("GET", "/api/v1/local/nodes/computer/log", ""); status != 200 || string(raw) != "{\"lines\":[]}\n" {
		t.Fatalf("%d %s", status, raw)
	}
}

func TestForwardNodeLog(t *testing.T) {
	p := &fakePeers{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/local/nodes/computer/log" {
			t.Errorf("forwarded path: %s", r.URL.Path)
		}
		for _, header := range []string{"Cookie", "Authorization", "Origin"} {
			if r.Header.Get(header) != "" {
				t.Errorf("forwarded credentials: %s", header)
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"lines":["remote"]}`))
	})}
	f := newFixture(t, withPeers(p))
	if status, raw := f.do("GET", "/api/v1/m/nB/nodes/computer/log", ""); status != 200 || string(raw) != `{"lines":["remote"]}` {
		t.Fatalf("%d %s", status, raw)
	}
}
