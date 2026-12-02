//go:build !windows

package install

import "errors"

var errElevationUnsupported = errors.New("elevated mode is only available on Windows")

// ElevatedModeEnabled is always false outside Windows.
func ElevatedModeEnabled() bool { return false }

// ProcessElevated is always false outside Windows; only Windows has UIPI to lift.
func ProcessElevated() bool { return false }

// ElevationState reports that elevated mode is unsupported outside Windows.
func ElevationState() ElevationStatus { return ElevationStatus{} }

// CanElevate always fails outside Windows.
func CanElevate() error { return errElevationUnsupported }

// EnableElevatedMode always fails outside Windows.
func EnableElevatedMode() error { return errElevationUnsupported }

// DisableElevatedMode always fails outside Windows.
func DisableElevatedMode() error { return errElevationUnsupported }

// RunAsAdmin always fails outside Windows.
func RunAsAdmin(string, ...string) error { return errElevationUnsupported }

// StartUnelevated always fails outside Windows.
func StartUnelevated(string) error { return errElevationUnsupported }

// SpawnDetached always fails outside Windows.
func SpawnDetached(string, ...string) error { return errElevationUnsupported }

// prepareElevated has nothing to do outside Windows.
func prepareElevated(string) error { return nil }
