package terminal

import (
        "os"
        "strings"
        "testing"
)

// TestOpenCodeStartupStreamClean is the full-screen TUI regression: it
// feeds a real byte capture of OpenCode v2.4.1's startup (grabbed through
// a Linux PTY, TERM=xterm-256color) into the emulator and pins the grid
// it must produce. The capture is the exact stream from the user's bug
// report, whose visible symptom was a thin white line under every row of
// the TUI. The poison was XTMODKEYS: "CSI > 4;1 m" (modifyOtherKeys) ran
// through the SGR parser as "SGR 4;1" — underline and bold stuck on — and
// the blank cells OpenCode pads every row with stored the attribute, so
// each row rendered an underlined blank: a full-width white line at every
// row boundary. The stream itself contains no legitimate underline SGR,
// so after the fix no cell in the grid may carry attrUnderline.
func TestOpenCodeStartupStreamClean(t *testing.T) {
        raw, err := os.ReadFile("testdata/opencode_2_4_1_startup.bin")
        if err != nil {
                t.Skipf("opencode capture missing: %v", err)
        }
        const cols, rows = 120, 28
        e := newEmu(cols, rows, 5000)
        e.Feed(raw)

        // 1. No underline anywhere: the capture's only SGR families are
        // resets (0), bold (1), extended colors (38;2/48;2). Any underlined
        // cell is parser poison leaking through.
        for y := 0; y < rows; y++ {
                row, _ := e.absoluteRow(y)
                for x, c := range row {
                        if c.at&attrUnderline != 0 {
                                t.Fatalf("underlined cell at row %d col %d — XTMODKEYS leaked into SGR", y, x)
                        }
                }
        }

        // 2. The padding blanks OpenCode writes before any color reset must
        // be default cells (rune 0 / space, no attributes), not bold+underline.
        row0, _ := e.absoluteRow(0)
        for x := 0; x < cols; x++ {
                if row0[x].at != 0 {
                        t.Fatalf("row 0 padding cell %d carries attrs %v", x, row0[x].at)
                }
        }

        // 3. The frame actually rendered: the grid must contain the TUI's
        // visible text (the install hint, the input prompt, the footer).
        var b strings.Builder
        for y := 0; y < rows; y++ {
                row, _ := e.absoluteRow(y)
                for _, c := range row {
                        if !c.tail {
                                b.WriteRune(c.r)
                        }
                }
                b.WriteByte('\n')
        }
        grid := b.String()
        for _, want := range []string{"/update to install v2.4.3", "Ask anything", "shift+tab agents", "ctrl+p commands", "2.4.1"} {
                if !strings.Contains(grid, want) {
                        t.Fatalf("opencode frame text %q missing from grid:\n%s", want, grid)
                }
        }
}
