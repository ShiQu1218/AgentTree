package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeAgentTreeEnv turns the test binary into a stand-in for agenttree, so the install
// scripts can run end to end without installing anything: "version" prints
// AGENTTREE_FAKE_VERSION and "install" records itself in the marker file.
const fakeAgentTreeEnv = "AGENTTREE_FAKE_MARKER"

func TestMain(m *testing.M) {
	if marker := os.Getenv(fakeAgentTreeEnv); marker != "" && len(os.Args) == 2 {
		switch os.Args[1] {
		case "version":
			fmt.Println(os.Getenv("AGENTTREE_FAKE_VERSION"))
			os.Exit(0)
		case "install":
			if err := os.WriteFile(marker, []byte("installed"), 0o600); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// rollbackCase is one run of an install script against a signed release.
type rollbackCase struct {
	name      string
	installed string // "" means nothing is installed yet
	release   string // "" means a legacy SHA256SUMS without a version line
	allow     bool
	installs  bool
	warns     bool
}

var rollbackCases = []rollbackCase{
	{name: "fresh", release: "v2.0.0", installs: true},
	{name: "upgrade", installed: "v1.4.0", release: "v2.0.0", installs: true},
	{name: "reinstall", installed: "v2.0.0", release: "v2.0.0", installs: true},
	{name: "dev build installed", installed: "dev", release: "v1.0.0", installs: true},
	{name: "older", installed: "v2.0.0", release: "v1.10.0"},
	{name: "older allowed", installed: "v2.0.0", release: "v1.10.0", allow: true, installs: true, warns: true},
	{name: "legacy", release: ""},
	{name: "pre-release suffix", installed: "v2.0.0", release: "v2.0.0-rc1"},
	{name: "legacy over install", installed: "v1.0.0", release: ""},
	{name: "legacy allowed", installed: "v2.0.0", release: "", allow: true, installs: true, warns: true},
}

// signedRelease writes the release assets into dir: each binary, SHA256SUMS (with the
// version line unless version is "") and its signature by priv.
func signedRelease(t *testing.T, dir string, priv ed25519.PrivateKey, version string, binaries map[string][]byte) {
	t.Helper()
	var sums strings.Builder
	if version != "" {
		sums.WriteString("# agenttree-release " + version + "\n")
	}
	for name, data := range binaries {
		writeFile(t, dir, name, data)
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(data), name)
	}
	writeFile(t, dir, "SHA256SUMS", []byte(sums.String()))
	writeFile(t, dir, "SHA256SUMS.sig", ed25519.Sign(priv, []byte(sums.String())))
}

func checkRollbackRun(t *testing.T, tc rollbackCase, marker string, out []byte, err error) {
	t.Helper()
	_, statErr := os.Stat(marker)
	installed := statErr == nil
	if installed != tc.installs || (err == nil) != tc.installs {
		t.Fatalf("installed=%v err=%v, want installed=%v:\n%s", installed, err, tc.installs, out)
	}
	if strings.Contains(string(out), "WARNING") != tc.warns {
		t.Fatalf("warning printed=%v, want %v:\n%s", !tc.warns, tc.warns, out)
	}
}

func TestInstallShRefusesRollback(t *testing.T) {
	// install.sh is for Linux only; under Git Bash the script's MSYS temp paths reach a
	// native openssl the CI runner resolves differently, so run the whole script on Linux.
	if runtime.GOOS == "windows" {
		t.Skip("install.sh runs on Linux only")
	}
	sh, errSh := exec.LookPath("sh")
	_, errSSL := exec.LookPath("openssl")
	_, errSum := exec.LookPath("sha256sum")
	if errSh != nil || errSSL != nil || errSum != nil {
		t.Skip("sh, openssl or sha256sum not available")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	script := withTestKey(t, readScript(t, "install.sh"), pemBody(t, releaseKeyBytes(t)), pemBody(t, pub))
	fakeBinary := []byte("#!/bin/sh\n[ \"$1\" = install ] && echo installed > \"$" + fakeAgentTreeEnv + "\"\n")
	for _, tc := range rollbackCases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			release := filepath.Join(root, "release")
			bin := filepath.Join(root, "bin")
			home := filepath.Join(root, "home")
			for _, d := range []string{release, bin, filepath.Join(home, ".local", "bin")} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			signedRelease(t, release, priv, tc.release, map[string][]byte{"agenttree-linux-amd64": fakeBinary, "agenttree-linux-arm64": fakeBinary})
			// curl stand-in: serve each URL's file name from the release folder.
			writeExecutable(t, bin, "curl", "#!/bin/sh\nurl=; out=\nwhile [ $# -gt 0 ]; do case \"$1\" in -o) out=$2; shift 2 ;; -*) shift ;; *) url=$1; shift ;; esac; done\ncp \"$RELEASE_DIR/${url##*/}\" \"$out\"\n")
			if tc.installed != "" {
				writeExecutable(t, filepath.Join(home, ".local", "bin"), "agenttree", "#!/bin/sh\necho "+tc.installed+"\n")
			}
			marker := filepath.Join(root, "marker")
			scriptFile := writeFile(t, root, "install.sh", []byte(script))
			cmd := exec.Command(sh, filepath.ToSlash(scriptFile))
			cmd.Env = append(os.Environ(),
				"HOME="+filepath.ToSlash(home),
				"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"RELEASE_DIR="+filepath.ToSlash(release),
				fakeAgentTreeEnv+"="+filepath.ToSlash(marker),
				"AGENTTREE_ALLOW_DOWNGRADE="+allowValue(tc.allow))
			out, err := cmd.CombinedOutput()
			checkRollbackRun(t, tc, marker, out, err)
		})
	}
}

