//go:build windows

package screen

import "testing"

func TestListDisplaysReportsPrimaryFirst(t *testing.T) {
	ds := ListDisplays()
	if len(ds) == 0 {
		t.Skip("no desktop session")
	}
	if !ds[0].Primary || ds[0].Index != 0 || ds[0].Width <= 0 || ds[0].Height <= 0 {
		t.Fatalf("display 0 = %+v", ds[0])
	}
	t.Logf("displays: %+v", ds)
}

// On a single-monitor desktop the primary must map to a DXGI output; DPI virtualization would break the match.
func TestVideoDesktopSizeMatchesPrimaryOnSingleMonitor(t *testing.T) {
	ds := ListDisplays()
	if len(ds) != 1 {
		t.Skip("needs exactly one monitor")
	}
	w, h, out, err := videoDesktopSize(0)
	if err != nil {
		t.Fatal(err)
	}
	if w != ds[0].Width || h != ds[0].Height || out != 0 {
		t.Fatalf("videoDesktopSize = %dx%d output %d, want %dx%d output 0", w, h, out, ds[0].Width, ds[0].Height)
	}
	if _, _, _, err := videoDesktopSize(1); err == nil {
		t.Fatal("display 1 accepted on a single monitor")
	}
}
