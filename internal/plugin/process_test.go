package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/proctree"
	"github.com/ShiQu1218/AgentTree/internal/resolve"
	"github.com/ShiQu1218/AgentTree/internal/testport"
)

func fakeEngine(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "fake engine.exe")
	cmd := exec.Command("go", "build", "-o", binary, "./testdata/engine")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake engine: %v %s", err, out)
	}
	return binary
}

func processFixture(t *testing.T, binary string) (*Processes, *processRuntime, resolve.Request, string, string, string, context.CancelFunc) {
	t.Helper()
	// Not an ephemeral port: the child binds it later, and the kernel may give it away meanwhile.
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(testport.Free(t, "127.0.0.1")))
	base := "http://" + addr
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	loadFile := filepath.Join(dir, "load.json")
	typ := graph.Type{Name: "fake.engine", Title: "Fake", Plugin: "fake", Fields: []graph.Field{{Name: "enabled", Widget: "toggle", Default: false}, {Name: "model", Widget: "text", Default: "default"}}, Outputs: []graph.Port{{Name: "llm", Type: "llm"}, {Name: "status", Type: "status"}}}
	spec := map[string]any{
		"start":  fmt.Sprintf(`"%s" serve %s "%s"`, binary, addr, pidFile),
		"health": base + "/v1/models",
		"models": fmt.Sprintf(`"%s" ls`, binary),
		"load":   fmt.Sprintf(`"%s" load "%s" {field.model}`, binary, loadFile),
		"offer":  map[string]any{"llm": map[string]any{"apiBase": map[string]any{"$tunnel": base + "/v1"}, "apiRoot": map[string]any{"$tunnel": base}, "model": "{field.model}"}},
		"status": map[string]any{"url": base + "/v1/models", "rows": map[string]any{"Speed": "speed"}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	k := NewProcesses(ctx, nil, &Logs{})
	k.emit = func(string, resolve.Result) {}
	rt, err := k.Runtime(Manifest{}, NodeSpec{Type: typ, Process: spec}, dir)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); k.Close() })
	r := resolve.Request{Node: graph.Node{ID: "one", Type: typ.Name, Fields: map[string]any{"enabled": true, "model": "first"}}, Type: typ}
	return k, rt.(*processRuntime), r, base, pidFile, loadFile, cancel
}

