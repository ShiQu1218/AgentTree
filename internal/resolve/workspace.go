// Workspace publishes local folders and browses directory names only.
package resolve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ShiQu1218/AgentTree/internal/graph"
	"github.com/ShiQu1218/AgentTree/internal/winpath"
)

// Rejected before any file system call: opening a UNC path sends the daemon user's NTLM hash to that host.
var errNotLocal = errors.New("Choose a local folder; network and device paths are not allowed.")

type workspaceRuntime struct{ Self string }

type FolderEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
}

type FolderListing struct {
	Path    string        `json:"path"`
	Parent  *string       `json:"parent"`
	Entries []FolderEntry `json:"entries"`
}

type folderEntry = FolderEntry
type folderListing = FolderListing

func (w *workspaceRuntime) Resolve(_ context.Context, r Request) (Result, error) {
	path, _ := r.Node.Fields["path"].(string)
	if !winpath.Local(path) {
		return Result{}, errNotLocal
	}
	info, err := os.Stat(path)
	if err != nil {
		return Result{}, fmt.Errorf("Choose an existing workspace folder: %w", err)
	}
	if !info.IsDir() {
		return Result{}, fmt.Errorf("Workspace path must be a folder.")
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return Result{}, err
	}
	raw, _ := json.Marshal(map[string]string{"machine": w.Self, "path": path})
	return Result{Outputs: map[string]json.RawMessage{"workspace": raw}}, nil
}

func (w *workspaceRuntime) Call(ctx context.Context, _ graph.Node, name string, args json.RawMessage) (json.RawMessage, error) {
	if name != "browse" {
		return nil, fmt.Errorf("Unknown workspace action %q", name)
	}
	var input struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return nil, err
	}
	folder, err := BrowseFolder(ctx, input.Path)
	if err != nil {
		return nil, err
	}
	return json.Marshal(folder)
}

// BrowseFolder lists subdirectories under rawPath, returning filesystem roots on Windows when empty or "/".
func BrowseFolder(ctx context.Context, rawPath string) (FolderListing, error) {
	folder := FolderListing{Entries: []FolderEntry{}}
	if (rawPath == "" || rawPath == "/") && runtime.GOOS == "windows" {
		folder.Path = "/"
		for drive := 'A'; drive <= 'Z'; drive++ {
			name := fmt.Sprintf("%c:", drive)
			if info, err := os.Stat(name + `\`); err == nil && info.IsDir() {
				folder.Entries = append(folder.Entries, FolderEntry{name, true})
			}
		}
		return folder, nil
	}
	if !winpath.Local(rawPath) {
		return FolderListing{}, errNotLocal
	}
	if rawPath == "" {
		rawPath = string(filepath.Separator)
	}
	path, err := filepath.Abs(rawPath)
	if err != nil {
		return FolderListing{}, err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return FolderListing{}, fmt.Errorf("Cannot browse folder: %w", err)
	}
	folder.Path = path
	parent := filepath.Dir(path)
	if parent == path && runtime.GOOS == "windows" {
		parent = "/"
	}
	folder.Parent = &parent
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return FolderListing{}, err
		}
		if strings.HasPrefix(entry.Name(), ".") || hidden(filepath.Join(path, entry.Name())) {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.IsDir() {
			folder.Entries = append(folder.Entries, FolderEntry{entry.Name(), true})
		}
	}
	return folder, nil
}
