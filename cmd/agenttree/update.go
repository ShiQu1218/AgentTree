package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

func updateSelf() error {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" || runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" || runtime.GOOS == "windows" && runtime.GOARCH != "amd64" {
		return errors.New("no AgentTree release for this OS and architecture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	asset := "agenttree-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		asset += ".exe"
	}
	data, err := downloadUpdate(ctx, &http.Client{Timeout: 2 * time.Minute}, "https://api.github.com", asset, version)
	if err != nil {
		return fmt.Errorf("download update: %w", err)
	}
	if data == nil {
		fmt.Println("AgentTree is already up to date.")
		return nil
	}
	dir, err := os.MkdirTemp("", "agenttree-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	name := "agenttree"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0700); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, path, "install")
	proc.HideWindow(cmd)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// Download and checksum validation are ported from RaspAgent's internal/hub/update.
func downloadUpdate(ctx context.Context, client *http.Client, base, asset, current string) ([]byte, error) {
	raw, err := releaseGet(ctx, client, base+"/repos/ShiQu1218/AgentTree/releases/latest", 2<<20)
	if err != nil {
		return nil, err
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(raw, &release); err != nil {
		return nil, err
	}
	if release.Draft || release.Prerelease || release.Tag == "" {
		return nil, errors.New("no stable release available")
	}
	if release.Tag == current {
		return nil, nil
	}
	var binaryURL, sumsURL string
	for _, a := range release.Assets {
		if a.Name == asset {
			binaryURL = a.URL
		}
		if a.Name == "SHA256SUMS" {
			sumsURL = a.URL
		}
	}
	if binaryURL == "" || sumsURL == "" {
		return nil, errors.New("release is missing this platform's binary or SHA256SUMS")
	}
	sums, err := releaseGet(ctx, client, sumsURL, 1<<20)
	if err != nil {
		return nil, err
	}
	expected := ""
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != asset {
			continue
		}
		hash, err := hex.DecodeString(fields[0])
		if err != nil || len(hash) != sha256.Size || expected != "" {
			return nil, errors.New("invalid SHA-256 checksum entry")
		}
		expected = strings.ToLower(fields[0])
	}
	if expected == "" {
		return nil, errors.New("SHA256SUMS has no entry for " + asset)
	}
	data, err := releaseGet(ctx, client, binaryURL, 256<<20)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("empty update binary")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != expected {
		return nil, errors.New("SHA-256 checksum mismatch")
	}
	return data, nil
}

func releaseGet(ctx context.Context, client *http.Client, raw string, limit int64) ([]byte, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Host == "" || parsed.Fragment != "" {
		return nil, errors.New("release URL must use HTTPS")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	copyClient := *client
	previousCheck := client.CheckRedirect
	copyClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || req.URL.User != nil {
			return errors.New("insecure release redirect")
		}
		if len(via) >= 10 {
			return errors.New("too many release redirects")
		}
		if previousCheck != nil {
			return previousCheck(req, via)
		}
		return nil
	}
	res, err := copyClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release HTTP status %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("release asset exceeds size limit")
	}
	return data, nil
}
