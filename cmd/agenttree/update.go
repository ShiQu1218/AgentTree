package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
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
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

func updateSelf(allowDowngrade bool) error {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" || runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" || runtime.GOOS == "windows" && runtime.GOARCH != "amd64" {
		return errors.New("no AgentTree release for this OS and architecture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	asset := "agenttree-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		asset += ".exe"
	}
	key, err := base64.StdEncoding.DecodeString(releasePublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errors.New("invalid built-in release signing key")
	}
	data, err := downloadUpdate(ctx, &http.Client{Timeout: 2 * time.Minute}, "https://api.github.com", asset, version, key, allowDowngrade, os.Stderr)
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

// releasePublicKey verifies SHA256SUMS.sig. The private key is the RELEASE_SIGNING_KEY
// repository secret, so a tampered GitHub release cannot pass for a real one.
const releasePublicKey = "zk4puuQKozY5WTzPT6b+CgtX6FJt2zGzf06yNMfxWAw="

// Download and checksum validation are ported from RaspAgent's internal/hub/update.
// downloadUpdate refuses a release older than current, or one whose SHA256SUMS names no
// version, unless allowDowngrade is set; then it writes a warning to warn instead.
func downloadUpdate(ctx context.Context, client *http.Client, base, asset, current string, key ed25519.PublicKey, allowDowngrade bool, warn io.Writer) ([]byte, error) {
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
	var binaryURL, sumsURL, sigURL string
	for _, a := range release.Assets {
		switch a.Name {
		case asset:
			binaryURL = a.URL
		case "SHA256SUMS":
			sumsURL = a.URL
		case "SHA256SUMS.sig":
			sigURL = a.URL
		}
	}
	if binaryURL == "" || sumsURL == "" || sigURL == "" {
		return nil, errors.New("release is missing this platform's binary, SHA256SUMS or SHA256SUMS.sig")
	}
	sums, err := releaseGet(ctx, client, sumsURL, 1<<20)
	if err != nil {
		return nil, err
	}
	sig, err := releaseGet(ctx, client, sigURL, ed25519.SignatureSize)
	if err != nil {
		return nil, err
	}
	if !ed25519.Verify(key, sums, sig) {
		return nil, errors.New("SHA256SUMS signature is not valid")
	}
	if err := checkReleaseVersion(sums, release.Tag, current, allowDowngrade, warn); err != nil {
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

// releaseVersionLine is the line the release workflow adds to SHA256SUMS before signing it.
// It binds the signature to one release, so an older, validly signed release cannot be
// served as the latest one. Older clients skip it: it has three fields, not two.
// No pre-release suffix: version comparison ignores it, so v1.2.3-rc1 would pass as v1.2.3.
var releaseVersionLine = regexp.MustCompile(`^# agenttree-release (v[0-9]+\.[0-9]+\.[0-9]+)$`)

// signedReleaseVersion returns the version that SHA256SUMS names, or "" when it names
// none or more than one.
func signedReleaseVersion(sums []byte) string {
	found := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if !strings.HasPrefix(line, "# agenttree-release") {
			continue
		}
		m := releaseVersionLine.FindStringSubmatch(line)
		if m == nil || found != "" {
			return ""
		}
		found = m[1]
	}
	return found
}

// checkReleaseVersion compares the signed version, never the unsigned release tag, with
// the running version. Releases signed before the version line existed name no version
// and count as older than any current release.
func checkReleaseVersion(sums []byte, tag, current string, allowDowngrade bool, warn io.Writer) error {
	signed := signedReleaseVersion(sums)
	var problem string
	switch {
	case signed == "":
		problem = "SHA256SUMS names no release version, so it may be an old release"
	case signed != tag:
		return fmt.Errorf("SHA256SUMS is signed for %s, but the release is %s", signed, tag)
	case newerVersion(current, signed):
		problem = fmt.Sprintf("release %s is older than this AgentTree (%s)", signed, current)
	default:
		return nil
	}
	if !allowDowngrade {
		return errors.New(problem + "; run agenttree update " + allowDowngradeFlag + " to install it on purpose")
	}
	fmt.Fprintf(warn, "WARNING: %s; installing it anyway because of %s.\n", problem, allowDowngradeFlag)
	return nil
}

const allowDowngradeFlag = "--allow-downgrade"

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