func waitProcess(t *testing.T, p *processRuntime, r resolve.Request, state, message string) resolve.Result {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		result, err := p.Resolve(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		if result.Status.State == state && strings.Contains(result.Status.Message, message) {
			return result
		}
		if time.Now().After(deadline) {
			t.Fatalf("wanted %s %s, got %+v", state, message, result)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readPID(t *testing.T, file string) int {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func TestProcessLifecycle(t *testing.T) {
	binary := fakeEngine(t)
	for _, end := range []string{"off", "remove", "shutdown", "close", "uninstall", "daemon-off", "daemon-remove", "daemon-shutdown"} {
		t.Run(end, func(t *testing.T) {
			k, p, r, base, pidFile, loadFile, cancel := processFixture(t, binary)
			action := strings.TrimPrefix(end, "daemon-")
			if strings.HasPrefix(end, "daemon-") {
				p.spec.commands["start"][1] = "daemonize"
			}
			first, err := p.Resolve(context.Background(), r)
			if err != nil || first.Status.State != resolve.StateStarting || len(first.Outputs) != 0 {
				t.Fatalf("start: %+v %v", first, err)
			}
			result := waitProcess(t, p, r, resolve.StateOK, "")
			if !strings.Contains(string(result.Outputs["llm"]), `"$tunnel":"`+base+`/v1"`) || !strings.Contains(string(result.Outputs["status"]), `"value":42`) {
				t.Fatalf("offers: %+v", result)
			}
			pid := readPID(t, pidFile)
			if !processAlive(pid) {
				t.Fatal("engine is not running")
			}
			r.Node = r.Node.Clone()
			r.Node.Fields["model"] = `second ; rm "quoted" model`
			waitProcess(t, p, r, resolve.StateOK, "")
			raw, err := os.ReadFile(loadFile)
			var args []string
			if err != nil || json.Unmarshal(raw, &args) != nil || !reflect.DeepEqual(args, []string{r.Node.Fields["model"].(string)}) {
				t.Fatalf("load: %s %v", raw, err)
			}
			if readPID(t, pidFile) != pid {
				t.Fatal("model change restarted engine")
			}
			raw, err = p.Call(context.Background(), r.Node, "models", nil)
			if err != nil || string(raw) != `["plain","by-id","by-name","by-path"]` {
				t.Fatalf("models: %s %v", raw, err)
			}
			switch action {
			case "off":
				r.Node = r.Node.Clone()
				r.Node.Fields["enabled"] = false
				waitProcess(t, p, r, resolve.StateOK, "Off")
			case "remove":
				p.Remove(r.Node.ID)
			case "shutdown":
				cancel()
				select {
				case <-p.closedDone:
				case <-time.After(5 * time.Second):
					t.Fatal("shutdown did not clean up")
				}
			case "close":
				k.Close()
			case "uninstall":
				k.remove(p.dir)
			}
			// The guardian kills the tree after it notices the closed control pipe.
			for deadline := time.Now().Add(5 * time.Second); processAlive(pid) && time.Now().Before(deadline); {
				time.Sleep(20 * time.Millisecond)
			}
			if processAlive(pid) {
				t.Fatalf("PID %d survived %s", pid, end)
			}
		})
	}
}

func TestProcessAdoption(t *testing.T) {
	binary := fakeEngine(t)
	_, p, r, base, pidFile, _, _ := processFixture(t, binary)
	args, _ := ExpandCommand(p.spec.commands["start"], r)
	server, err := proctree.Start(context.Background(), proctree.Spec{Command: args})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop(0)
	deadline := time.Now().Add(5 * time.Second)
	for {
		res, err := http.Get(base + "/v1/models")
		if err == nil {
			res.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A configured stop command must also be ignored for an adopted server.
	p.spec.commands["stop"] = []string{binary, "stop", base}
	waitProcess(t, p, r, resolve.StateOK, "")
	pid := readPID(t, pidFile)
	r.Node = r.Node.Clone()
	r.Node.Fields["enabled"] = false
	waitProcess(t, p, r, resolve.StateOK, "Off")
	p.Remove(r.Node.ID)
	p.close()
	if !processAlive(pid) {
		t.Fatal("adopted engine was stopped")
	}
}

func TestProcessShortLivedStart(t *testing.T) {
	binary := fakeEngine(t)
	_, p, r, _, _, _, _ := processFixture(t, binary)
	var healthy atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			healthy.Store(true)
		case "/stop":
			healthy.Store(false)
		default:
			if !healthy.Load() {
				w.WriteHeader(503)
			}
		}
	}))
	defer server.Close()
	p.spec.Health = server.URL + "/health"
	p.spec.Status = nil
	p.spec.commands["start"] = []string{binary, "notify", server.URL + "/start"}
	p.spec.commands["stop"] = []string{binary, "stop", server.URL}
	waitProcess(t, p, r, resolve.StateOK, "")
	r.Node = r.Node.Clone()
	r.Node.Fields["enabled"] = false
	waitProcess(t, p, r, resolve.StateOK, "Off")
	if healthy.Load() {
		t.Fatal("short-lived start's server was not stopped")
	}
	if !strings.Contains(strings.Join(p.logs.Lines(r.Node.ID), "\n"), "stop completed") {
		t.Fatal("stop output was not logged")
	}
}

func TestProcessReload(t *testing.T) {
	binary := fakeEngine(t)
	k, p, r, _, pidFile, _, _ := processFixture(t, binary)
	waitProcess(t, p, r, resolve.StateOK, "")
	pid := readPID(t, pidFile)
	spec := map[string]any{"start": p.spec.Start, "health": p.spec.Health, "offer": p.spec.Offer}
	replacement, err := k.Runtime(Manifest{}, NodeSpec{Type: p.typ, Process: spec}, p.dir)
	if err != nil {
		t.Fatal(err)
	}
	if !processAlive(pid) {
		t.Fatal("preparing replacement stopped the current engine")
	}
	k.retain(p.dir, []resolve.Runtime{replacement})
	if processAlive(pid) {
		t.Fatal("accepted replacement kept old engine running")
	}
}

func TestProcessRemoveCancelsModels(t *testing.T) {
	binary := fakeEngine(t)
	_, p, r, _, _, _, _ := processFixture(t, binary)
	r.Node.Fields["enabled"] = false
	waitProcess(t, p, r, resolve.StateOK, "Off")
	file := filepath.Join(t.TempDir(), "models-pid")
	p.spec.commands["models"] = []string{binary, "wait", file}
	done := make(chan error, 1)
	go func() { _, err := p.Call(context.Background(), r.Node, "models", nil); done <- err }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(file); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("models did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	pid := readPID(t, file)
	p.Remove(r.Node.ID)
	if processAlive(pid) {
		t.Fatal("models process survived node deletion")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled call succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("models call did not finish")
	}
}

func TestProcessErrors(t *testing.T) {
	binary := fakeEngine(t)
	for _, failure := range []string{"missing", "health", "load"} {
		t.Run(failure, func(t *testing.T) {
			_, p, r, _, pidFile, _, _ := processFixture(t, binary)
			want := "agenttree-missing-engine"
			switch failure {
			case "missing":
				p.spec.commands["start"] = []string{want}
			case "health":
				p.spec.commands["start"][1] = "unhealthy"
				p.healthTimeout = 1500 * time.Millisecond
				want = "fake engine started"
			case "load":
				p.spec.commands["load"] = []string{binary, "unknown"}
				want = "unknown command"
			}
			result := waitProcess(t, p, r, resolve.StateError, want)
			if len(result.Outputs) != 0 {
				t.Fatal("error published offers")
			}
			if failure != "missing" && processAlive(readPID(t, pidFile)) {
				t.Fatal("failed engine survived")
			}
			time.Sleep(100 * time.Millisecond)
			again, _ := p.Resolve(context.Background(), r)
			if again.Status != result.Status {
				t.Fatal("failed engine retried")
			}
		})
	}
}

func TestProcessReusesLoadedModel(t *testing.T) {
	binary := fakeEngine(t)
	for _, tc := range []struct{ name, loaded, load, state, message string }{
		{name: "already loaded", loaded: `[{"identifier":"other"},{"identifier":"first"}]`, load: "unknown", state: resolve.StateOK},
		{name: "load says already exists", loaded: `[]`, load: "exists", state: resolve.StateOK},
		{name: "another model loaded", loaded: `[{"identifier":"other"}]`, load: "unknown", state: resolve.StateError, message: "unknown command"},
		{name: "loaded command fails", loaded: `not json`, load: "unknown", state: resolve.StateError, message: "unknown command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p, r, _, pidFile, _, _ := processFixture(t, binary)
			psFile := filepath.Join(t.TempDir(), "ps.json")
			if err := os.WriteFile(psFile, []byte(tc.loaded), 0600); err != nil {
				t.Fatal(err)
			}
			p.spec.commands["loaded"] = []string{binary, "json", psFile}
			p.spec.loaded = listSpec{value: "identifier", match: "{field.model}"}
			p.spec.commands["load"] = []string{binary, tc.load, psFile, "{field.model}"}
			result := waitProcess(t, p, r, tc.state, tc.message)
			if tc.state == resolve.StateOK {
				if !strings.Contains(string(result.Outputs["llm"]), `"model":"first"`) {
					t.Fatalf("offers: %+v", result)
				}
				if !strings.Contains(strings.Join(p.logs.Lines(r.Node.ID), "\n"), "Model already loaded") {
					t.Fatal("reuse was not logged")
				}
				if !processAlive(readPID(t, pidFile)) {
					t.Fatal("engine stopped after reusing a loaded model")
				}
			}
		})
	}
}

func TestProcessLoadedValidation(t *testing.T) {
	for _, tc := range []struct {
		loaded any
		load   string
	}{
		{"tool ps", "tool load"},
		{map[string]any{"command": "tool ps", "value": "identifier"}, "tool load"},
		{map[string]any{"command": "tool ps", "match": "{field.missing}"}, "tool load"},
		{map[string]any{"command": "tool ps", "match": "x", "typo": "y"}, "tool load"},
		{map[string]any{"command": "tool ps", "match": "x"}, ""},
	} {
		raw := map[string]any{"start": "tool", "health": "http://127.0.0.1/", "loaded": tc.loaded}
		if tc.load != "" {
			raw["load"] = tc.load
		}
		if _, err := parseProcess(raw, graph.Type{}); err == nil {
			t.Fatalf("accepted invalid loaded: %#v", tc)
		}
	}
	spec, err := parseProcess(map[string]any{"start": "tool", "health": "http://127.0.0.1/", "load": "tool load", "loaded": map[string]any{"command": "tool ps --json", "value": "identifier", "match": "m"}}, graph.Type{})
	if err != nil || spec.loaded.value != "identifier" || spec.loaded.match != "m" || len(spec.commands["loaded"]) != 3 {
		t.Fatalf("valid loaded: %+v %v", spec.loaded, err)
	}
}

func TestProcessValidation(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"start: tool\nhealth: http://192.168.1.1/health", "loopback"},
		{"start: tool {field.missing}\nhealth: http://127.0.0.1/health", "{field.missing}"},
		{"start: tool\nhealth: http://{field.host}/health", "{field.host}"},
		{"start: tool\nhealth: http://127.0.0.1/health\ntypo: x", "typo"},
		{"start: tool\nhealth: http://127.0.0.1/health\noffer: {other: value}", "unknown output"},
	} {
		dir := t.TempDir()
		writePlugin(t, dir, "test", "name: test\nnodes:\n  - type: test.engine\n    title: Test\n    process:\n      "+strings.ReplaceAll(tc.body, "\n", "\n      ")+"\n")
		_, err := Load(filepath.Join(dir, "plugins", "test"))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.body, err)
		}
	}
	for _, raw := range []string{"http://localhost/", "http://127.0.0.1.evil/", "file:///tmp/a", "http://user@127.0.0.1/", "http://127.0.0.1/#secret"} {
		if loopbackURL(raw) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "http://192.0.2.1/", http.StatusFound) }))
	defer server.Close()
	p := &processRuntime{}
	if _, err := p.get(context.Background(), server.URL); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("redirect: %v", err)
	}
}

