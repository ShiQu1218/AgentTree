package winpath

import "testing"

func TestLocal(t *testing.T) {
	for path, want := range map[string]bool{
		``:                        true,
		`/`:                       true,
		`C:`:                      true,
		`C:\Users\me\project`:     true,
		`C:/Users/me/project`:     true,
		`relative\dir`:            true,
		`C:\work\..\other`:        true,
		`\\attacker.example\x`:    false,
		`//attacker.example/x`:    false,
		`/\attacker.example\x`:    false,
		`\\?\C:\Windows`:          false,
		`\\.\PhysicalDrive0`:      false,
		`\??\C:\Windows`:          false,
		`C:\work\CON`:             false,
		`C:CON`:                   false,
		`C:nul.txt`:               false,
		`C:\work\nul.txt`:         false,
		`C:\work\COM1`:            false,
		`C:\work\LPT²`:            false,
		`C:\work\file.txt:stream`: false,
		`C:\work\trailing.`:       false,
		"C:\\work\\bad\x01name":   false,
		`C:\work\what?`:           false,
	} {
		if got := Local(path); got != want {
			t.Errorf("Local(%q) = %v, want %v", path, got, want)
		}
	}
}
