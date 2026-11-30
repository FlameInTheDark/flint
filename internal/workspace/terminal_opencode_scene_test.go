package workspace_test

import (
        "bytes"
        "image/png"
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

// openOpencodeScene opens the workspace with the terminal dock fed a real
// OpenCode v2.4.1 startup capture (see TestOpenCodeStartupStreamClean in
// the terminal package for the emulator-level contract). This is the
// user's bug report rendered end to end: the full-screen TUI inside
// flint's terminal dock.
func openOpencodeScene(t *testing.T) (*headless.Platform, *gpui.WindowHandle[workspace.Workspace], *app.App) {
        capture, err := os.ReadFile("../terminal/testdata/opencode_2_4_1_startup.bin")
        if err != nil {
                t.Skipf("opencode capture missing: %v", err)
        }
        hp, handle, cx := openTerminalScene(t)
        // The scene terminal shares its emulator pointer with the workspace,
        // so injecting into the read value feeds the live session.
        ws := handle.View.Read(cx)
        ws.Term.Inject(string(capture))
        handle.Window.Draw()
        return hp, handle, cx
}

// TestVisualOpencodeScene renders the opencode frame into the review
// folder: the grid contract (no poisoned underline attributes) is pinned
// by TestOpenCodeStartupStreamClean; this pins the painted picture — no
// device row inside the dock's body may be a near-solid bright line (the
// bug's signature: an underlined blank run under every row).
func TestVisualOpencodeScene(t *testing.T) {
        hp, handle, cx := openOpencodeScene(t)
        handle.Window.Draw()
        shot(t, hp, "/tmp/render", "terminal_opencode.png")

        png, err := hp.LastWindow().PNG()
        if err != nil {
                t.Fatal(err)
        }
        scanBrightRowArtifact(t, png)

        // A taller dock frame: drag the dock's top edge up 300px so more of
        // the TUI (the ASCII-art logo band) is inside the review shot.
        hw := hp.LastWindow()
        termH, _ := handle.View.Read(cx).DebugPanelSizes()
        topY := 650.0 - ui.StatusHeight - termH
        hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(500, topY + 2)})
        hw.DispatchInput(platform.MouseMoveEvent{Position: geometry.PointPixels(500, topY - 300), PressedButton: btnPtr(platform.ButtonLeft)})
        hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(500, topY - 300)})
        handle.Window.Draw()
        shot(t, hp, "/tmp/render", "terminal_opencode_tall.png")

        scanBrightRowArtifact(t, func() []byte {
                raw, err := hp.LastWindow().PNG()
                if err != nil {
                        t.Fatal(err)
                }
                return raw
        }())
}

// scanBrightRowArtifact decodes the frame and asserts no pixel row within
// the dock body is ≥90% bright (a full-width white underline line).
func scanBrightRowArtifact(t *testing.T, raw []byte) {
        t.Helper()
        img, err := png.Decode(bytes.NewReader(raw))
        if err != nil {
                t.Fatal(err)
        }
        b := img.Bounds()
        const brightMin = 200 // min(r,g,b)
        bodyTop := int(ui.TermResizeStrip + ui.TermHeaderH) + 4
        bodyBottom := b.Max.Y - int(ui.StatusHeight) - 4
        for y := bodyTop; y < bodyBottom; y++ {
                total, bright := 0, 0
                for x := 16; x < b.Max.X-16; x += 2 {
                        r, g, bl, _ := img.At(x, y).RGBA()
                        total++
                        if uint8(r>>8) >= brightMin && uint8(g>>8) >= brightMin && uint8(bl>>8) >= brightMin {
                                bright++
                        }
                }
                if total > 0 && bright*100 >= total*90 {
                        t.Fatalf("bright full-width line at y=%d (%d%% bright) — underline artifact leaked into the paint", y, bright*100/total)
                }
        }
}