func TestProcessModelsList(t *testing.T) {
	binary := fakeEngine(t)
	for _, tc := range []struct {
		name, body, list, want, failure string
		value                           string
	}{
		{name: "value path", body: `{"models":[{"id":"a","run":{"config":"C:\\a.json"}}]}`, list: "models", value: "run.config", want: `["C:\\a.json"]`},
		{name: "missing value", body: `{"models":[{"id":"a"}]}`, list: "models", value: "source_config", failure: `"source_config"`},
		// LM Studio's "lms ls --json" shape: a top-level array whose load key is modelKey, not path.
		{name: "top-level value", body: `[{"modelKey":"lfm3","path":"AtomicChat/LFM3-GGUF/LFM3-Q6_K.gguf"}]`, value: "modelKey", want: `["lfm3"]`},
		{"string form", `["plain",{"id":"id"},{"name":"name"},{"path":"path"}]`, "", `["plain","id","name","path"]`, "", ""},
		{"object form", `{"presets":[{"name":"Office"}]}`, "presets", `["Office"]`, "", ""},
		{"nested", `{"result":{"presets":["one",{"id":"two"}]}}`, "result.presets", `["one","two"]`, "", ""},
		{"empty", `{"presets":[]}`, "presets", `[]`, "", ""},
		{"missing", `{"result":{}}`, "result.presets", "", "result.presets", ""},
		{"non-array", `{"presets":{}}`, "presets", "", "JSON list", ""},
		{"null", `{"presets":null}`, "presets", "", "JSON list", ""},
		{"array traversal", `{"result":[{"presets":[]}]}`, "result.presets", "", "result.presets", ""},
		{"bad item", `{"presets":[1]}`, "presets", "", "strings or objects", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p, r, _, _, _, _ := processFixture(t, binary)
			file := filepath.Join(t.TempDir(), "models.json")
			if err := os.WriteFile(file, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			command := fmt.Sprintf(`"%s" json "%s"`, binary, file)
			var models any = command
			if tc.list != "" || tc.value != "" {
				object := map[string]any{"command": command}
				if tc.list != "" {
					object["list"] = tc.list
				}
				if tc.value != "" {
					object["value"] = tc.value
				}
				models = object
			}
			spec, err := parseProcess(map[string]any{"start": "unused", "health": "http://127.0.0.1/", "models": models}, p.typ)
			if err != nil {
				t.Fatal(err)
			}
			p.spec = spec
			r.Node.Fields["enabled"] = false
			waitProcess(t, p, r, resolve.StateOK, "Off")
			raw, err := p.Call(context.Background(), r.Node, "models", nil)
			if tc.failure != "" {
				if err == nil || !strings.Contains(err.Error(), tc.failure) {
					t.Fatalf("got %s, %v; want %s", raw, err, tc.failure)
				}
			} else if err != nil || string(raw) != tc.want {
				t.Fatalf("got %s, %v; want %s", raw, err, tc.want)
			}
		})
	}
}