func TestInstallPs1RefusesRollback(t *testing.T) {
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
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fake, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	script := withTestKey(t, readScript(t, "install.ps1"), releasePublicKey, base64.StdEncoding.EncodeToString(pub))
	// Serve downloads from the release folder instead of the network, then run the whole script.
	const harness = `param($Script, $ReleaseDir)
function Invoke-WebRequest { param([switch]$UseBasicParsing, $Uri, $OutFile) Copy-Item -LiteralPath (Join-Path $ReleaseDir ($Uri -split '/')[-1]) -Destination $OutFile }
. $Script`
	for _, tc := range rollbackCases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			release := filepath.Join(root, "release")
			local := filepath.Join(root, "local")
			if err := os.MkdirAll(release, 0o755); err != nil {
				t.Fatal(err)
			}
			signedRelease(t, release, priv, tc.release, map[string][]byte{"agenttree-windows-amd64.exe": fake})
			if err := os.Chmod(filepath.Join(release, "agenttree-windows-amd64.exe"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.installed != "" {
				if err := os.MkdirAll(filepath.Join(local, "AgentTree"), 0o755); err != nil {
					t.Fatal(err)
				}
				writeExecutable(t, filepath.Join(local, "AgentTree"), "agenttree.exe", string(fake))
			}
			marker := filepath.Join(root, "marker")
			scriptFile := writeFile(t, root, "install.ps1", []byte(script))
			harnessFile := writeFile(t, root, "harness.ps1", []byte(harness))
			cmd := exec.Command(shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", harnessFile, scriptFile, release)
			cmd.Env = append(envWithout("PSModulePath"),
				"LOCALAPPDATA="+local,
				fakeAgentTreeEnv+"="+marker,
				"AGENTTREE_FAKE_VERSION="+tc.installed,
				"AGENTTREE_ALLOW_DOWNGRADE="+allowValue(tc.allow))
			out, err := cmd.CombinedOutput()
			checkRollbackRun(t, tc, marker, out, err)
		})
	}
}

// The release workflow must put the version line into SHA256SUMS before signing it.
func TestReleaseWorkflowSignsVersion(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	wf := string(data)
	line, sign := strings.Index(wf, `echo "# agenttree-release $VERSION"`), strings.Index(wf, "openssl pkeyutl -sign")
	if line < 0 || sign < 0 || line > sign {
		t.Fatal("release.yml must write the agenttree-release version line into SHA256SUMS before signing it")
	}
}

// envWithout drops a variable, such as a PSModulePath inherited from PowerShell 7 that
// would hide Windows PowerShell's own modules.
func envWithout(name string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), strings.ToUpper(name)+"=") {
			env = append(env, kv)
		}
	}
	return env
}

func allowValue(allow bool) string {
	if allow {
		return "1"
	}
	return ""
}

func releaseKeyBytes(t *testing.T) ed25519.PublicKey {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(releasePublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// pemBody is the base64 line of key's PKIX PEM, as install.sh embeds it.
func pemBody(t *testing.T, key ed25519.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

func withTestKey(t *testing.T, script, real, test string) string {
	t.Helper()
	if strings.Count(script, real) != 1 {
		t.Fatal("script does not embed the release key exactly once")
	}
	return strings.Replace(script, real, test, 1)
}

func writeExecutable(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}
