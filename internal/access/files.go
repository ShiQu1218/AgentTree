package access

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

var errPath = errors.New("Choose a regular file or folder inside an allowed folder.")

// Ported from RaspAgent winfiles: resolve junctions as well as symbolic links.
func canonical(path string) (string, error) {
	for range 255 {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			path = resolved
		}
		found := false
		for parent := path; parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
			target, linkErr := os.Readlink(parent)
			if linkErr != nil {
				continue
			}
			suffix, relErr := filepath.Rel(parent, path)
			if relErr != nil {
				return "", relErr
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(parent), target)
			}
			path, found = filepath.Join(target, suffix), true
			break
		}
		if !found {
			return resolved, err
		}
	}
	return "", errPath
}

func validPath(path string) bool {
	if path == "" || !utf8.ValidString(path) || strings.ContainsRune(path, 0) {
		return false
	}
	if runtime.GOOS != "windows" {
		return true
	}
	if strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, `\??\`) {
		return false
	}
	for i, c := range path {
		if c < 32 || strings.ContainsRune(`<>"|?*`, c) || c == ':' && i != 1 {
			return false
		}
	}
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == "." || part == ".." {
			continue
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CONIN$" || base == "CONOUT$" ||
			(len([]rune(base)) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && strings.ContainsRune("123456789¹²³", []rune(base)[3])) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

func deepest(path string) (string, error) {
	suffix := ""
	for {
		resolved, err := canonical(path)
		if err == nil {
			return filepath.Join(resolved, suffix), nil
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(path) == path {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(path), suffix)
		path = filepath.Dir(path)
	}
}

func rooted(s Settings, path string) (*os.Root, string, error) {
	if !validPath(path) {
		return nil, "", errPath
	}
	full, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	full, err = deepest(full)
	if err != nil {
		return nil, "", err
	}
	roots := s.Folders
	if s.Mode == "on" {
		roots = []string{filepath.VolumeName(full) + string(filepath.Separator)}
	}
	for _, base := range roots {
		// Resolve the folder like the path, or a link or 8.3 name in it never matches.
		base, err = deepest(filepath.Clean(base))
		if err != nil {
			continue
		}
		checkBase, checkFull := base, full
		if runtime.GOOS == "windows" {
			checkBase, checkFull = strings.ToLower(base), strings.ToLower(full)
		}
		rel, err := filepath.Rel(checkBase, checkFull)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		// Keep the original spelling for case-sensitive Windows directories.
		rel, err = filepath.Rel(base, full)
		if err != nil {
			continue
		}
		r, err := os.OpenRoot(base)
		return r, rel, err
	}
	return nil, "", errPath
}