func TestProcessModelsValidation(t *testing.T) {
	for _, models := range []any{
		true, []any{"tool"}, map[string]any{},
		map[string]any{"command": "tool"},
		map[string]any{"command": "tool", "list": "a..b"},
		map[string]any{"command": 123, "list": "presets"},
		map[string]any{"command": "tool", "list": true},
		map[string]any{"command": "tool", "list": "presets", "typo": "x"},
		map[string]any{"command": "tool {field.missing}", "list": "presets"},
		map[string]any{"command": "tool", "list": "presets", "value": ""},
		map[string]any{"command": "tool", "list": "presets", "value": 1},
		map[string]any{"command": "tool", "list": "presets", "value": "a..b"},
	} {
		if _, err := parseProcess(map[string]any{"start": "tool", "health": "http://127.0.0.1/", "models": models}, graph.Type{}); err == nil {
			t.Fatalf("accepted invalid models: %#v", models)
		}
	}
}

func TestProcessStartTimeout(t *testing.T) {
	for value, want := range map[string]time.Duration{"": 120 * time.Second, "30m": 30 * time.Minute, "1h": time.Hour} {
		raw := map[string]any{"start": "tool", "health": "http://127.0.0.1/"}
		if value != "" {
			raw["startTimeout"] = value
		}
		spec, err := parseProcess(raw, graph.Type{})
		if err != nil || spec.startTimeout != want {
			t.Fatalf("%q: got %s, %v; want %s", value, spec.startTimeout, err, want)
		}
	}
	for _, value := range []string{"0s", "500ms", "2h", "soon", "-1m"} {
		if _, err := parseProcess(map[string]any{"start": "tool", "health": "http://127.0.0.1/", "startTimeout": value}, graph.Type{}); err == nil {
			t.Fatalf("accepted startTimeout %q", value)
		}
	}
}

