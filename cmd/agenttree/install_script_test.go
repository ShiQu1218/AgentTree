package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The install scripts carry their own copy of the release key, so they never have to
// trust (or run) anything they downloaded before the signature checks out.
func TestInstallScriptsEmbedReleaseKey(t *testing.T) {
	key, err := base64.StdEncoding.DecodeString(releasePublicKey)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(ed25519.PublicKey(key))
	if err != nil {
		t.Fatal(err)
	}
	sh := readScript(t, "install.sh")
	if !strings.Contains(sh, base64.StdEncoding.EncodeToString(der)) {
		t.Error("install.sh does not embed the release public key")
	}
	if !strings.Contains(readScript(t, "install.ps1"), releasePublicKey) {
		t.Error("install.ps1 does not embed the release public key")
	}
}

type signatureCase struct {
	name  string
	data  []byte
	sig   []byte
	key   ed25519.PublicKey
	valid bool
}

func signatureCases(t *testing.T) []signatureCase {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("0123abcd  agenttree-linux-amd64\n")
	sig := ed25519.Sign(priv, data)
	badS := append([]byte(nil), sig...)
	badS[40] ^= 1
	// s + L is the same signature in a non-canonical form; RFC 8032 requires rejecting it.
	order, _ := new(big.Int).SetString("7237005577332262213973186563042994240857116359379907606001950938285454250989", 10)
	sPlusL := new(big.Int).Add(new(big.Int).SetBytes(reversed(sig[32:])), order)
	malleable := append(append([]byte(nil), sig[:32]...), reversed(sPlusL.FillBytes(make([]byte, 32)))...)
	return []signatureCase{
		{"valid", data, sig, pub, true},
		{"non-canonical s", data, malleable, pub, false},
		{"tampered data", []byte("9999abcd  agenttree-linux-amd64\n"), sig, pub, false},
		{"other key", data, sig, otherPub, false},
		{"tampered signature", data, badS, pub, false},
		{"short signature", data, sig[:63], pub, false},
	}
}

func TestInstallShVerifiesSignature(t *testing.T) {
	sh, errSh := exec.LookPath("sh")
	_, errSSL := exec.LookPath("openssl")
	if errSh != nil || errSSL != nil {
		t.Skip("sh or openssl not available")
	}
	fn := extractScriptFunction(t, readScript(t, "install.sh"), `(?ms)^verify_signature\(\) \{.*?^\}`)
	for _, tc := range signatureCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			der, err := x509.MarshalPKIXPublicKey(tc.key)
			if err != nil {
				t.Fatal(err)
			}
			keyFile := writeFile(t, dir, "key.pem", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
			dataFile := writeFile(t, dir, "SHA256SUMS", tc.data)
			sigFile := writeFile(t, dir, "SHA256SUMS.sig", tc.sig)
			out, err := exec.Command(sh, "-c", fn+"\nverify_signature \"$1\" \"$2\" \"$3\"", "sh", keyFile, dataFile, sigFile).CombinedOutput()
			if (err == nil) != tc.valid {
				t.Fatalf("verify_signature returned %v, want valid=%v: %s", err, tc.valid, out)
			}
		})
	}
}

func TestInstallPs1VerifiesSignature(t *testing.T) {
	shell := ""
	for _, name := range []string{"powershell", "pwsh"} {
		if path, err := exec.LookPath(name); err == nil {
			shell = path
			break
		}
	}
	if shell == "" {
		t.Skip("PowerShell not available")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	// Load only the verifier from the script; running the whole script would install AgentTree.
	const harness = `param($Script, $Key, $Data, $Sig)
$ErrorActionPreference = 'Stop'
$ast = [System.Management.Automation.Language.Parser]::ParseFile($Script, [ref]$null, [ref]$null)
$fn = $ast.Find({ param($n) $n -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq 'Test-Ed25519Signature' }, $true)
if (-not $fn) { throw 'Test-Ed25519Signature not found' }
. ([ScriptBlock]::Create($fn.Extent.Text))
if ((Test-Ed25519Signature ([Convert]::FromBase64String($Key)) ([IO.File]::ReadAllBytes($Data)) ([IO.File]::ReadAllBytes($Sig))) -eq $true) { exit 0 }
exit 3`
	harnessFile := writeFile(t, t.TempDir(), "harness.ps1", []byte(harness))
	for _, tc := range signatureCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dataFile := writeFile(t, dir, "SHA256SUMS", tc.data)
			sigFile := writeFile(t, dir, "SHA256SUMS.sig", tc.sig)
			out, err := exec.Command(shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", harnessFile,
				script, base64.StdEncoding.EncodeToString(tc.key), dataFile, sigFile).CombinedOutput()
			exit, ok := err.(*exec.ExitError)
			switch {
			case err == nil && tc.valid:
			case ok && exit.ExitCode() == 3 && !tc.valid:
			default:
				t.Fatalf("Test-Ed25519Signature returned %v, want valid=%v: %s", err, tc.valid, out)
			}
		})
	}
}

// The scripts must refuse before they read a checksum from SHA256SUMS or run the download.
func TestInstallScriptsVerifyBeforeTrusting(t *testing.T) {
	for _, tc := range []struct{ script, verify, checksum, run string }{
		{"install.sh", "if ! verify_signature ", `expected="$(awk`, `"$dir/agenttree" install`},
		{"install.ps1", "if ((Test-Ed25519Signature ", "$line = Get-Content $sums", "& $exe install"},
	} {
		s := readScript(t, tc.script)
		v, c, r := strings.Index(s, tc.verify), strings.Index(s, tc.checksum), strings.Index(s, tc.run)
		if v < 0 || c < 0 || r < 0 || !(v < c && c < r) {
			t.Errorf("%s: signature check at %d must come before checksum at %d and install at %d", tc.script, v, c, r)
		}
	}
}

func reversed(b []byte) []byte {
	out := make([]byte, len(b))
	for i, v := range b {
		out[len(b)-1-i] = v
	}
	return out
}

func readScript(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func extractScriptFunction(t *testing.T, script, pattern string) string {
	t.Helper()
	fn := regexp.MustCompile(pattern).FindString(script)
	if fn == "" {
		t.Fatalf("no match for %s", pattern)
	}
	return fn
}

func writeFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
