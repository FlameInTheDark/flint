package workspace_test

import (
	"os"
	"testing"

	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"

	"github.com/FlameInTheDark/flint/internal/ui"
	"github.com/FlameInTheDark/flint/internal/workspace"
)

// TestVisualOpencodeSceneScaled renders the OpenCode scene at 1.5x
// window scale (the real-app HiDPI condition): the tall frame pins
// the scaled layout — solid alt-screen background, aligned logo
// pixels, clean input box (review shot in /tmp/render).
func TestVisualOpencodeSceneScaled(t *testing.T) {
	capture, err := os.ReadFile("../terminal/testdata/opencode_2_4_1_startup.bin")
	if err != nil {
		t.Skipf("opencode capture missing: %v", err)
	}
	hp := headless.New(geometry.SizePixels(1000, 650))
	appl := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[workspace.Workspace](appl, platform.WindowOptions{Title: "opencode-scaled", ScaleFactor: 1.5},
		func(w *gpui.Window, cx *app.Context[workspace.Workspace]) workspace.Workspace {
			ws := workspace.New("opencode-scaled")
			ws.Measure(w)
			ws.TermSync = true
			ws.Buffers = workspace.BenchBuffers()
			ws.ShowTerminal = true
			ws.Term = newTestTerminal(t)
			w.Focus(ws.FocusTerminal)
			return *ws
		})
	if err != nil {
		t.Fatal(err)
	}
	handle.Window.SetRootView(handle.View.ID(), func(w *gpui.Window, cx *app.App) gpui.Element {
		v := handle.View.Read(cx)
		return v.Render(&handle, cx, w)
	})
	handle.Window.Draw()
	ws := handle.View.Read(appl.App)
	ws.Term.Inject(string(capture))
	handle.Window.Draw()
	shot(t, hp, "/tmp/render", "terminal_opencode_scaled.png")

	hw := hp.LastWindow()
	termH, _ := handle.View.Read(appl.App).DebugPanelSizes()
	topY := 650.0 - ui.StatusHeight - termH
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(500, topY+2)})
	hw.DispatchInput(platform.MouseMoveEvent{Position: geometry.PointPixels(500, topY-300), PressedButton: btnPtr(platform.ButtonLeft)})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(500, topY-300)})
	handle.Window.Draw()
	shot(t, hp, "/tmp/render", "terminal_opencode_scaled_tall.png")
}