func TestProcessEmptyFieldNotStarted(t *testing.T) {
	binary := fakeEngine(t)
	_, p, r, _, pidFile, _, _ := processFixture(t, binary)
	p.spec.commands["start"] = append(p.spec.commands["start"], "--model", "{field.model}")
	r.Node.Fields["model"] = ""
	waitProcess(t, p, r, resolve.StateError, "Choose model before starting.")
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Fatalf("engine started with an empty field: %v", err)
	}
}

func TestExplainMissingNamesTheProgramField(t *testing.T) {
	notFound := fmt.Errorf("find program %q: %w", "lms", exec.ErrNotFound)
	withField := &processRuntime{
		spec: processSpec{commands: map[string][]string{"start": {"{field.cli}", "server", "start"}}},
		typ:  graph.Type{Fields: []graph.Field{{Name: "cli", Label: "lms program"}}},
	}
	if got := withField.explainMissing(notFound, "lms").Error(); !strings.Contains(got, `Cannot find the program "lms"`) || !strings.Contains(got, `"lms program" field`) {
		t.Fatalf("with field: %s", got)
	}
	fixed := &processRuntime{spec: processSpec{commands: map[string][]string{"start": {"engine"}}}}
	if got := fixed.explainMissing(notFound, "engine").Error(); !strings.Contains(got, "add its folder to PATH") {
		t.Fatalf("fixed program: %s", got)
	}
	if missingPath := fmt.Errorf("start: %w", fs.ErrNotExist); !strings.Contains(fixed.explainMissing(missingPath, `C:\x.exe`).Error(), "Cannot find") {
		t.Fatal("a missing full path must be explained too")
	}
	other := errors.New("permission denied")
	if fixed.explainMissing(other, "engine") != other {
		t.Fatal("other errors must pass through")
	}
}

