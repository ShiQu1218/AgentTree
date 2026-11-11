package session

import "golang.org/x/sys/windows"

func consoleSize() (int, int) {
	h, _ := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE)
	var info windows.ConsoleScreenBufferInfo
	_ = windows.GetConsoleScreenBufferInfo(h, &info)
	return int(info.Window.Right - info.Window.Left + 1), int(info.Window.Bottom - info.Window.Top + 1)
}
func processAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	state, _ := windows.WaitForSingleObject(h, 0)
	return state == uint32(windows.WAIT_TIMEOUT)
}
