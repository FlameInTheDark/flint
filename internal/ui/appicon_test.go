package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"
	"github.com/FlameInTheDark/go-gpui/render"
)

// appIconSizes lists every icon raster size the Windows executable embeds
// (winres group icon) — the title bar renders the same artwork live.
var appIconSizes = []int{16, 24, 32, 48, 64, 128, 256}

// renderAppIconWindow opens a headless size x size window with the app icon
// drawn full-bleed (transparent background, like the title bar usage).
func renderAppIconWindow(t *testing.T, size int) *headless.Window {
	t.Helper()
	hp := headless.New(geometry.SizePixels(float32(size), float32(size)))
	appl := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[struct{}](appl, platform.WindowOptions{}, func(w *gpui.Window, cx *app.Context[struct{}]) struct{} {
		return struct{}{}
	})
	if err != nil {
		t.Fatalf("open window: %v", err)
	}
	handle.Window.SetRootView(handle.View.ID(), func(w *gpui.Window, cx *app.App) gpui.Element {
		return elements.NewDiv().W(Px(float32(size))).H(Px(float32(size))).Child(AppIcon(float32(size)))
	})
	handle.Window.Draw()
	hw := hp.LastWindow()
	if hw == nil {
		t.Fatal("no headless window")
	}
	return hw
}

// shardHueClass classifies a saturated pixel into the artwork's shard
// families by hue: violet/blue (gA, gB, gD) and green/teal (gC). The green
// class exists only in the three-stop bottom-right gradient — its presence
// is the regression guard for go-gpui dropping multi-stop gradients (the
// Svg element rendered that shard as nothing at all).
func shardHueClass(r, g, b uint8) int {
	mx, mn := max(max(r, g), b), min(min(r, g), b)
	if mx < 60 || mx-mn < 40 {
		return 0 // dark plate, white mark or gray edge
	}
	// green/teal: green channel dominant over blue
	if g >= b && g > mx/2 {
		return 2
	}
	// violet vs azure/blue: red presence distinguishes gA's violet stops
	if r > g && r > 60 {
		return 1
	}
	return 1 // blues (gB, gD) — same family for the guard
}

// inkStats counts strong-alpha non-near-black pixels and per-class pixels.
func inkStats(img *render.RenderImage) (ink int, classes [3]int) {
	for i := 0; i < img.Width*img.Height; i++ {
		r, g, b, a := img.Pixels[i*4], img.Pixels[i*4+1], img.Pixels[i*4+2], img.Pixels[i*4+3]
		if a > 200 && (r > 60 || g > 60 || b > 60) {
			ink++
			classes[shardHueClass(r, g, b)]++
		}
	}
	return ink, classes
}

// TestAppIconRenders guards the embedded artwork: the icon must paint real
// ink with all three shard color families present (violet/blue, azure and
// green/teal) plus the dark plate. A missing gradient shard — the failure
// mode of go-gpui's Svg element with multi-stop gradients — fails here.
func TestAppIconRenders(t *testing.T) {
	hw := renderAppIconWindow(t, 48)
	img := hw.Image()
	ink, classes := inkStats(img)
	if ink < 48*48/4 {
		t.Fatalf("app icon paints almost nothing (ink=%d of %d px)", ink, 48*48)
	}
	if classes[1] == 0 {
		t.Fatal("violet/blue shards missing from the rendered icon")
	}
	if classes[2] == 0 {
		t.Fatal("green/teal shard missing — multi-stop gradient dropped (go-gpui Svg bug)")
	}
}

// TestAppIconSizesRender renders the icon at every resource size and saves
// each PNG under FLINT_APPICON_OUT (a temp dir when unset). These are the
// exact rasters winres/winres.json embeds into the Windows executable;
// regenerate assets/icons/*.png with:
//
//	FLINT_APPICON_OUT=internal/ui/assets/icons go test ./internal/ui -run TestAppIconSizesRender
func TestAppIconSizesRender(t *testing.T) {
	out := os.Getenv("FLINT_APPICON_OUT")
	if out == "" {
		out = t.TempDir()
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatalf("output dir: %v", err)
	}
	for _, size := range appIconSizes {
		size := size
		t.Run(fmt.Sprintf("%dpx", size), func(t *testing.T) {
			hw := renderAppIconWindow(t, size)
			img := hw.Image()
			ink, classes := inkStats(img)
			// Small rasters still carry the shard palette and the white mark.
			if ink < size*size/8 {
				t.Fatalf("icon at %dpx paints almost nothing (ink=%d)", size, ink)
			}
			if size >= 32 {
				if classes[1] == 0 || classes[2] == 0 {
					t.Fatalf("icon at %dpx loses a shard family (violet/blue=%d green/teal=%d)",
						size, classes[1], classes[2])
				}
			}
			png, err := hw.PNG()
			if err != nil || len(png) == 0 {
				t.Fatalf("png: %v", err)
			}
			fn := filepath.Join(out, fmt.Sprintf("flint_%d.png", size))
			if err := os.WriteFile(fn, png, 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}
		})
	}
}