func TestProcessUnloadsOnlyModelsItLoaded(t *testing.T) {
	binary := fakeEngine(t)
	for _, tc := range []struct {
		name, loaded, load string
		want               string // unload log after switching first -> second -> off
	}{
		{name: "loaded by this node", loaded: `[]`, load: "load", want: "first\nsecond\n"},
		{name: "first adopted from a manual load", loaded: `[{"identifier":"first"}]`, load: "load", want: "second\n"},
		{name: "load reports already exists", loaded: `[]`, load: "exists", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p, r, _, _, _, _ := processFixture(t, binary)
			dir := t.TempDir()
			psFile, unloadFile := filepath.Join(dir, "ps.json"), filepath.Join(dir, "unload.log")
			if err := os.WriteFile(psFile, []byte(tc.loaded), 0600); err != nil {
				t.Fatal(err)
			}
			p.spec.commands["loaded"] = []string{binary, "json", psFile}
			p.spec.loaded = listSpec{value: "identifier", match: "{field.model}"}
			// "load" writes the args list to psFile, which never matches as loaded, so each switch loads.
			p.spec.commands["load"] = []string{binary, tc.load, filepath.Join(dir, "load.json"), "{field.model}"}
			if tc.load == "exists" {
				p.spec.commands["load"][2] = psFile
			}
			p.spec.commands["unload"] = []string{binary, "unload", unloadFile, "{field.model}"}
			unloaded := func() string {
				raw, err := os.ReadFile(unloadFile)
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
				return strings.ReplaceAll(string(raw), "\r\n", "\n")
			}

			waitProcess(t, p, r, resolve.StateOK, "")
			if got := unloaded(); got != "" {
				t.Fatalf("unloaded before any switch: %q", got)
			}
			r.Node.Fields = map[string]any{"enabled": true, "model": "second"}
			waitProcess(t, p, r, resolve.StateOK, "")
			r.Node.Fields = map[string]any{"enabled": false, "model": "second"}
			waitProcess(t, p, r, resolve.StateOK, "Off")
			if got := unloaded(); got != tc.want {
				t.Fatalf("unloads = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProcessUnloadValidation(t *testing.T) {
	if _, err := parseProcess(map[string]any{"start": "tool", "health": "http://127.0.0.1/", "unload": "tool unload m"}, graph.Type{}); err == nil {
		t.Fatal("accepted unload without load")
	}
	spec, err := parseProcess(map[string]any{"start": "tool", "health": "http://127.0.0.1/", "load": "tool load", "unload": "tool unload m"}, graph.Type{})
	if err != nil || len(spec.commands["unload"]) != 3 {
		t.Fatalf("valid unload: %v %v", spec.commands, err)
	}
}

func TestProcessReleasesBeforeStoppingOnOffAndRemove(t *testing.T) {
	binary := fakeEngine(t)
	for _, how := range []string{"off", "remove"} {
		t.Run(how, func(t *testing.T) {
			_, p, r, base, pidFile, _, _ := processFixture(t, binary)
			dir := t.TempDir()
			psFile, unloadFile := filepath.Join(dir, "ps.json"), filepath.Join(dir, "unload.log")
			if err := os.WriteFile(psFile, []byte(`[]`), 0600); err != nil {
				t.Fatal(err)
			}
			p.spec.commands["loaded"] = []string{binary, "json", psFile}
			p.spec.loaded = listSpec{value: "identifier", match: "{field.model}"}
			p.spec.commands["load"] = []string{binary, "load", filepath.Join(dir, "load.json"), "{field.model}"}
			p.spec.commands["unload"] = []string{binary, "unload", unloadFile, "{field.model}"}
			var mu sync.Mutex
			var released []string
			serving := true
			p.release = func(id string) {
				res, err := http.Get(base + "/v1/models")
				mu.Lock()
				defer mu.Unlock()
				released = append(released, id)
				serving = serving && err == nil
				if err == nil {
					res.Body.Close()
				}
			}
			waitProcess(t, p, r, resolve.StateOK, "")
			pid := readPID(t, pidFile)
			if how == "off" {
				r.Node.Fields = map[string]any{"enabled": false, "model": "first"}
				waitProcess(t, p, r, resolve.StateOK, "Off")
			} else {
				p.Remove(r.Node.ID)
			}
			if processAlive(pid) {
				t.Fatal("engine survived")
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(released, []string{"one"}) || !serving {
				t.Fatalf("released %v, engine serving while releasing %v", released, serving)
			}
			if raw, _ := os.ReadFile(unloadFile); strings.TrimSpace(string(raw)) != "first" {
				t.Fatalf("own model unload = %q", raw)
			}
		})
	}
}
