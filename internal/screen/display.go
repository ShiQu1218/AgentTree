package screen

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// ErrUnknownDisplay is returned when a display index does not name a connected monitor.
var ErrUnknownDisplay = errors.New("unknown display")

// Display describes one monitor in virtual-desktop physical pixels. Index 0 is always the primary monitor.
type Display struct {
	Index   int    `json:"index"`
	Name    string `json:"name"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Primary bool   `json:"primary"`
}

// orderDisplays returns a copy ordered primary first, then left-to-right and top-to-bottom, with Index assigned.
func orderDisplays(in []Display) []Display {
	out := make([]Display, len(in))
	copy(out, in)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Primary != b.Primary {
			return a.Primary
		}
		if a.X != b.X {
			return a.X < b.X
		}
		if a.Y != b.Y {
			return a.Y < b.Y
		}
		return a.Name < b.Name
	})
	for i := range out {
		out[i].Index = i
	}
	return out
}

func displayByIndex(ds []Display, index int) (Display, bool) {
	if index < 0 || index >= len(ds) {
		return Display{}, false
	}
	return ds[index], true
}

// virtualBounds is the bounding box of all monitors (the Win32 virtual screen).
func virtualBounds(ds []Display) (x, y, w, h int) {
	if len(ds) == 0 {
		return 0, 0, 0, 0
	}
	minX, minY := ds[0].X, ds[0].Y
	maxX, maxY := ds[0].X+ds[0].Width, ds[0].Y+ds[0].Height
	for _, d := range ds[1:] {
		minX, minY = min(minX, d.X), min(minY, d.Y)
		maxX, maxY = max(maxX, d.X+d.Width), max(maxY, d.Y+d.Height)
	}
	return minX, minY, maxX - minX, maxY - minY
}

// virtualDeskAbsolute maps normalized [0,1] coordinates on d to MOUSEEVENTF_VIRTUALDESK absolute [0,65535]
// coordinates over the bounding box of all displays. Negative-origin monitors map correctly because the
// virtual origin is subtracted first.
func virtualDeskAbsolute(nx, ny float64, d Display, all []Display) (int32, int32) {
	vx, vy, vw, vh := virtualBounds(all)
	return virtualAxis(nx, d.X, d.Width, vx, vw), virtualAxis(ny, d.Y, d.Height, vy, vh)
}

func virtualAxis(v float64, origin, span, vOrigin, vSpan int) int32 {
	if span <= 1 || vSpan <= 1 {
		return 0
	}
	v = math.Min(1, math.Max(0, v))
	px := float64(origin-vOrigin) + v*float64(span-1)
	n := int32(math.Round(px * 65535.0 / float64(vSpan-1)))
	return min(65535, max(0, n))
}

// resolveVideoOutput maps display to the DXGI output index that ddagrab captures. outputs are the desktop
// rectangles of the default adapter's outputs in DXGI order, expressed as Displays.
func resolveVideoOutput(ds []Display, display int, outputs []Display) (Display, int, error) {
	d, ok := displayByIndex(ds, display)
	if !ok {
		return Display{}, 0, ErrUnknownDisplay
	}
	for i, o := range outputs {
		if o.X == d.X && o.Y == d.Y && o.Width == d.Width && o.Height == d.Height {
			return d, i, nil
		}
	}
	return Display{}, 0, fmt.Errorf("GPU video cannot capture display %d on this graphics adapter; use JPEG", display)
}
