package workspace_test

import (
        "bytes"
        "image"
        "image/png"
        "os"
        "sort"
        "strings"
        "testing"

        "github.com/FlameInTheDark/flint/internal/workspace"
)

// indentGuidesContent builds three nesting levels with enough body rows on
// each level, indented with TABS like real Go code (tabs expand to the same
// 4-column stops the guides align to), plus shallow rows whose first glyph
// sits exactly ON the col-4 tab stop. The whitespace-only rule says those
// rows get no guide at all: the col-4 line covers only the rows indented
// deeper than it, never the rows that start at its column.
func indentGuidesContent() string {
        lines := []string{
                "package main", //      ws 0  -> no guide
                "", //         blank, inherits ws 0 below -> no guide
                "func demo() {", //      ws 0  -> no guide
                "\tfirst := 1", //      ws 4  -> none (text touches col 4)
                "\tif first > 0 {", //      ws 4  -> none
                "\t\tsecond := 2", //     ws 8  -> guide @4
                "\t\tsecond++", //        ws 8  -> @4
                "\t\tsecond++", //        ws 8  -> @4
                "\t\tif second > 0 {", // ws 8  -> @4
                "\t\t\tthird := 3", //  ws 12 -> @4 @8
                "\t\t\tthird++", //     ws 12 -> @4 @8
                "\t\t\tthird++", //     ws 12 -> @4 @8
                "\t\t\t_ = third", //   ws 12 -> @4 @8
                "\t\t}", //               ws 8  -> @4
                "\t}", //                   ws 4  -> none
                "\t_ = first", //           ws 4  -> none
                "}", //                      ws 0  -> no guide
                "", //         blank, nothing below -> no guide
        }
        return strings.Join(lines, "\n") + "\n"
}

// Expected guide coverage under the whitespace-only rule: guide column ->
// number of visible rows it spans.
var indentGuideCoverage = map[int]int{
        4: 9, // rows 5-13 (the whole second/third block body, ws > 4)
        8: 4, // rows 9-12 (the third block body, ws > 8)
}

// TestIndentGuidesScene renders a nested buffer with the guides on and
// verifies the vertical guide lines: the pixels that differ from the
// guides-off frame form 1px columns at tab-stop multiples, and each column
// spans exactly the whitespace-only rows (never the rows whose text starts
// at that column). Diffing two frames keeps the assertion theme- and
// scale-independent.
func TestIndentGuidesScene(t *testing.T) {
        hp, handle, cx := openEditorWindowWith(t, indentGuidesContent())

        grab := func() image.Image {
                pngBytes, err := hp.LastWindow().PNG()
                if err != nil {
                        t.Fatal(err)
                }
                img, err := png.Decode(bytes.NewReader(pngBytes))
                if err != nil {
                        t.Fatal(err)
                }
                return img
        }

        onImg := grab()
        if dir := os.Getenv("EDITOR_SHOT_DIR"); dir != "" {
                _ = editorShot(t, hp, dir, "indent_guides_on.png")
        }

        // Guides off.
        editorUpdate(handle, cx, func(s *workspace.Workspace) {
                cfg := s.Cfg
                cfg.Editor.DisableIndentGuides = true
                s.ApplyConfig(cfg)
        })
        handle.Window.Draw()
        offImg := grab()
        if dir := os.Getenv("EDITOR_SHOT_DIR"); dir != "" {
                _ = editorShot(t, hp, dir, "indent_guides_off.png")
        }

        // Restore the default for any later scenes on this handle.
        editorUpdate(handle, cx, func(s *workspace.Workspace) {
                cfg := s.Cfg
                cfg.Editor.DisableIndentGuides = false
                s.ApplyConfig(cfg)
        })
        handle.Window.Draw()

        b := onImg.Bounds()
        w, h := b.Dx(), b.Dy()
        if w == 0 || h == 0 {
                t.Fatal("empty frame")
        }

        // Per-column diff rows: a changed pixel is any channel off by >12/255.
        type xcol struct {
                rows []int
        }
        colRows := map[int]*xcol{}
        for y := 0; y < h; y++ {
                for x := 0; x < w; x++ {
                        r1, g1, b1, _ := onImg.At(x, y).RGBA()
                        r2, g2, b2, _ := offImg.At(x, y).RGBA()
                        if chDiff(r1, r2) > 12<<8 || chDiff(g1, g2) > 12<<8 || chDiff(b1, b2) > 12<<8 {
                                c := colRows[x]
                                if c == nil {
                                        c = &xcol{}
                                        colRows[x] = c
                                }
                                c.rows = append(c.rows, y)
                        }
                }
        }

        // Guide columns: 4+ changed rows (blank-line and gutter noise stays under).
        var guides []int
        for x, c := range colRows {
                if len(c.rows) >= 4 {
                        guides = append(guides, x)
                }
        }
        sort.Ints(guides)
        if len(guides) == 0 {
                t.Fatal("no vertical guide columns found (guides did not paint)")
        }
        // Merge adjacent x (a guide may smear 1-2px at HiDPI scales).
        var cols []int
        for _, x := range guides {
                if len(cols) > 0 && x-cols[len(cols)-1] <= 2 {
                        continue
                }
                cols = append(cols, x)
        }
        if len(cols) != 2 {
                t.Fatalf("expected exactly two guide columns (col 4 and col 8), got %v", cols)
        }
        // The spacing between guide columns must be one tab advance
        // (4 columns x CharAdvance) within antialiasing slack.
        adv := float32(handle.View.Read(cx).CharAdvance)
        d := (float32(cols[1]) - float32(cols[0])) / adv
        m := d / 4
        if m-float32(int(m+0.5)) > 0.08 || float32(int(m+0.5))-m > 0.08 {
                t.Fatalf("guide column spacing %.2f columns not a tab-stop multiple (adv=%v)", d, adv)
        }

        // Whitespace-only coverage: each guide column covers exactly its
        // expected row set. The column's changed device-pixel height equals the
        // painted rows times the line height (+/- antialiasing slack). Under the
        // old paint-at-your-own-indent rule the col-4 column covered 13 rows and
        // the col-8 column 9 — every shallow row whose text touches the stop got
        // the guide glued to its first glyph.
        scale := float32(h) / 650.0
        lineH := handle.View.Read(cx).LineHeight * scale
        for i, x := range cols {
                level := 4 * (i + 1)
                wantRows := indentGuideCoverage[level]
                want := float32(wantRows) * lineH
                got := float32(len(colRows[x].rows))
                if got < want*0.92-3 || got > want*1.08+3 {
                        t.Fatalf("guide column %d (indent level %d) spans %.0fpx (~%.1f rows), want %d rows (%.0fpx): guides are painting on rows whose text reaches their column", x, level, got, got/lineH, wantRows, want)
                }
        }
}

func chDiff(a, b uint32) uint32 {
        if a > b {
                return a - b
        }
        return b - a
}
