package screen

import "testing"

func TestOrderDisplaysPutsPrimaryFirstThenByPosition(t *testing.T) {
	got := orderDisplays([]Display{
		{Name: "right", X: 1920, Width: 1920, Height: 1080},
		{Name: "left", X: -1920, Width: 1920, Height: 1080},
		{Name: "primary", X: 0, Width: 1920, Height: 1080, Primary: true},
		{Name: "above", X: 0, Y: -1080, Width: 1920, Height: 1080},
	})
	want := []string{"primary", "left", "above", "right"}
	for i, name := range want {
		if got[i].Name != name || got[i].Index != i {
			t.Fatalf("display %d = %+v, want %s", i, got[i], name)
		}
	}
}

func TestVirtualDeskAbsoluteMapsNegativeOriginMonitors(t *testing.T) {
	all := orderDisplays([]Display{
		{Name: "primary", X: 0, Y: 0, Width: 1920, Height: 1080, Primary: true},
		{Name: "left", X: -1920, Y: 0, Width: 1920, Height: 1080},
		{Name: "above", X: 0, Y: -1080, Width: 1920, Height: 1080},
	})
	// Virtual screen spans x -1920..1919 and y -1080..1079.
	cases := []struct {
		name         string
		display      int
		nx, ny       float64
		wantX, wantY int32
	}{
		{"primary top-left", 0, 0, 0, 32768, 32768},
		{"primary bottom-right", 0, 1, 1, 65535, 65535},
		{"left top-left is the virtual origin x", 1, 0, 0, 0, 32768},
		{"left bottom-right ends at the primary boundary", 1, 1, 1, 32767, 65535},
		{"above top-left is the virtual origin y", 2, 0, 0, 32768, 0},
		{"above bottom-right ends at the primary boundary", 2, 1, 1, 65535, 32767},
	}
	for _, c := range cases {
		x, y := virtualDeskAbsolute(c.nx, c.ny, all[c.display], all)
		// One virtual pixel spans ~17 absolute units here, so allow a pixel of rounding.
		if abs32(x-c.wantX) > 20 || abs32(y-c.wantY) > 20 {
			t.Errorf("%s: got (%d,%d), want (%d,%d)", c.name, x, y, c.wantX, c.wantY)
		}
	}
}

func TestVirtualDeskAbsoluteSingleMonitorMatchesLegacyMapping(t *testing.T) {
	all := []Display{{Index: 0, X: 0, Y: 0, Width: 1920, Height: 1080, Primary: true}}
	x, y := virtualDeskAbsolute(0.5, 1, all[0], all)
	if x != 32768 || y != 65535 {
		t.Fatalf("got (%d,%d), want (32768,65535)", x, y)
	}
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func TestResolveVideoOutputMatchesDesktopCoordinates(t *testing.T) {
	ds := orderDisplays([]Display{
		{X: 0, Y: 0, Width: 2560, Height: 1440, Primary: true},
		{X: 2560, Y: 0, Width: 1920, Height: 1080},
	})
	// DXGI lists the secondary output first.
	outputs := []Display{{X: 2560, Y: 0, Width: 1920, Height: 1080}, {X: 0, Y: 0, Width: 2560, Height: 1440}}
	if _, idx, err := resolveVideoOutput(ds, 0, outputs); err != nil || idx != 1 {
		t.Fatalf("primary -> output %d, err %v", idx, err)
	}
	if _, idx, err := resolveVideoOutput(ds, 1, outputs); err != nil || idx != 0 {
		t.Fatalf("secondary -> output %d, err %v", idx, err)
	}
	if _, _, err := resolveVideoOutput(ds, 1, outputs[1:]); err == nil {
		t.Fatal("display on another adapter must be refused")
	}
	if _, _, err := resolveVideoOutput(ds, 5, outputs); err != ErrUnknownDisplay {
		t.Fatalf("err = %v, want ErrUnknownDisplay", err)
	}
}
