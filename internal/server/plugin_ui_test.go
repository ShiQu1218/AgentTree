package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ShiQu1218/AgentTree/internal/auth"
)

func uiFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	ui := filepath.Join(dir, "plugins", "hello-ui", "ui")
	if err := os.MkdirAll(ui, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "plugins", "hello-ui", "ui", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ui, "index.html"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(ui, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ui, "assets", "theme color.css"), []byte("body { color: blue; }"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugins", "hello-ui", "secret.html"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func checkUIHeaders(t *testing.T, h http.Header) {
	t.Helper()
	if h.Get("Content-Security-Policy") != pluginUICSP || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Fatalf("headers = %v", h)
	}
}

func TestPluginUI(t *testing.T) {
	dir := uiFixture(t)
	handler := New(Options{DataDir: dir, Info: func() Info { return Info{ID: "self"} }})
	for _, prefix := range []string{"/api/v1/local", "/api/v1/m/self"} {
		for _, name := range []string{"index.html", "missing.html", "../secret.html", "%2e%2e/secret.html", "..%2fsecret.html", "%2e%2e%2fsecret.html", "%2fsecret.html", "C:%5csecret.html", "..%5csecret.html", "%252e%252e%252fsecret.html", "./index.html", ""} {
			t.Run(prefix+"/"+name, func(t *testing.T) {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest("GET", prefix+"/plugins/hello-ui/ui/"+name, nil))
				want := 404
				if name == "index.html" {
					want = 200
				}
				if w.Code != want {
					t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
				}
				checkUIHeaders(t, w.Header())
			})
		}
	}
	for _, name := range []string{"ui", "absent.html"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/local/plugins/%2e%2e/ui/"+name, nil))
		if w.Code != 404 {
			t.Fatalf("invalid plugin status = %d", w.Code)
		}
	}
	// Root confinement must survive directory links at each level of the path.
	for _, level := range []string{"file-tree", "ui", "plugin"} {
		t.Run("link-"+level, func(t *testing.T) {
			dir := uiFixture(t)
			plugin := filepath.Join(dir, "plugins", "hello-ui")
			ui := filepath.Join(plugin, "ui")
			outside := t.TempDir()
			if err := os.WriteFile(filepath.Join(outside, "secret.html"), []byte("secret"), 0600); err != nil {
				t.Fatal(err)
			}
			link, path := filepath.Join(ui, "escape"), "escape/secret.html"
			if level == "ui" {
				link, path = ui, "secret.html"
			} else if level == "plugin" {
				link, path = plugin, "secret.html"
			}
			if level != "file-tree" {
				if err := os.Rename(link, link+"-original"); err != nil {
					t.Fatal(err)
				}
			}
			linkUIDirectory(t, outside, link)
			w := httptest.NewRecorder()
			New(Options{DataDir: dir}).ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/local/plugins/hello-ui/ui/"+path, nil))
			if w.Code != 404 {
				t.Fatalf("link status = %d", w.Code)
			}
			checkUIHeaders(t, w.Header())
		})
	}
}

func TestForwardPluginUI(t *testing.T) {
	peer := New(Options{DataDir: uiFixture(t)})
	for _, asset := range []string{"index.html", "assets/theme%20color.css"} {
		t.Run(asset, func(t *testing.T) {
			handler := New(Options{Info: func() Info { return Info{ID: "nA"} }, Peers: &fakePeers{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.EscapedPath() != "/api/v1/local/plugins/hello-ui/ui/"+asset || r.URL.RawQuery != "v=1" {
					t.Errorf("path = %s", r.URL.Path)
				}
				for _, h := range []string{"Cookie", "Authorization", "Origin", "Sec-Fetch-Site"} {
					if r.Header.Get(h) != "" {
						t.Errorf("%s forwarded", h)
					}
				}
				peer.ServeHTTP(w, r)
			})}})
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/api/v1/m/nB/plugins/hello-ui/ui/"+asset+"?v=1", nil)
			for _, h := range []string{"Cookie", "Authorization", "Origin", "Sec-Fetch-Site"} {
				r.Header.Set(h, "secret")
			}
			handler.ServeHTTP(w, r)
			if w.Code != 200 || w.Body.Len() == 0 {
				t.Fatalf("response = %v", w)
			}
			checkUIHeaders(t, w.Header())
		})
	}
}

func TestPluginUIAuthAndCanvasCSP(t *testing.T) {
	handler := New(Options{DataDir: uiFixture(t), Web: fstest.MapFS{"index.html": {Data: []byte("canvas")}}})
	srv := httptest.NewServer(auth.Middleware(auth.Config{Mode: auth.Loopback, Token: "secret", Hosts: func() []string { return []string{"example.test"} }})(handler))
	defer srv.Close()
	for _, token := range []string{"", "secret"} {
		r, _ := http.NewRequest("GET", srv.URL+"/api/v1/local/plugins/hello-ui/ui/index.html", nil)
		r.Host = "example.test"
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		want := 401
		if token != "" {
			want = 200
			checkUIHeaders(t, res.Header)
		}
		if res.StatusCode != want {
			t.Fatalf("auth status = %d", res.StatusCode)
		}
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-src 'self'") {
		t.Fatal("canvas disallows plugin frames")
	}
}
