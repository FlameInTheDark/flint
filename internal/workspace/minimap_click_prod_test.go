package workspace_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"

	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/workspace"
)

func openBigWindow(t *testing.T, content string) (*headless.Platform, *gpui.WindowHandle[workspace.Workspace], *app.App) {
	t.Helper()
	hp := headless.New(geometry.SizePixels(1600, 1000))
	appl := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[workspace.Workspace](appl, platform.WindowOptions{Title: "big"},
		func(w *gpui.Window, cx *app.Context[workspace.Workspace]) workspace.Workspace {
			ws := workspace.New("big")
			ws.SetScrolls(0)
			ws.Buffers = []*editor.Buffer{editor.NewBuffer("", "big.go", content)}
			ws.Measure(w)
			w.Focus(ws.FocusEditor)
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
	return hp, &handle, appl.App
}

// contentTopOf reproduces the rail's miniature top offset for a scroll
// position (the editor's render mapping: progress times the lines beyond
// the rail's capacity).
func contentTopOf(scroll, total, visible, railCapacity int) float32 {
	maxScroll := total - visible
	if maxScroll <= 0 {
		return 0
	}
	progress := float32(min(max(scroll, 0), maxScroll)) / float32(maxScroll)
	return progress * float32(max(0, total-railCapacity))
}

// TestMinimapClickRoundTripProduction pins the minimap click contract on a
// tall document: pressing and releasing (no drag) OUTSIDE the thumb shows
// the code that was visible at the clicked miniature row — the clicked
// line (press-time contentTop + clicked row) must land inside the viewport.
// Clicks on the thumb are grabs (no re-seek).
func TestMinimapClickRoundTripProduction(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&sb, "func f%d() { x := %d; _ = x }\n", i, i)
	}
	hp, handle, cx := openBigWindow(t, sb.String())
	hw := hp.LastWindow()
	mm := findMinimap(t, handle)
	ws := handle.View.Read(cx)
	visible := editor.Metrics{LineHeight: ws.LineHeight}.VisibleLines(ws.DebugPaneHeight())
	total := ws.Buf().LineCount()
	railCapacity := int(mm.h / editor.MinimapLineHeight)
	indH := float32(visible) * editor.MinimapLineHeight
	t.Logf("total=%d visible=%d mm.h=%.1f railCapacity=%d", total, visible, mm.h, railCapacity)

	click := func(frac float32) int {
		pos := geometry.PointPixels(mm.x+mm.w/2, mm.y+frac*mm.h)
		before, _ := handle.View.Read(cx).DebugScrollState()
		hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: pos})
		hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: pos})
		handle.Window.Draw()
		after, _ := handle.View.Read(cx).DebugScrollState()
		// The clicked row's code at press time (contentTop at press).
		clickedLine := contentTopOf(before, total, visible, railCapacity) + frac*mm.h/editor.MinimapLineHeight
		onThumb := frac*mm.h >= 0 && frac*mm.h <= indH // thumb rests at the top only when scroll==0
		if before == 0 && onThumb {
			// Press on the thumb: grab, not a jump.
			if after != before {
				t.Errorf("click on thumb at %.0f%% moved the scroll: %d -> %d", frac*100, before, after)
			}
			return after
		}
		if after < 0 || after > total-visible || clickedLine < float32(after) || clickedLine > float32(after+visible) {
			t.Errorf("click at %.0f%% (scroll %d): clicked line %.0f NOT visible after (scroll=%d, viewport [%d..%d])",
				frac*100, before, clickedLine, after, after, after+visible)
		} else {
			t.Logf("click %.0f%%: clicked line %.0f landed in viewport [%.0f..%.0f] (scroll %d -> %d)",
				frac*100, clickedLine, float32(after), float32(after+visible), before, after)
		}
		return after
	}
	for _, frac := range []float32{0.1, 0.25, 0.5, 0.75, 0.95} {
		click(frac)
	}
}

// TestMinimapDragStillMapsWholeFile keeps the drag semantic on a tall
// document: pressing the thumb and dragging sweeps the whole document
// monotonically (thumb-following, grab offset preserved).
func TestMinimapDragStillMapsWholeFile(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&sb, "func f%d() { x := %d; _ = x }\n", i, i)
	}
	hp, handle, cx := openBigWindow(t, sb.String())
	hw := hp.LastWindow()
	mm := findMinimap(t, handle)
	ws := handle.View.Read(cx)
	visible := editor.Metrics{LineHeight: ws.LineHeight}.VisibleLines(ws.DebugPaneHeight())
	total := ws.Buf().LineCount()
	maxScroll := total - visible

	// Press ON the thumb (it rests at the top at scroll 0) and drag down
	// the rail: the scroll must sweep toward the document end monotonically.
	press := geometry.PointPixels(mm.x+mm.w/2, mm.y+10)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: press})
	prev := 0
	for _, frac := range []float32{0.15, 0.3, 0.45, 0.6, 0.8, 1.0} {
		pos := geometry.PointPixels(mm.x+mm.w/2, mm.y+frac*mm.h)
		hw.DispatchInput(platform.MouseMoveEvent{Position: pos})
		hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: pos}) // keep button state
		s, _ := handle.View.Read(cx).DebugScrollState()
		if s < prev {
			t.Fatalf("drag went backwards: %d -> %d at %.0f%%", prev, s, frac*100)
		}
		prev = s
	}
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(mm.x+mm.w/2, mm.y+mm.h)})
	handle.Window.Draw()
	final, _ := handle.View.Read(cx).DebugScrollState()
	if final <= maxScroll/4 {
		t.Fatalf("full-rail drag reached only line %d of %d (visible=%d)", final, total, visible)
	}
	t.Logf("drag swept to line %d / maxScroll %d", final, maxScroll)
}
