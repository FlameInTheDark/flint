package workspace

import (
	"strings"
	"testing"

	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"
)

// BenchmarkPaint1080p measures a full frame at production window size
// (editor + minimap, no tree).
func BenchmarkPaint1080p(b *testing.B) {
	line := strings.Repeat("abcdefgh", 10) + " // comment trailing\n"
	buf := editor.NewBuffer("", "bench.go", strings.Repeat(line, 5000))
	hp := headless.New(geometry.SizePixels(1600, 1000))
	appl := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](appl, platform.WindowOptions{Title: "bench1080p"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("bench")
		ws.Measure(w)
		ws.Buffers = []*editor.Buffer{buf}
		ws.Active = 0
		ws.ShowLineNumbers = true
		ws.ensureScrollArrays()
		return *ws
	})
	if err != nil {
		b.Fatal(err)
	}
	handle.Window.SetRootView(handle.View.ID(), func(w *gpui.Window, cx *app.App) gpui.Element {
		return handle.View.Read(cx).Render(&handle, cx, w)
	})
	for i := 0; i < 60; i++ {
		handle.Window.Draw()
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		handle.Window.Draw()
	}
}
