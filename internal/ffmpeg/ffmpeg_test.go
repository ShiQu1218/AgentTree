package ffmpeg

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestUnpackRuntimeRepairsCacheAndRejectsTraversal(t *testing.T) {
	bundle := func(name string) []byte {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		f, _ := z.Create(name)
		f.Write([]byte("runtime"))
		z.Close()
		return b.Bytes()
	}
	dir := t.TempDir()
	raw := bundle("ffmpeg.exe")
	path, err := unpack(raw, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = unpack(raw, dir); err != nil {
		t.Fatal(err)
	}
	have, _ := os.ReadFile(path)
	if string(have) != "runtime" {
		t.Fatal("cache not repaired")
	}
	if _, err = unpack(bundle("../escape.exe"), dir); err == nil {
		t.Fatal("accepted archive traversal")
	}
	if _, err = os.Stat(filepath.Join(dir, "..", "escape.exe")); err == nil {
		t.Fatal("escaped runtime directory")
	}
}
func TestEmbeddedRuntimeWhenPresent(t *testing.T) {
	if len(payload) == 0 {
		t.Skip("development build without ffmpeg_bundle")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(p); err != nil || st.Size() < 1024 {
		t.Fatalf("missing embedded FFmpeg: %v", err)
	}
	for _, args := range [][]string{{"-hide_banner", "-filters"}, {"-hide_banner", "-encoders"}} {
		out, err := exec.Command(p, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("offline runtime cannot start: %v", err)
		}
		want := "ddagrab"
		if args[1] == "-encoders" {
			want = "h264_nvenc"
		}
		if !bytes.Contains(out, []byte(want)) {
			t.Fatalf("runtime missing %s", want)
		}
	}
}

func TestRuntimeRootUsesAdminFolderWhenElevated(t *testing.T) {
	admin := func() (string, error) { return `C:\Program Files\AgentTree`, nil }
	cache := func() (string, error) { return `C:\Users\me\AppData\Local`, nil }
	for _, tc := range []struct {
		elevated bool
		want     string
	}{
		{true, `C:\Program Files\AgentTree`},
		{false, filepath.Join(`C:\Users\me\AppData\Local`, "AgentTree")},
	} {
		got, err := runtimeRoot(tc.elevated, admin, cache)
		if err != nil || got != tc.want {
			t.Fatalf("elevated=%v: root = %q, %v, want %q", tc.elevated, got, err, tc.want)
		}
	}
	failing := func() (string, error) { return "", errors.New("no Program Files") }
	if _, err := runtimeRoot(true, failing, cache); err == nil {
		t.Fatal("an elevated process must not fall back to the user's profile")
	}
}
