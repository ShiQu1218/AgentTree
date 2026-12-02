// Package ffmpeg installs the immutable FFmpeg runtime embedded in Windows releases.
package ffmpeg

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

var mu sync.Mutex

// Prepare requires no network or PATH changes; development builds may have no payload.
func Prepare() error {
	if len(payload) == 0 {
		return nil
	}
	_, err := bundledPath()
	return err
}
func Path() (string, error) {
	if len(payload) > 0 {
		return bundledPath()
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "ffmpeg.exe")
		if st, e := os.Stat(p); e == nil && !st.IsDir() {
			return p, nil
		}
	}
	return proc.LookPath("ffmpeg")
}
func bundledPath() (string, error) {
	root, err := runtimeRoot(proc.Elevated(), proc.AdminDir, os.UserCacheDir)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return unpack(payload, filepath.Join(root, "ffmpeg", fmt.Sprintf("%x", sum[:8])))
}

// runtimeRoot is where the bundled runtime unpacks. With administrator rights it is the
// administrator-only folder: a copy in the user's profile could be swapped between the check
// in unpack and its start, and would then run elevated.
func runtimeRoot(elevated bool, adminDir, cacheDir func() (string, error)) (string, error) {
	if elevated {
		return adminDir()
	}
	base, err := cacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "AgentTree"), nil
}
func unpack(raw []byte, dir string) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	found := false
	for _, f := range z.File {
		switch f.Name {
		case "ffmpeg.exe", "LICENSE.txt", "README.txt", "NOTICE.txt":
		default:
			return "", fmt.Errorf("unexpected bundled runtime file %q", f.Name)
		}
		if f.Name == "ffmpeg.exe" {
			found = true
		}
		if f.UncompressedSize64 > 256<<20 {
			return "", fmt.Errorf("bundled runtime file exceeds limit")
		}
		// Compare existing bytes to the embedded copy before executing a cached runtime.
		in, e := f.Open()
		if e != nil {
			return "", e
		}
		want, e := io.ReadAll(io.LimitReader(in, 256<<20+1))
		in.Close()
		if e != nil {
			return "", e
		}
		target := filepath.Join(dir, f.Name)
		if have, e := os.ReadFile(target); e == nil && bytes.Equal(have, want) {
			continue
		}
		tmp, e := os.CreateTemp(dir, ".ffmpeg-*")
		if e != nil {
			return "", e
		}
		name := tmp.Name()
		_, e = tmp.Write(want)
		closeErr := tmp.Close()
		if e == nil {
			e = closeErr
		}
		if e == nil {
			e = os.Rename(name, target)
		}
		if e != nil {
			os.Remove(name)
			return "", fmt.Errorf("install bundled runtime: %w", e)
		}
	}
	if !found {
		return "", fmt.Errorf("bundle has no ffmpeg.exe")
	}
	return filepath.Join(dir, "ffmpeg.exe"), nil
}
