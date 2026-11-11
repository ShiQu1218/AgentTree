package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Ported from RaspAgent's update tests: a bad checksum must never reach installation.
func TestDownloadUpdate(t *testing.T) {
	for _, mode := range []string{"ok", "same", "checksum", "missing", "empty", "http", "redirect", "status"} {
		t.Run(mode, func(t *testing.T) {
			binary := "new binary"
			if mode == "empty" {
				binary = ""
			}
			sum := fmt.Sprintf("%x", sha256.Sum256([]byte(binary)))
			if mode == "checksum" {
				sum = strings.Repeat("0", 64)
			}
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				base := "https://" + r.Host
				switch r.URL.Path {
				case "/repos/ShiQu1218/AgentTree/releases/latest":
					if mode == "status" {
						w.WriteHeader(503)
						return
					}
					scheme := base
					if mode == "http" {
						scheme = "http://" + r.Host
					}
					fmt.Fprintf(w, `{"tag_name":"v2","assets":[{"name":"agenttree-linux-arm64","browser_download_url":%q},{"name":"SHA256SUMS","browser_download_url":%q}]}`, scheme+"/binary", base+"/sums")
				case "/binary":
					if mode == "redirect" {
						http.Redirect(w, r, "http://"+r.Host+"/unsafe", 302)
						return
					}
					fmt.Fprint(w, binary)
				case "/sums":
					asset := "agenttree-linux-arm64"
					if mode == "missing" {
						asset = "other"
					}
					fmt.Fprintf(w, "%s  %s\n", sum, asset)
				}
			}))
			defer srv.Close()
			current := "v1"
			if mode == "same" {
				current = "v2"
			}
			data, err := downloadUpdate(context.Background(), srv.Client(), srv.URL, "agenttree-linux-arm64", current)
			switch mode {
			case "ok":
				if err != nil || string(data) != binary {
					t.Fatalf("%q: %v", data, err)
				}
			case "same":
				if err != nil || data != nil {
					t.Fatalf("already current: %q %v", data, err)
				}
			default:
				if err == nil || data != nil {
					t.Fatalf("accepted bad release: %q %v", data, err)
				}
			}
		})
	}
}

func TestReleaseSizeLimit(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "12345") }))
	defer srv.Close()
	if _, err := releaseGet(context.Background(), srv.Client(), srv.URL, 4); err == nil {
		t.Fatal("accepted oversized asset")
	}
}
