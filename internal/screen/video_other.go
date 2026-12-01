//go:build !windows

package screen

func videoDesktopSize(int) (int, int, int, error) { return 0, 0, 0, ErrUnavailable }
