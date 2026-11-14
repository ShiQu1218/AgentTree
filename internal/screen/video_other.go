//go:build !windows

package screen

func videoDesktopSize() (int, int, error) { return 0, 0, ErrUnavailable }
