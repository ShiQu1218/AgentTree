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
// The signed SHA256SUMS also names its release, so an older, validly signed release
// served as the latest one must be refused too.
func TestDownloadUpdate(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, otherKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	modes := []string{"ok", "same", "checksum", "missing", "empty", "http", "redirect", "status", "badsig", "nosig",
		"legacy", "legacy-allowed", "older", "older-allowed", "tag-mismatch", "two-versions", "dev-current"}
	for _, mode := range modes {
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
			tag, signed, current := "v2.0.0", "v2.0.0", "v1.4.0"
			switch mode {
			case "same":
				current = "v2.0.0"
			case "older", "older-allowed":
				tag, signed = "v1.3.9", "v1.3.9"
			case "tag-mismatch":
				tag = "v2.0.1"
			case "dev-current":
				current = "dev"
			}
			header := "# agenttree-release " + signed + "\n"
			switch mode {
			case "legacy", "legacy-allowed":
				header = ""
			case "two-versions":
				header += "# agenttree-release v9.0.0\n"
			}
			sums := header + fmt.Sprintf("%s  %s\n", sum, asset)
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
					fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"name":"agenttree-linux-arm64","browser_download_url":%q},{"name":"SHA256SUMS","browser_download_url":%q},{"name":%q,"browser_download_url":%q}]}`, tag, scheme+"/binary", base+"/sums", sigName, base+"/sig")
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
			allow := strings.HasSuffix(mode, "-allowed")
			var warnings strings.Builder
			data, err := downloadUpdate(context.Background(), srv.Client(), srv.URL, "agenttree-linux-arm64", current, pub, allow, &warnings)
			switch mode {
			case "ok", "dev-current":
				if err != nil || string(data) != binary || warnings.Len() != 0 {
					t.Fatalf("%q: %v (warnings %q)", data, err, warnings.String())
				}
			case "legacy-allowed", "older-allowed":
				if err != nil || string(data) != binary {
					t.Fatalf("allowed downgrade refused: %q %v", data, err)
				}
				if !strings.Contains(warnings.String(), "WARNING") {
					t.Fatalf("allowed downgrade was not logged: %q", warnings.String())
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

func TestSignedReleaseVersion(t *testing.T) {
	for _, tc := range []struct{ sums, want string }{
		{"# agenttree-release v1.2.3\nabc  agenttree-linux-amd64\n", "v1.2.3"},
		{"abc  agenttree-linux-amd64\n# agenttree-release v1.20.3\n", "v1.20.3"},
		{"# agenttree-release v1.2.3-rc.1\n", ""},
		{"abc  agenttree-linux-amd64\n", ""},
		{"# agenttree-release v1.2\n", ""},
		{"# agenttree-release v1.2.3 extra\n", ""},
		{"# agenttree-release v1.2.3\r\n", ""},
		{"# agenttree-release v1.2.3\n# agenttree-release v1.2.3\n", ""},
	} {
		if got := signedReleaseVersion([]byte(tc.sums)); got != tc.want {
			t.Errorf("signedReleaseVersion(%q) = %q, want %q", tc.sums, got, tc.want)
		}
	}
}

func TestUpdateRejectsUnknownFlag(t *testing.T) {
	if err := dispatch([]string{"update", "--force"}); err == nil {
		t.Fatal("accepted an unknown update flag")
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
