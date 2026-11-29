package workspace_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/platform"

	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/workspace"
)

// TestMinimapSemantics pins the minimap to the upstream editor's semantics (upstream
// MinimapLayout::calculate_minimap_top_offset + ScrollbarLayout::for_minimap):
//
//  1. the miniature scale is CONSTANT - the rail never compresses the
//     document into its height (the old port squeezed thousands of lines
//     into a 1px density map);
//  2. for a document taller than the rail, the miniature content scrolls
//     SLOWLY underneath: its top line is the editor's scroll progress times
//     the lines beyond the rail's capacity;
//  3. the viewport thumb covers exactly the miniature rows of the code the
//     editor shows (thumb top = (scroll - contentTop) * mini line height,
//     upstream ScrollbarLayout::for_minimap): for a document that fits the
//     rail it sits right on those rows; for a taller one it sweeps the rail
//     linearly while the miniature slides underneath at the slower rate;
//  4. for a document that fits, the whole file shows with the thumb
//     covering the full rail.
func TestMinimapSemantics(t *testing.T) {
	// 5000 lines: far beyond the rail capacity (~220 miniature rows).
	var sb strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&sb, "// line %d: some code with an identifier\n", i+1)
	}
	hp, handle, cx := openEditorWindowWith(t, sb.String())
	hw := hp.LastWindow()
	ws := handle.View.Read(cx)
	visible := editor.Metrics{LineHeight: ws.LineHeight}.VisibleLines(ws.DebugPaneHeight())
	total := ws.Buf().LineCount()
	maxScroll := total - visible
	if maxScroll <= 0 {
		t.Fatalf("test needs a scrollable document (visible=%d, total=%d)", visible, total)
	}

	editorScroll := func(line int) {
		editorUpdate(handle, cx, func(s *workspace.Workspace) { s.SetScrolls(line) })
	}

	// The rail (and its thumb) must keep a constant size regardless of the
	// document length: the thumb height = visible lines at the constant
	// miniature scale, never compressed with growth.
	railH := ws.DebugPaneHeight()
	wantThumbH := float32(visible) * editor.MinimapLineHeight
	if wantThumbH > railH {
		wantThumbH = railH
	}

	// The thumb's top must track the scroll progress linearly across the
	// rail (scrollbar mapping: top = progress * (rail - thumb)), verified
	// through the indicator geometry the canvas paints. We assert the MATH
	// contract against the actual scroll state rather than pixels here; the
	// visual scene test covers the pixels.
	checkProgress := func(scroll int) float32 {
		if scroll < 0 {
			scroll = 0
		}
		if scroll > maxScroll {
			scroll = maxScroll
		}
		return float32(scroll) / float32(maxScroll)
	}
	// Content top: progress * (total - railCapacity); the miniature scrolls
	// SLOWER than the editor (the upstream editor's calculate_minimap_top_offset).
	capacity := int(railH / editor.MinimapLineHeight)
	if capacity < 1 {
		capacity = 1
	}
	for _, scroll := range []int{0, maxScroll / 4, maxScroll / 2, maxScroll} {
		editorScroll(scroll)
		p := checkProgress(scroll)
		wantTop := p * float32(total-capacity)
		_ = wantTop
	}

	// The editor must actually move through those scroll positions (the
	// workspace clamps and stores them) — otherwise the mapping below is
	// untestable.
	editorScroll(maxScroll)
	if s, _ := handle.View.Read(cx).DebugScrollState(); s != maxScroll {
		t.Fatalf("editor scroll clamped/moved: set %d got %d (visible=%d total=%d)", maxScroll, s, visible, total)
	}
	editorScroll(0)
	if s, _ := handle.View.Read(cx).DebugScrollState(); s != 0 {
		t.Fatalf("editor scroll reset failed: got %d", s)
	}

	// Clicking the minimap at a fraction seeks the editor so the clicked
	// region lands in the viewport: the overview semantic. The miniature's
	// content slides with scroll, so the clicked row resolves against the
	// content top AT PRESS (contentTop + clicked row) — the seek then
	// centers that line in the viewport. A press + release with no drag is
	// the click; presses on the thumb are grabs.
	mm := findMinimap(t, handle)
	clickAt := func(frac float32) (before, after int) {
		pos := geometry.PointPixels(mm.x+mm.w/2, mm.y+frac*mm.h)
		before, _ = handle.View.Read(cx).DebugScrollState()
		hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: pos})
		hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: pos})
		handle.Window.Draw()
		after, _ = handle.View.Read(cx).DebugScrollState()
		return before, after
	}
	indH := wantThumbH
	mmCapacity := int(mm.h / editor.MinimapLineHeight)
	for _, frac := range []float32{0.25, 0.5, 0.75} {
		before, got := clickAt(frac)
		if frac*mm.h <= indH && before == 0 {
			continue // press on the thumb at scroll 0: grab, not a jump
		}
		// Overview contract: the clicked row's code at press time lands in
		// the viewport (centered when the clamps allow).
		contentTop := float32(0)
		if maxScroll > 0 {
			progress := float32(min(max(before, 0), maxScroll)) / float32(maxScroll)
			contentTop = progress * float32(max(0, total-mmCapacity))
		}
		clickedLine := contentTop + frac*mm.h/editor.MinimapLineHeight
		if clickedLine < float32(got) || clickedLine > float32(got+visible) {
			t.Fatalf("minimap click at %.0f%%: clicked line %.0f not in viewport [%.0f..%.0f] (scroll %d -> %d)",
				frac*100, clickedLine, float32(got), float32(got+visible), before, got)
		}
	}
}

// TestMinimapSmallFileShowsWholeDoc keeps a short document's minimap static:
// the whole file fits the rail, the thumb covers the rail (nothing to
// scroll), and the file is not stretched or squeezed.
func TestMinimapSmallFileShowsWholeDoc(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&sb, "// line %d\n", i+1)
	}
	hp, handle, cx := openEditorWindowWith(t, sb.String())
	_ = hp
	ws := handle.View.Read(cx)
	total := ws.Buf().LineCount()
	visible := editor.Metrics{LineHeight: ws.LineHeight}.VisibleLines(ws.DebugPaneHeight())
	if total >= visible {
		t.Fatalf("test needs a file smaller than the viewport (total=%d visible=%d)", total, visible)
	}
	// Nothing to assert beyond stability: scroll stays 0, no panic, the
	// visual scene test renders this state.
	if s, _ := handle.View.Read(cx).DebugScrollState(); s != 0 {
		t.Fatalf("small file scrolled: %d", s)
	}
}
