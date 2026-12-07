package workspace_test

import (
	"fmt"
	"image/png"
	"math"
	"strings"
	"testing"

	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"

	"github.com/FlameInTheDark/flint/internal/terminal"
	"github.com/FlameInTheDark/flint/internal/workspace"
)

// TestTerminalCaretAlignsWithInkBox renders a lone prompt at small and
// large dock heights and pixel-measures the block caret against the
// prompt ink: the caret must cover the font's ascent+descent box
// (top within a few px of the ink top, bottom just below the ink
// bottom), not the legacy full-cell block (lineH-3 tall, inset 2px)
// that rendered visibly high on the line.
func TestTerminalCaretAlignsWithInkBox(t *testing.T) {
	const prompt = "PS C:\\Projects\\Go\\src\\github.com\\FlameInTheDark\\flint> "
	for _, tc := range []struct {
		termH   float32
		fillers int
	}{{160, 0}, {520, 0}, {520, 60}} {
		termH := tc.termH
		t.Run(fmt.Sprintf("h%.0f-f%d", termH, tc.fillers), func(t *testing.T) {
			hp := headless.New(geometry.SizePixels(1200, 900))
			appl := gpui.NewApplication(hp)
			handle, err := gpui.OpenWindow[workspace.Workspace](appl, platform.WindowOptions{Title: "caret-align"},
				func(w *gpui.Window, cx *app.Context[workspace.Workspace]) workspace.Workspace {
					ws := workspace.New("caret-align")
					ws.Measure(w)
					ws.TermSync = true
					ws.ShowTree = false
					ws.Buffers = workspace.BenchBuffers()
					ws.ShowTerminal = true
					ws.TermHeight = termH
					term := terminal.New(t.TempDir())
					term.AutoStart = false
					ws.Term = term
					w.Focus(ws.FocusTerminal)
					return *ws
				})
			if err != nil { t.Fatal(err) }
			handle.Window.SetRootView(handle.View.ID(), func(w *gpui.Window, cx *app.App) gpui.Element {
				v := handle.View.Read(cx)
				return v.Render(&handle, cx, w)
			})
			ws := handle.View.Read(appl.App)
			ws.TermHeight = termH
			handle.Window.Draw()
			ws.Term.Inject(strings.Repeat("filler\r\n", tc.fillers) + prompt)
			handle.Window.Draw()
			if ws.MonoCaretHeight <= 0 {
				t.Fatalf("MonoCaretHeight = %v, want measured font box", ws.MonoCaretHeight)
			}
			pngBytes, err := hp.LastWindow().PNG()
			if err != nil { t.Fatal(err) }
			img, err := png.Decode(strings.NewReader(string(pngBytes)))
			if err != nil { t.Fatal(err) }
			b := img.Bounds()
			isBlue := func(x, y int) bool {
				r, g, bl, _ := img.At(x, y).RGBA()
				return int(bl>>8) > 100 && int(bl>>8) > int(r>>8)+25 && int(g>>8) > int(r>>8)+10
			}
			yStart := b.Max.Y - 24 - int(termH) - 10
			if yStart < 0 { yStart = 0 }
			type run struct{ l, r, y int }
			var runs []run
			for y := yStart; y < b.Max.Y-20; y++ {
				runL := -1
				for x := 400; x <= 700; x++ {
					in := x < 700 && isBlue(x, y)
					if in && runL < 0 { runL = x }
					if !in && runL >= 0 {
						wantX := float32(len(prompt))*ws.CharAdvance + 10 // termPadLeft; CI fonts measure wider/narrower than the dev box
						if wdt := x - runL; wdt >= 4 && wdt <= 20 && float32(runL) >= wantX-30 && float32(runL) <= wantX+30 {
							runs = append(runs, run{runL, x - 1, y})
						}
						runL = -1
					}
				}
			}
			if len(runs) == 0 { t.Fatalf("no caret runs in band y>=%d", yStart) }
			bestL, bestR, bestT, bestB := runs[0].l, runs[0].r, runs[0].y, runs[0].y
			for _, rn := range runs[1:] {
				if rn.y-bestB <= 2 && rn.l == bestL { bestB = rn.y } else if rn.y > bestB { bestL, bestR, bestT, bestB = rn.l, rn.r, rn.y, rn.y }
			}
			midY := (bestT + bestB) / 2
			inkT, inkB := 1<<30, -1
			for y := midY - 15; y <= midY+15; y++ {
				for x := 0; x < bestL-1; x++ {
					r, g, bl, _ := img.At(x, y).RGBA()
					if int(r>>8)+int(g>>8)+int(bl>>8) > 300 {
						if y < inkT { inkT = y }
						if y > inkB { inkB = y }
					}
				}
			}
			topOff := bestT - inkT
			bottomOff := bestB - inkB
			caretH := float32(bestB - bestT + 1)
			centerOff := math.Abs(float64(bestT+bestB-inkT-inkB) / 2)
			t.Logf("termH=%.0f lineH=%.2f caretX=%d..%d caretY=%d..%d inkY=%d..%d topOff=%d bottomOff=%d caretH=%.0f", termH, ws.LineHeight, bestL, bestR, bestT, bestB, inkT, inkB, topOff, bottomOff, caretH)
			wantX := float32(len(prompt))*ws.CharAdvance + 10 // termPadLeft
			if diff := math.Abs(float64(float32(bestL) - wantX)); diff > 2 {
				t.Errorf("caret left = %d, want %.0f (cell %d)", bestL, wantX, len(prompt))
			}
			if caretH >= ws.LineHeight-3 {
				t.Errorf("caret height %.0f = legacy full-cell block (lineH=%.0f); want the font ascent+descent box", caretH, ws.LineHeight)
			}
			if topOff < -6 || topOff > 6 {
				t.Errorf("caret top offset from ink top = %dpx, want within ±6", topOff)
			}
			if bottomOff < -2 || bottomOff > 10 {
				t.Errorf("caret bottom offset from ink bottom = %dpx, want -2..10", bottomOff)
			}
			if centerOff > 5 {
				t.Errorf("caret center offset from ink center = %.1fpx, want ≤5", centerOff)
			}
		})
	}
}
