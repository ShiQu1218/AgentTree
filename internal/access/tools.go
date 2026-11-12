package access

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ShiQu1218/AgentTree/internal/proctree"
)

const readCap = 10 << 20
const outputCap = 1 << 20

type Args struct {
	Encoding string   `json:"encoding,omitempty"`
	Path     string   `json:"path,omitempty"`
	Content  string   `json:"content,omitempty"`
	Command  string   `json:"command,omitempty"`
	Argv     []string `json:"argv,omitempty"`
	Timeout  int      `json:"timeout,omitempty"`
}

type cappedOutput struct {
	sync.Mutex
	data []byte
}

func (w *cappedOutput) Write(p []byte) (int, error) {
	w.Lock()
	defer w.Unlock()
	left := outputCap - len(w.data)
	if left > len(p) {
		left = len(p)
	}
	w.data = append(w.data, p[:left]...)
	return len(p), nil
}

func (m *Manager) tool(ctx context.Context, name string, a Args) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.Encoding != "" && a.Encoding != "text" && a.Encoding != "base64" {
		return nil, errors.New("Encoding must be text or base64.")
	}
	s := m.Settings()
	if s.Mode == "off" || name == "command_run" && s.Mode != "on" {
		return nil, errors.New("Allow access does not permit this tool.")
	}
	if name == "command_run" {
		if (len(a.Argv) == 0) == (strings.TrimSpace(a.Command) == "") {
			return nil, errors.New("Provide either argv or a shell command.")
		}
		if a.Timeout == 0 {
			a.Timeout = 120
		}
		if a.Timeout < 1 || a.Timeout > 600 {
			return nil, errors.New("Timeout must be between 1 and 600 seconds.")
		}
		command := a.Argv
		if len(command) == 0 {
			command = []string{"/bin/sh", "-c", a.Command}
			if runtime.GOOS == "windows" {
				command = []string{"cmd.exe", "/d", "/s", "/c", a.Command}
			}
		}
		ctx, cancel := context.WithTimeout(ctx, time.Duration(a.Timeout)*time.Second)
		defer cancel()
		var out cappedOutput
		p, err := proctree.Start(ctx, proctree.Spec{Command: command, Dir: a.Path, Stdout: &out, Stderr: &out})
		if err != nil {
			return nil, errors.New("Cannot start command. Check its executable and working folder.")
		}
		err = p.Wait()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("Command timed out or was cancelled: %w", ctx.Err())
		}
		result := map[string]any{"output": string(out.data), "truncated": len(out.data) == outputCap, "success": err == nil}
		return result, nil
	}
	r, path, err := rooted(s, a.Path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	switch name {
	case "files_list":
		f, err := r.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		entries, err := f.ReadDir(-1)
		if err != nil {
			return nil, err
		}
		result := []map[string]any{}
		for _, e := range entries {
			check, _, err := rooted(s, filepath.Join(a.Path, e.Name()))
			if err != nil {
				continue
			}
			check.Close()
			result = append(result, map[string]any{"name": e.Name(), "isDir": e.IsDir()})
		}
		return result, nil
	case "files_read":
		f, err := r.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > readCap {
			return nil, errors.New("Read requires a regular file of at most 10 MiB.")
		}
		data, err := io.ReadAll(io.LimitReader(f, readCap+1))
		if len(data) > readCap {
			return nil, errors.New("File exceeds 10 MiB.")
		}
		if err != nil {
			return nil, err
		}
		if a.Encoding == "base64" {
			return base64.StdEncoding.EncodeToString(data), nil
		}
		if !utf8.Valid(data) {
			return nil, errors.New("This is a binary file. Read it with base64 encoding.")
		}
		return string(data), nil
	case "files_write", "files_delete":
		if path == "." {
			return nil, errPath
		}
		info, err := r.Stat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err == nil && !info.Mode().IsRegular() {
			return nil, errPath
		}
		if name == "files_delete" {
			return nil, r.Remove(path)
		}
		content := []byte(a.Content)
		if a.Encoding == "base64" {
			content, err = base64.StdEncoding.DecodeString(a.Content)
			if err != nil {
				return nil, errors.New("Invalid base64 content.")
			}
		}
		if len(content) > readCap {
			return nil, errors.New("Write exceeds 10 MiB.")
		}
		parent, err := r.OpenRoot(filepath.Dir(path))
		if err != nil {
			return nil, err
		}
		defer parent.Close()
		temp := ".agenttree-" + randomToken() + ".tmp"
		f, err := parent.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		defer parent.Remove(temp)
		_, writeErr := f.Write(content)
		err = errors.Join(writeErr, f.Sync(), f.Close())
		if err != nil {
			return nil, err
		}
		return nil, parent.Rename(temp, filepath.Base(path))
	}
	return nil, errors.New("Unknown access tool.")
}
