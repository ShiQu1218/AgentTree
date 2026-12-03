package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Ported from RaspAgent's update tests: a bad checksum must never reach installation.
func TestDownloadUpdate(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, otherKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ok", "same", "checksum", "missing", "empty", "http", "redirect", "status", "badsig", "nosig"} {
		t.Run(mode, func(t *testing.T) {
			binary := "new binary"
			if mode == "empty" {
				binary = ""
			}
			sum := fmt.Sprintf("%x", sha256.Sum256([]byte(binary)))
			if mode == "checksum" {
				sum = strings.Repeat("0", 64)
			}
			asset := "agenttree-linux-arm64"
			if mode == "missing" {
				asset = "other"
			}
			sums := fmt.Sprintf("%s  %s\n", sum, asset)
			signer := priv
			if mode == "badsig" {
				signer = otherKey
			}
			sig := ed25519.Sign(signer, []byte(sums))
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
					sigName := "SHA256SUMS.sig"
					if mode == "nosig" {
						sigName = "unrelated"
					}
					fmt.Fprintf(w, `{"tag_name":"v2","assets":[{"name":"agenttree-linux-arm64","browser_download_url":%q},{"name":"SHA256SUMS","browser_download_url":%q},{"name":%q,"browser_download_url":%q}]}`, scheme+"/binary", base+"/sums", sigName, base+"/sig")
				case "/binary":
					if mode == "redirect" {
						http.Redirect(w, r, "http://"+r.Host+"/unsafe", http.StatusFound)
						return
					}
					fmt.Fprint(w, binary)
				case "/sums":
					fmt.Fprint(w, sums)
				case "/sig":
					_, _ = w.Write(sig)
				}
			}))
			defer srv.Close()
			current := "v1"
			if mode == "same" {
				current = "v2"
			}
			data, err := downloadUpdate(context.Background(), srv.Client(), srv.URL, "agenttree-linux-arm64", current, pub)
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

// The CI signs with openssl; this checks that its raw Ed25519 signature verifies here.
// Set AGENTTREE_SIG_FILE and AGENTTREE_SIG_DATA to run it against a real signature.
func TestReleasePublicKeyVerifiesOpenSSLSignature(t *testing.T) {
	key, err := base64.StdEncoding.DecodeString(releasePublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		t.Fatalf("invalid built-in key: %v", err)
	}
	sigFile, dataFile := os.Getenv("AGENTTREE_SIG_FILE"), os.Getenv("AGENTTREE_SIG_DATA")
	if sigFile == "" || dataFile == "" {
		t.Skip("no openssl signature supplied")
	}
	sig, errSig := os.ReadFile(sigFile)
	data, errData := os.ReadFile(dataFile)
	if errSig != nil || errData != nil || !ed25519.Verify(key, data, sig) {
		t.Fatalf("openssl signature does not verify: %v %v", errSig, errData)
	}
}

func TestReleaseSizeLimit(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "12345") }))
	defer srv.Close()
	if _, err := releaseGet(context.Background(), srv.Client(), srv.URL, 4); err == nil {
		t.Fatal("accepted oversized asset")
	}
}
