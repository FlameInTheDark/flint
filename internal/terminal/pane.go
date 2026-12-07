package terminal

import (
        "fmt"
        "sort"
        "strings"

        gc "github.com/FlameInTheDark/go-gpui/color"
        "github.com/FlameInTheDark/go-gpui/elements"
        "github.com/FlameInTheDark/go-gpui/font"
        "github.com/FlameInTheDark/go-gpui/geometry"
        "github.com/FlameInTheDark/go-gpui/gpui"
        "github.com/FlameInTheDark/go-gpui/platform"
        "github.com/FlameInTheDark/go-gpui/style"
        "github.com/FlameInTheDark/go-gpui/text"

        "github.com/FlameInTheDark/flint/internal/ui"
)

// PaneConfig configures RenderPane.
type PaneConfig struct {
        Term  *Terminal
        Theme ui.Theme
        // Height is the dock's rendered height (the workspace's effective,
        // resize-aware value — never a fixed constant).
        Height float32
        // CharAdvance is the monospace advance; LineHeight the mono row height.
        CharAdvance float32
        LineHeight  float32
        // CaretTop/CaretHeight place the block caret within a row: the
        // mono font's ascent+descent box centered in the line box
        // (measured alongside CharAdvance). Zero = legacy full-cell block.
        CaretTop    float32
        CaretHeight float32
        // BodyWidth is the dock's content width (the workspace pane width);
        // the grid is exactly this many cells wide — the shell wraps.
        BodyWidth float32
        // Focus is the terminal's keyboard focus handle.
        Focus gpui.FocusHandle
        // Focused reports whether the window's focus is on the terminal right
        // now (the cursor renders filled when focused, hollow otherwise).
        Focused bool
        // Update redraws after a state change.
        Update func(f func(*Terminal))
        // OnResize fires while the user drags the dock's top edge; the
        // argument is the pointer's window y (the edge follows the pointer).
        OnResize func(y float32)
        // ResizeActive, when set, latches only while a resize gesture that
        // began on the strip/header is in flight (own-press gating; nil
        // keeps the legacy any-button-held behaviour).
        ResizeActive *bool
        // OnClear empties the scrollback (header button).
        OnClear func()
        // OnTerminalToggle hides the dock (header close button, Ctrl+`).
        OnTerminalToggle func()

        // Maximized reports the terminal dock filling the whole window (the
        // IntelliJ-style tool-window maximize; the header button toggles it).
        Maximized bool
        // OnMaximize toggles the dock's maximized state.
        OnMaximize func()

        // FontSizePx overrides the glyph size (0 = the window default); the
        // workspace passes the settings panel's font size (the editor and the
        // terminal stay in lockstep).
        FontSizePx float32

        // Dock tabs (the upstream editor's terminal pane hosts several terminals; the header
        // shows one tab per terminal plus a "+" button). When Tabs is empty the
        // header falls back to a single "Terminal" label.
        Tabs        []Tab
        OnSelectTab func(i int)
        OnNewTab    func()
        OnCloseTab  func(i int)
}

// Tab is one dock header tab (the terminal's working-directory name).
type Tab struct {
        Title  string
        Active bool
}

// dock geometry (the resize strip and the header ride the panel's top).
const (
        termPadLeft   = 10.0
        termScrollW   = 4.0 // slim overlay scrollbar
        termRowIndent = 0.0
)

// termColsForWidth converts the text-area width to emulator columns.
// The count must match the visually fitting columns: undercounting by
// one at some widths makes a prompt that exactly fills the visual row
// hit pending-wrap in the narrower grid — its trailing space lands in
// the last cell and the caret draws on that cell (beside '>') instead
// of after the space, so the caret appears to shift with pane size.
func termColsForWidth(textW, adv float32) int {
        cols := int(textW / adv)
        if cols < 8 {
                cols = 8
        }
        return cols
}

// RenderPane renders the terminal dock (the upstream editor's bottom dock): a resize strip
// plus header the user grabs to resize, and the shell's own grid — prompt,
// output, full-screen programs — virtualized, selectable and scrollable.
// The pane's grid size IS the pty size: the shell lays itself out.
func RenderPane(cfg PaneConfig) gpui.Element {
        t := cfg.Theme

        lineH := cfg.LineHeight
        if lineH <= 0 {
                lineH = 18
        }
        adv := cfg.CharAdvance
        if adv <= 0 {
                adv = 8
        }

        // Body geometry: everything below the header chrome.
        bodyH := cfg.Height - ui.TermResizeStrip - ui.TermHeaderH
        if bodyH < lineH {
                bodyH = lineH
        }
        // Text area: body minus the left pad and the overlay scrollbar
        // strip. No further fudge subtraction: undercounting columns by
        // one at some widths put a prompt that visually fits into
        // pending-wrap (trailing space in the last cell), so the caret
        // drew on the space cell beside '>' instead of after it — the
        // caret visibly shifted with pane size.
        bodyW := cfg.BodyWidth - termPadLeft - termScrollW
        if bodyW < 8*adv {
                bodyW = 8 * adv
        }
        cols := termColsForWidth(bodyW, adv)
        rows := int((bodyH - 4) / lineH)
        if rows < 1 {
                rows = 1
        }

        // The pane's grid size is the pty's size: spawn the session on the
        // first frame and push resizes through (SIGWINCH / ResizePseudoConsole).
        // Direct model calls — no entity update, no notify (the reader
        // goroutine's OnOutput drives redraws; render itself is already a frame).
        cfg.Term.EnsureStarted(cols, rows)
        // Terminal queries ride the live theme + grid geometry (OSC 10/11
        // color probes, CSI 14 t pixel size); focus reports go out on focus
        // transitions when the program enabled DECSET 1004.
        fg, bg := t.Text.ToRgb(), t.EditorBg.ToRgb()
        cfg.Term.SetColors(uint8(fg.R*255), uint8(fg.G*255), uint8(fg.B*255),
                uint8(bg.R*255), uint8(bg.G*255), uint8(bg.B*255))
        cfg.Term.SetPixels(int(bodyW), int(bodyH))
        cfg.Term.SetFocusState(cfg.Focused)

        total := cfg.Term.RowTotal()
        first := cfg.Term.EffectiveScroll(total, rows)
        visibleRows := cfg.Term.VisibleRows(first, rows)
        snap := cfg.Term.Snapshot()
        hasSel := snap.SelOK

        // ---- visible rows (virtualized: exactly the window that fits) --------

        rowsEl := elements.NewDiv().
                Flex().FlexCol().JustifyEnd(). // the grid pins to the bottom like a real terminal
                Flex1().OverflowHidden().
                Pt(ui.DefPx(4))
        if cfg.FontSizePx > 0 {
                rowsEl = rowsEl.TextSize(ui.AbsPx(cfg.FontSizePx))
        }

        // One selection-background view per frame: the per-row fetch escaped a
        // fresh heap color for every visible terminal row.
        selBg := t.SelectionBackground()
        nRows := 0
        for i, cells := range visibleRows {
                absRow := first + i
                selLo, selHi := selSpan(snap, absRow)
                caretCol, caretShape := -1, 0
                if snap.CursorVisible && absRow == snap.CursorRow {
                        caretCol, caretShape = snap.CursorCol, snap.CursorShape
                }
                rowsEl = rowsEl.Child(gridRow(cfg, t, selBg, cells, lineH, selLo, selHi, hasSel, caretCol, caretShape))
                nRows++
        }
        if nRows == 0 {
                rowsEl = rowsEl.Child(gridRow(cfg, t, selBg, textRow("(terminal)", cols), lineH, -1, -1, false, -1, 0))
                nRows++
        }

        // mapSelPos converts a window position into a grid position (absolute
        // row + cell column) for the selection gestures.
        mapSelPos := func(pos geometry.Point[geometry.Pixels], w *gpui.Window) (int, int, bool) {
                hb, ok := w.ListenerHitbox()
                if !ok || nRows == 0 {
                        return 0, 0, false
                }
                origin := hb.Bounds.Origin
                h := hb.Bounds.Size.Height.AsF32()
                // Rows pin to the bottom of the body (JustifyEnd).
                rowsTop := h - float32(nRows)*lineH
                row := int((pos.Y.AsF32() - origin.Y.AsF32() - rowsTop) / lineH)
                if row < 0 {
                        row = 0
                }
                if row > nRows-1 {
                        row = nRows - 1
                }
                col := int((pos.X.AsF32() - origin.X.AsF32() - termPadLeft) / adv)
                if col < 0 {
                        col = 0
                }
                return first + row, col, true
        }

        // screenRowOff maps absolute rows to the program's screen rows:
        // on the primary screen the grid shows history + screen while the
        // program only knows its own screen rows (the last `rows`).
        screenRowOff := 0
        if !cfg.Term.AltActive() && total > rows {
                screenRowOff = total - rows
        }
        // gridCell converts a window position into the program's 1-based
        // (column, screen row) coordinates for mouse event reporting.
        gridCell := func(pos geometry.Point[geometry.Pixels], w *gpui.Window) (int, int, bool) {
                hb, ok := w.ListenerHitbox()
                if !ok || nRows == 0 {
                        return 0, 0, false
                }
                origin := hb.Bounds.Origin
                h := hb.Bounds.Size.Height.AsF32()
                rowsTop := h - float32(nRows)*lineH
                srow := int((pos.Y.AsF32()-origin.Y.AsF32()-rowsTop)/lineH) + screenRowOff
                col := int((pos.X.AsF32() - origin.X.AsF32() - termPadLeft) / adv)
                return col, srow, true
        }

        // ---- body -------------------------------------------------------------
        body := elements.NewDiv().
                ID(elements.ButtonID("terminal-body")).
                Flex().Flex1().Relative().OverflowHidden().
                CursorText().
                TrackFocus(cfg.Focus).
                OnKeyDown(func(ev platform.KeyDownEvent, w *gpui.Window) {
                        termKey(cfg, ev, w)
                }).
                OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if ev.Button != platform.ButtonLeft && ev.Button != platform.ButtonMiddle && ev.Button != platform.ButtonRight {
                                return
                        }
                        // Clicking the dock focuses the terminal (the upstream editor focuses the pane
                        // on click) and starts a selection gesture; a plain click
                        // collapses the selection (StartSelection sets anchor = head).
                        w.Focus(cfg.Focus)
                        if hb, ok := w.ListenerHitbox(); ok {
                                w.CapturePointer(hb.ID)
                        }
                        // Full-screen programs that enabled mouse reporting get the
                        // event instead of a text selection (htop menus, tmux panes…).
                        if cfg.Term.MouseTracking() {
                                if col, srow, ok := gridCell(ev.Position, w); ok {
                                        cfg.Term.SendMouse(MousePress, col+1, srow+1, mouseBtnIndex(ev.Button))
                                }
                                w.Refresh()
                                return
                        }
                        if row, col, ok := mapSelPos(ev.Position, w); ok {
                                switch ev.ClickCount {
                                case 2:
                                        cfg.Update(func(term *Terminal) { term.SelectWordAt(row, col) })
                                case 3:
                                        cfg.Update(func(term *Terminal) { term.SelectLineAt(row) })
                                default:
                                        cfg.Update(func(term *Terminal) { term.StartSelection(row, col) })
                                }
                        }
                        w.Refresh()
                }).
                OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
                        if cfg.Term.MouseTracking() {
                                // any-motion reports all movement; drag mode only while held
                                if col, srow, ok := gridCell(ev.Position, w); ok {
                                        cfg.Term.SendMouse(MouseMotion, col+1, srow+1, 0)
                                }
                                return
                        }
                        if !ev.Dragging() {
                                return
                        }
                        if row, col, ok := mapSelPos(ev.Position, w); ok {
                                cfg.Update(func(term *Terminal) { term.ExtendSelection(row, col) })
                                w.Refresh()
                        }
                }).
                OnMouseUp(func(ev platform.MouseUpEvent, w *gpui.Window) {
                        if cfg.Term.MouseTracking() {
                                if col, srow, ok := gridCell(ev.Position, w); ok {
                                        cfg.Term.SendMouse(MouseRelease, col+1, srow+1, mouseBtnIndex(ev.Button))
                                }
                        }
                        w.ReleasePointer()
                }).
                OnScroll(func(ev platform.ScrollEvent, w *gpui.Window) {
                        // Wheel down is a negative platform delta; negate into the
                        // terminal's first-visible-row scroll position.
                        delta := -ev.Delta.PixelDelta(geometry.Px(lineH)).Y.AsF32() / lineH
                        if delta == 0 {
                                return
                        }
                        // Full-screen programs get the wheel as button events (SGR or
                        // X10, the encodings they asked for); on the primary screen
                        // the wheel scrolls the scrollback as usual.
                        if cfg.Term.MouseTracking() || cfg.Term.AltActive() {
                                if col, srow, ok := gridCell(ev.Position, w); ok {
                                        act := MouseWheelDown
                                        if delta > 0 {
                                                act = MouseWheelUp
                                        }
                                        steps := 1
                                        if d := int(delta); d > 1 {
                                                steps = d
                                        }
                                        if d := -int(delta); d > 1 {
                                                steps = d
                                        }
                                        for s := 0; s < steps && s < 6; s++ {
                                                cfg.Term.SendMouse(act, col+1, srow+1, 0)
                                        }
                                        w.Refresh()
                                }
                                return
                        }
                        cfg.Update(func(term *Terminal) { term.ScrollLines(int(delta), total, rows) })
                        w.Refresh()
                })
        body = body.Child(rowsEl)

        // The cursor: a block over the cursor cell while the pane is focused,
        // a hollow box when it is not (the upstream editor's terminal cursor). The shell's
        // cursor-addressing decides the cell; hide-and-show comes from DECSET 25,
        // the shape from DECSCUSR (block / underline / bar).
        // (The block caret itself is rendered inside its row by gridRow —
        // see the caretCol path there.)

        // Slim overlay scrollbar over the body's right edge.
        maxScroll := total - rows
        if maxScroll > 0 && bodyH > 0 {
                thumbH := float32(rows) / float32(total) * bodyH
                if thumbH < 16 {
                        thumbH = 16
                }
                thumbTop := float32(first) / float32(maxScroll) * (bodyH - thumbH)
                seek := func(y float32, w *gpui.Window) {
                        frac := clampF((y-8)/(bodyH-16), 0, 1)
                        cfg.Update(func(term *Terminal) {
                                term.SetScroll(int(frac*float32(maxScroll) + 0.5))
                        })
                        w.Refresh()
                }
                scrollbar := elements.NewDiv().
                        Absolute().Right(ui.Px(1)).Top(ui.Px(0)).Bottom(ui.Px(0)).
                        W(ui.Px(termScrollW)).
                        OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                                if ev.Button != platform.ButtonLeft {
                                        return
                                }
                                if hb, ok := w.ListenerHitbox(); ok {
                                        seek(ev.Position.Y.AsF32()-float32(hb.Bounds.Origin.Y.AsF32()), w)
                                        w.CapturePointer(hb.ID)
                                }
                                w.StopPropagation()
                        }).
                        OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
                                if !ev.Dragging() {
                                        return
                                }
                                if hb, ok := w.ListenerHitbox(); ok {
                                        seek(ev.Position.Y.AsF32()-float32(hb.Bounds.Origin.Y.AsF32()), w)
                                }
                                w.StopPropagation()
                        }).
                        OnMouseUp(func(ev platform.MouseUpEvent, w *gpui.Window) {
                                w.ReleasePointer()
                        }).
                        Child(elements.NewDiv().
                                Absolute().Left(ui.Px(0.5)).Top(ui.Px(thumbTop)).
                                W(ui.Px(termScrollW - 1)).H(ui.Px(thumbH)).
                                Rounded(ui.AbsPx(2)).
                                BgColor(t.Surface2))
                body = body.Child(scrollbar)
        }

        // ---- dock assembly ----------------------------------------------------
        header := renderHeader(cfg, t, snap)
        strip := renderResizeStrip(cfg, t)

        panel := elements.NewDiv().ID(ui.StructID("terminal-panel")).Flex().FlexCol().Relative().H(ui.Px(cfg.Height)).
                FlexShrink(0).
                BgColor(t.Surface)
        // Top hairline as a solid strip, not a border: a bordered quad walks
        // the per-pixel SDF raster path over its whole area; the strip paints
        // the same line on the solid fast path.
        panel = panel.Child(strip).Child(header).Child(body).Child(ui.EdgeStrip("t", t.Surface1))
        return panel
}

// selSpan returns the selected cell column window of one absolute row.
func selSpan(snap Snapshot, absRow int) (int, int) {
        if !snap.SelOK || absRow < snap.SelStart.Row || absRow > snap.SelEnd.Row {
                return -1, -1
        }
        lo, hi := 0, 1<<30
        if absRow == snap.SelStart.Row {
                lo = snap.SelStart.Col
        }
        if absRow == snap.SelEnd.Row {
                hi = snap.SelEnd.Col
        }
        if hi <= lo {
                return -1, -1
        }
        return lo, hi
}

// clampF clamps a float.
// mouseBtnIndex maps the platform mouse button to the xterm button number
// (0 left, 1 middle, 2 right).
func mouseBtnIndex(b platform.MouseButton) int {
        switch b {
        case platform.ButtonMiddle:
                return 1
        case platform.ButtonRight:
                return 2
        default:
                return 0
        }
}

func clampF(v, lo, hi float32) float32 {
        if v < lo {
                return lo
        }
        if v > hi {
                return hi
        }
        return v
}

// textRow builds a plain-text row (the empty-pane placeholder).
func textRow(s string, cols int) []Cell {
        cells := make([]Cell, cols)
        for i := range cells {
                if i < len([]rune(s)) {
                        cells[i] = Cell{R: rune([]rune(s)[i])}
                }
        }
        return cells
}

// gridRow converts one grid row into merged styled text runs (selection
// and reverse-video fold into the run backgrounds) and renders it.
// termFontFallbacks keeps glyphs the primary mono font lacks (block
// elements, box drawing, symbols) on monospaced faces with the same
// cell advance instead of a proportional symbol fallback — the
// advance mismatch is what tore TUI block-art apart into gapped
// columns. Missing families are skipped by the font resolver.
var termFontFallbacks = font.FallbacksFrom([]string{"Cascadia Mono", "JetBrains Mono", "DejaVu Sans Mono", "Menlo", "Consolas", "Courier New", "Microsoft YaHei", "Noto Sans CJK SC", "Source Han Sans SC", "PingFang SC", "Hiragino Sans GB", "Segoe UI Emoji", "Noto Color Emoji", "Apple Color Emoji"})

type boxSeg struct {
        vTop, vBot, hLeft, hRight, dbl bool
        heavy                         bool
}

var boxSegments = map[rune]boxSeg{
        '─': {hLeft: true, hRight: true},
        '│': {vTop: true, vBot: true},
        '┌': {vBot: true, hRight: true},
        '┐': {vBot: true, hLeft: true},
        '└': {vTop: true, hRight: true},
        '┘': {vTop: true, hLeft: true},
        '├': {vTop: true, vBot: true, hRight: true},
        '┤': {vTop: true, vBot: true, hLeft: true},
        '┬': {vBot: true, hLeft: true, hRight: true},
        '┴': {vTop: true, hLeft: true, hRight: true},
        '┼': {vTop: true, vBot: true, hLeft: true, hRight: true},
        '═': {hLeft: true, hRight: true, dbl: true},
        '║': {vTop: true, vBot: true, dbl: true},
        '╔': {vBot: true, hRight: true, dbl: true},
        '╗': {vBot: true, hLeft: true, dbl: true},
        '╚': {vTop: true, hRight: true, dbl: true},
        '╝': {vTop: true, hLeft: true, dbl: true},
        '╠': {vTop: true, vBot: true, hRight: true, dbl: true},
        '╣': {vTop: true, vBot: true, hLeft: true, dbl: true},
        '╦': {vBot: true, hLeft: true, hRight: true, dbl: true},
        '╩': {vTop: true, hLeft: true, hRight: true, dbl: true},
        '╬': {vTop: true, vBot: true, hLeft: true, hRight: true, dbl: true},
        '━': {hLeft: true, hRight: true, heavy: true},
        '┃': {vTop: true, vBot: true, heavy: true},
        '┏': {vBot: true, hRight: true, heavy: true},
        '┓': {vBot: true, hLeft: true, heavy: true},
        '┗': {vTop: true, hRight: true, heavy: true},
        '┛': {vTop: true, hLeft: true, heavy: true},
        '┣': {vTop: true, vBot: true, hRight: true, heavy: true},
        '┫': {vTop: true, vBot: true, hLeft: true, heavy: true},
        '┳': {vBot: true, hLeft: true, hRight: true, heavy: true},
        '┻': {vTop: true, hLeft: true, hRight: true, heavy: true},
        '╋': {vTop: true, vBot: true, hLeft: true, hRight: true, heavy: true},
}

func isBoxRune(r rune) bool {
        _, ok := boxSegments[r]
        return ok
}

// boxCellDiv renders one box-drawing cell as line rects (single or
// double tracks) joining at cell centers, so borders connect
// seamlessly at any font — glyph bearings otherwise leave dashed
// gaps at every cell boundary.
func boxCellDiv(r rune, fgc, bgc gc.Hsla, needsBg bool, adv, lineH float32) gpui.Element {
        seg := boxSegments[r]
        th := adv * 0.12
        if th < 1 {
                th = 1
        }
        if th > 2.5 {
                th = 2.5
        }
        if seg.heavy {
                th *= 1.8
        }
        cx := (adv - th) / 2
        tracks := []float32{cx}
        if seg.dbl {
                off := th * 1.1
                tracks = []float32{cx - off, cx + off}
        }
        cell := elements.NewDiv().W(ui.Px(adv)).H(ui.Px(lineH)).Flex().FlexCol().FlexShrink(0).MinW_0().MinH_0().OverflowHidden()
        if needsBg {
                cell = cell.BgColor(bgc)
        }
        band := func(h float32, vOn, hLeft, hRight bool) gpui.Element {
                type span struct{ x, w float32 }
                var spans []span
                if hLeft {
                        spans = append(spans, span{0, tracks[len(tracks)-1] + th})
                }
                if hRight {
                        spans = append(spans, span{tracks[0], adv - tracks[0]})
                }
                if vOn {
                        for _, tx := range tracks {
                                spans = append(spans, span{tx, th})
                        }
                }
                sort.Slice(spans, func(i, j int) bool { return spans[i].x < spans[j].x })
                var merged []span
                for _, s := range spans {
                        if len(merged) > 0 && s.x <= merged[len(merged)-1].x+merged[len(merged)-1].w {
                                last := &merged[len(merged)-1]
                                if end := s.x + s.w; end > last.x+last.w {
                                        last.w = end - last.x
                                }
                                continue
                        }
                        merged = append(merged, s)
                }
                row := elements.NewDiv().Flex().H(ui.Px(h)).FlexShrink(0).W(ui.Px(adv))
                x := float32(0)
                for _, s := range merged {
                        if s.x > x {
                                row = row.Child(elements.NewDiv().W(ui.Px(s.x - x)).H(ui.Px(h)).FlexShrink(0))
                        }
                        row = row.Child(elements.NewDiv().W(ui.Px(s.w)).H(ui.Px(h)).FlexShrink(0).BgColor(fgc))
                        x = s.x + s.w
                }
                return row
        }
        topH := (lineH - th) / 2
        botH := lineH - topH - th
        cell = cell.Child(band(topH, seg.vTop, false, false))
        cell = cell.Child(band(th, seg.vTop || seg.vBot, seg.hLeft, seg.hRight))
        cell = cell.Child(band(botH, seg.vBot, false, false))
        return cell
}

// isBlockRune reports whether r is a block element (U+2580–U+259F).
// These glyphs paint worse than any other class in fallback fonts
// (side bearings at anything but full cell width), so the grid
// renderer draws them as rects instead of glyphs.
func isBlockRune(r rune) bool {
        return r >= 0x2580 && r <= 0x259f
}

var lowerBlockFrac = map[rune]float32{'▁': 1.0 / 8, '▂': 2.0 / 8, '▃': 3.0 / 8, '▅': 5.0 / 8, '▆': 6.0 / 8, '▇': 7.0 / 8}
var leftBlockFrac = map[rune]float32{'▉': 7.0 / 8, '▊': 6.0 / 8, '▋': 5.0 / 8, '▍': 3.0 / 8, '▎': 2.0 / 8, '▏': 1.0 / 8}
var rightBlockFrac = map[rune]float32{'▕': 1.0 / 8}

// blockCellDiv renders one block-element cell as rects: the cell
// background (when the run carries one) fills the cell, and the
// block ink paints the fg-colored sub-rects (halves, quadrants,
// partials, shades) at exact cell fractions — pixel-faithful at any
// font, unlike the glyph.
func blockCellDiv(r rune, fgc, bgc gc.Hsla, needsBg bool, adv, lineH float32) gpui.Element {
        cell := elements.NewDiv().W(ui.Px(adv)).H(ui.Px(lineH)).FlexShrink(0).MinW_0().MinH_0().OverflowHidden()
        if needsBg {
                cell = cell.BgColor(bgc)
        }
        halfH := ui.Px(lineH / 2)
        halfW := ui.Px(adv / 2)
        quad := func(tl, tr, bl, br bool) gpui.Element {
                q := func(on bool) gpui.Element {
                        d := elements.NewDiv().W(halfW).H(halfH).FlexShrink(0)
                        if on {
                                d = d.BgColor(fgc)
                        }
                        return d
                }
                return cell.Flex().FlexCol().Child(elements.NewDiv().Flex().FlexShrink(0).Child(q(tl)).Child(q(tr))).Child(elements.NewDiv().Flex().FlexShrink(0).Child(q(bl)).Child(q(br)))
        }
        switch r {
        case '█':
                return cell.BgColor(fgc)
        case '▀':
                return cell.Child(elements.NewDiv().W(ui.Px(adv)).H(halfH).FlexShrink(0).BgColor(fgc))
        case '▄':
                return cell.Flex().FlexCol().Child(elements.NewDiv().W(ui.Px(adv)).H(halfH).FlexShrink(0)).Child(elements.NewDiv().W(ui.Px(adv)).H(halfH).FlexShrink(0).BgColor(fgc))
        case '▌':
                return cell.Flex().Child(elements.NewDiv().W(halfW).H(ui.Px(lineH)).FlexShrink(0).BgColor(fgc))
        case '▐':
                return cell.Flex().Child(elements.NewDiv().W(halfW).H(ui.Px(lineH)).FlexShrink(0)).Child(elements.NewDiv().W(halfW).H(ui.Px(lineH)).FlexShrink(0).BgColor(fgc))
        case '▚':
                return quad(true, false, false, true)
        case '▞':
                return quad(false, true, true, false)
        case '▙':
                return quad(true, false, true, true)
        case '▟':
                return quad(false, true, true, true)
        case '▖':
                return quad(false, false, true, false)
        case '▗':
                return quad(false, false, false, true)
        case '▘':
                return quad(true, false, false, false)
        case '▝':
                return quad(false, true, false, false)
        case '░':
                return cell.Child(elements.NewDiv().W(ui.Px(adv)).H(ui.Px(lineH)).FlexShrink(0).BgColor(fgc.Alpha(0.25)))
        case '▒':
                return cell.Child(elements.NewDiv().W(ui.Px(adv)).H(ui.Px(lineH)).FlexShrink(0).BgColor(fgc.Alpha(0.5)))
        case '▓':
                return cell.Child(elements.NewDiv().W(ui.Px(adv)).H(ui.Px(lineH)).FlexShrink(0).BgColor(fgc.Alpha(0.75)))
        case '▔':
                return cell.Child(elements.NewDiv().W(ui.Px(adv)).H(ui.Px(lineH / 8)).FlexShrink(0).BgColor(fgc))
        }
        if frac, ok := lowerBlockFrac[r]; ok {
                return cell.Flex().FlexCol().Child(elements.NewDiv().W(ui.Px(adv)).H(ui.Px(lineH * (1 - frac))).FlexShrink(0)).Child(elements.NewDiv().W(ui.Px(adv)).H(ui.Px(lineH * frac)).FlexShrink(0).BgColor(fgc))
        }
        if frac, ok := leftBlockFrac[r]; ok {
                return cell.Flex().Child(elements.NewDiv().W(ui.Px(adv * frac)).H(ui.Px(lineH)).FlexShrink(0).BgColor(fgc))
        }
        if frac, ok := rightBlockFrac[r]; ok {
                return cell.Flex().Child(elements.NewDiv().W(ui.Px(adv * (1 - frac))).H(ui.Px(lineH)).FlexShrink(0)).Child(elements.NewDiv().W(ui.Px(adv * frac)).H(ui.Px(lineH)).FlexShrink(0).BgColor(fgc))
        }
        return cell
}
func gridRow(cfg PaneConfig, t ui.Theme, selBg *gc.Hsla, cells []Cell, lineH float32, selLo, selHi int, hasSel bool, caretCol, caretShape int) gpui.Element {
        adv := cfg.CharAdvance
        if adv <= 0 {
                adv = 8
        }
        var sb strings.Builder
        var runDivs []gpui.Element

        type key struct {
                fg  vtColor
                bg  vtColor
                at  cellAttrs
                sel bool
        }
        var curKey key
        runStartCell := 0
        skipTail := false
        runColors := func(st key) (gc.Hsla, gc.Hsla, bool) {
                srcFg, srcBg := st.fg, st.bg
                if st.at&attrReverse != 0 {
                        srcFg, srcBg = srcBg, srcFg
                }
                if st.at&attrBold != 0 && !srcFg.rgb && !srcFg.def && srcFg.idx < 8 {
                        srcFg.idx += 8
                }
                fgc := termColor(srcFg, t, true)
                bgc := termColor(srcBg, t, false)
                if st.at&attrDim != 0 && st.at&attrBold == 0 {
                        fgc = fgc.Alpha(0.6)
                }
                if st.sel && selBg != nil {
                        bgc = *selBg
                }
                return fgc, bgc, st.sel || st.bg != defaultColor || st.at&attrReverse != 0
        }
        flush := func(endCell int) {
                if endCell <= runStartCell {
                        sb.Reset()
                        return
                }
                st := curKey
                fgc, bgc, needsBg := runColors(st)
                txt := sb.String()
                sb.Reset()
                run := text.TextRun{
                        Len:   len(txt),
                        Font:  font.Font{Family: "Monospace", Weight: boldWeight(st.at&attrBold != 0), Style: italicStyle(st.at&attrItalic != 0), Fallbacks: &termFontFallbacks},
                        Color: fgc,
                }
                if st.at&attrUnderline != 0 {
                        run.Underline = &style.UnderlineStyle{Thickness: 1}
                }
                // One fixed-width div per run: the div paints the run's
                // background at full row pitch (shaped-text run
                // backgrounds only cover the glyph box, leaving gaps
                // between rows), and its grid-exact width realigns the
                // next run even when a fallback glyph's advance differs
                // from the cell advance.
                d := elements.NewDiv().W(ui.Px(float32(endCell-runStartCell) * adv)).H(ui.Px(lineH)).
                        Flex().ItemsCenter().FlexShrink(0).MinW_0().MinH_0().OverflowHidden().WhitespaceNowrap()
                if needsBg {
                        d = d.BgColor(bgc)
                }
                d = d.Child(elements.NewText(txt).WithRuns([]text.TextRun{run}))
                runDivs = append(runDivs, d)
                runStartCell = endCell
        }
        // Trailing default-styled blanks collapse to nothing (a real terminal
        // does not paint past the last glyph); everything up to the last
        // content cell — inter-word spaces included — renders as runs.
        end := len(cells)
        for end > 0 {
                c := cells[end-1]
                if (c.R != ' ' && c.R != 0) || c.Bg != defaultColor || c.At != 0 || (hasSel && selLo <= end-1 && end-1 < selHi) {
                        break
                }
                end--
        }
        for i, c := range cells {
                if i >= end {
                        break
                }
                if skipTail {
                        skipTail = false
                        continue
                }
                selected := hasSel && i >= selLo && i < selHi
                r := c.R
                if r == 0 || c.Tail {
                        r = ' '
                }
                k := key{fg: c.Fg, bg: c.Bg, at: c.At, sel: selected}
                if isBlockRune(r) || isBoxRune(r) {
                        flush(i)
                        fgc, bgc, needsBg := runColors(k)
                        var cd gpui.Element
                        if isBoxRune(r) {
                                cd = boxCellDiv(r, fgc, bgc, needsBg, adv, lineH)
                        } else {
                                cd = blockCellDiv(r, fgc, bgc, needsBg, adv, lineH)
                        }
                        runDivs = append(runDivs, cd)
                        runStartCell = i + 1
                        curKey = key{}
                        sb.Reset()
                        continue
                }
                if r > 127 && runeWidth(r) > 0 {
                        // Non-ASCII glyphs (wide CJK/emoji, box drawing,
                        // symbols) shape in fallback fonts whose advance
                        // rarely equals the cell advance; inside a text
                        // run that drift shifts everything after them.
                        // Give each its own fixed-width div (2 cells for
                        // wide runes) so alignment resets per glyph.
                        flush(i)
                        wCells := runeWidth(r)
                        if wCells > 2 {
                                wCells = 2
                        }
                        if wCells < 1 {
                                wCells = 1
                        }
                        fgc, bgc, needsBg := runColors(k)
                        run := text.TextRun{
                                Len:   len(string(r)),
                                Font:  font.Font{Family: "Monospace", Weight: boldWeight(k.at&attrBold != 0), Style: italicStyle(k.at&attrItalic != 0), Fallbacks: &termFontFallbacks},
                                Color: fgc,
                        }
                        if k.at&attrUnderline != 0 {
                                run.Underline = &style.UnderlineStyle{Thickness: 1}
                        }
                        d := elements.NewDiv().W(ui.Px(float32(wCells) * adv)).H(ui.Px(lineH)).
                                Flex().ItemsCenter().FlexShrink(0).MinW_0().MinH_0().OverflowHidden().WhitespaceNowrap()
                        if needsBg {
                                d = d.BgColor(bgc)
                        }
                        d = d.Child(elements.NewText(string(r)).WithRuns([]text.TextRun{run}))
                        runDivs = append(runDivs, d)
                        runStartCell = i + wCells
                        curKey = key{}
                        sb.Reset()
                        if wCells == 2 {
                                skipTail = true
                        }
                        continue
                }
                if k != curKey {
                        flush(i)
                        curKey = k
                }
                sb.WriteRune(r)
        }
        flush(end)

        row := elements.NewDiv().
                H(ui.Px(lineH)).FlexShrink(0).Flex().MinH_0().OverflowHidden().Relative().
                Pl(ui.DefPx(termPadLeft)).
                WhitespaceNowrap()
        if len(runDivs) == 0 {
                row = row.Child(elements.NewText("").WithRuns([]text.TextRun{{Len: 0, Font: font.Font{Family: "Monospace", Fallbacks: &termFontFallbacks}, Color: t.Text}}))
        } else {
                for _, d := range runDivs {
                        row = row.Child(d)
                }
        }
        if caretCol >= 0 {
                // The block caret lives INSIDE its row's layout box, so it
                // shares the row's exact laid-out position: no body-height,
                // row-count or pitch arithmetic can drift it away from the
                // glyphs (the previous body-absolute caret, positioned from
                // the body top by logical pitch, rode up to half a line
                // high with many rows visible on scaled displays). The box
                // itself is the font's ascent+descent box (CaretTop/
                // CaretHeight, measured with the advance); the legacy
                // fallback is a full-cell block inset by 2px.
                boxOff, boxH := float32(2), lineH-3
                if cfg.CaretHeight > 0 {
                        boxOff, boxH = cfg.CaretTop, cfg.CaretHeight
                }
                wpx, hpx, top := adv, boxH, boxOff
                switch caretShape {
                case 4: // underline: a 3px bar on the caret box's bottom edge
                        hpx = 3
                        top = boxOff + boxH - 3
                case 6: // bar: a 2px vertical strip
                        wpx = 2
                }
                cursorEl := elements.NewDiv().
                        Absolute().Left(ui.Px(float32(caretCol) * adv)).Top(ui.Px(top)).
                        W(ui.Px(wpx)).H(ui.Px(hpx)).
                        Occlude().
                        OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) { w.StopPropagation() })
                if cfg.Focused {
                        cursorEl = cursorEl.BgColor(t.Accent.Alpha(0.45))
                } else {
                        cursorEl = cursorEl.Border_1().BorderColor(t.Accent.Alpha(0.8))
                }
                row = row.Child(cursorEl)
        }
        return row
}

func boldWeight(bold bool) font.FontWeight {
        if bold {
                return font.WeightBold
        }
        return font.WeightNormal
}

func italicStyle(italic bool) font.FontStyle {
        if italic {
                return font.StyleItalic
        }
        return font.StyleNormal
}

// rgbHsla builds an opaque theme color from RGB components.
func rgbHsla(r, g, b uint8) gc.Hsla {
        return gc.RGB(uint32(r)<<16 | uint32(g)<<8 | uint32(b)).Hsla()
}

// termColor maps a cell color to the theme: palette indexes 0-15 ride the
// Catppuccin terminal palette, 16-255 and RGB pass through directly.
func termColor(c vtColor, t ui.Theme, foreground bool) gc.Hsla {
        if c.def {
                if foreground {
                        return t.Text
                }
                return t.EditorBg
        }
        if c.rgb {
                return rgbHsla(c.r, c.g, c.b)
        }
        switch {
        case c.idx < 16:
                return termPalette(int(c.idx), t, foreground)
        case c.idx < 232:
                // xterm 6x6x6 color cube.
                n := int(c.idx) - 16
                lv := [6]uint8{0, 95, 135, 175, 215, 255}
                return rgbHsla(lv[n/36], lv[(n/6)%6], lv[n%6])
        default:
                v := uint8(8 + int(c.idx-232)*10)
                return rgbHsla(v, v, v)
        }
}

// termPalette maps the 16 ANSI colors to the theme (Catppuccin Mocha's
// terminal palette, the pane's existing mapping).
func termPalette(i int, t ui.Theme, foreground bool) gc.Hsla {
        if !foreground {
                // Background palette: dark but visible variants.
                switch i {
                case 0:
                        return t.Surface1
                case 7, 15:
                        return t.Overlay
                case 11:
                        return t.Yellow.Alpha(0.35)
                default:
                        h := termPalette(i, t, true)
                        return h.Alpha(0.35)
                }
        }
        switch i {
        case 0:
                return t.Dim
        case 1:
                return t.Red
        case 2:
                return t.Green
        case 3:
                return t.Yellow
        case 4:
                return t.Accent
        case 5:
                return t.Mauve
        case 6:
                return t.Teal
        case 7:
                return t.Text
        case 8:
                return t.Overlay
        case 9:
                return t.Red
        case 10:
                return t.Green
        case 11:
                return t.Yellow
        case 12:
                return t.Sky
        case 13:
                return t.Mauve
        case 14:
                return t.Teal
        case 15:
                return t.Text
        }
        return t.Text
}

// renderResizeStrip builds the 5px strip riding the dock's top edge: part
// of the grab area (the whole top part resizes the dock).
func renderResizeStrip(cfg PaneConfig, t ui.Theme) gpui.Element {
        return elements.NewDiv().
                ID(elements.ButtonID("terminal-resize-strip")).
                H(ui.Px(ui.TermResizeStrip)).FlexShrink(0).
                CursorRowResize().
                Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1.Alpha(0.6)) }).
                OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if ev.Button != platform.ButtonLeft {
                                return
                        }
                        if hb, ok := w.ListenerHitbox(); ok {
                                w.CapturePointer(hb.ID)
                        }
                        if cfg.ResizeActive != nil {
                                *cfg.ResizeActive = true
                        }
                        w.StopPropagation()
                }).
                OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
                        if !ev.Dragging() {
                                if cfg.ResizeActive != nil {
                                        *cfg.ResizeActive = false
                                }
                                return
                        }
                        if cfg.ResizeActive != nil && !*cfg.ResizeActive {
                                return
                        }
                        if cfg.OnResize != nil {
                                cfg.OnResize(ev.Position.Y.AsF32())
                        }
                        w.StopPropagation()
                }).
                OnMouseUp(func(ev platform.MouseUpEvent, w *gpui.Window) {
                        if cfg.ResizeActive != nil {
                                *cfg.ResizeActive = false
                        }
                        w.ReleasePointer()
                })
}

// Terminal dock chrome type scale: every glyph in the header lives inside
// a small box (tab, close square, action button), so the header pins an
// explicit text size and line height instead of the default 1rem/phi
// 26px line — which overflowed the 20px tab and made the close glyph hang
// below the tab's rounded rect.
const (
        termTabH       = 22.0
        termTabTextPx  = 12.0
        termTextLinePx = 16.0
        termClosePx    = 16.0
)

// renderHeader builds the dock header: one tab per terminal (the working
// directory's name, like the upstream editor's dock tabs) with a "+" button, and the
// clear / close actions at the right. The header is part of the resize
// grab area.
func renderHeader(cfg PaneConfig, t ui.Theme, snap Snapshot) gpui.Element {
        header := elements.NewDiv().
                ID(elements.ButtonID("terminal-header")).
                Flex().ItemsCenter().H(ui.Px(ui.TermHeaderH)).FlexShrink(0).
                Px(ui.DefPx(10)).Gap(ui.DefPx(6)).
                TextSize(ui.AbsPx(termTabTextPx)).LineHeight(ui.DefPx(termTextLinePx)).
                BgColor(t.Surface).
                CursorRowResize().
                OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if ev.Button != platform.ButtonLeft {
                                return
                        }
                        if hb, ok := w.ListenerHitbox(); ok {
                                w.CapturePointer(hb.ID)
                        }
                        if cfg.ResizeActive != nil {
                                *cfg.ResizeActive = true
                        }
                        w.StopPropagation()
                }).
                OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
                        if !ev.Dragging() {
                                if cfg.ResizeActive != nil {
                                        *cfg.ResizeActive = false
                                }
                                return
                        }
                        if cfg.ResizeActive != nil && !*cfg.ResizeActive {
                                return
                        }
                        if cfg.OnResize != nil {
                                cfg.OnResize(ev.Position.Y.AsF32())
                        }
                        w.StopPropagation()
                }).
                OnMouseUp(func(ev platform.MouseUpEvent, w *gpui.Window) {
                        if cfg.ResizeActive != nil {
                                *cfg.ResizeActive = false
                        }
                        w.ReleasePointer()
                }).
                OnClick(func(ev gpui.ClickEvent, w *gpui.Window) {
                        if ev.Down.ClickCount == 2 && cfg.OnMaximize != nil {
                                cfg.OnMaximize()
                                w.Refresh()
                        }
                })

        if len(cfg.Tabs) == 0 {
                // Single-terminal fallback: the dock's identity label.
                tab := elements.NewDiv().Flex().ItemsCenter().
                        Child(elements.NewText("Terminal").WithTextColor(t.Text))
                header = header.Child(tab)
        }
        for i, tab := range cfg.Tabs {
                header = header.Child(renderTermTab(cfg, t, i, tab))
        }
        if len(cfg.Tabs) > 0 && cfg.OnNewTab != nil {
                header = header.Child(headerButton(t, "+", "plus", "New terminal", t.Dim, func(w *gpui.Window) {
                        cfg.OnNewTab()
                        w.Refresh()
                }))
        }
        header = header.Child(elements.NewDiv().FlexGrow(1))

        if !snap.Alive {
                header = header.Child(elements.NewText("restart").WithTextColor(t.Overlay))
        }
        if cfg.OnMaximize != nil {
                // The dock's tool-window maximize as a chevron pair, the
                // upstream editor's terminal-panel idiom: up grows the dock
                // (into its maximized state), down restores it. The old
                // maximize-2/maximize-1 diagonal arrow pairs crammed six
                // strokes into a 14px button and read as a tangled scribble.
                icon, tip := "chevron-up", "Maximize terminal"
                if cfg.Maximized {
                        icon, tip = "chevron-down", "Restore terminal size"
                }
                header = header.Child(headerButton(t, icon, icon, tip, t.Dim, func(w *gpui.Window) {
                        cfg.OnMaximize()
                        w.Refresh()
                }))
        }
        header = header.Child(headerButton(t, "clear", "eraser", "Clear terminal", t.Dim, func(w *gpui.Window) {
                if cfg.OnClear != nil {
                        cfg.OnClear()
                }
                w.Refresh()
        }))
        header = header.Child(headerButton(t, "x", "x", "Hide terminal (Ctrl+`)", t.Dim, func(w *gpui.Window) {
                if cfg.OnTerminalToggle != nil {
                        cfg.OnTerminalToggle()
                }
                w.Refresh()
        }))
        return header
}

// renderTermTab builds one terminal tab: the working-directory name and a
// 16×16 close square, matching the upstream editor's dock tabs (title only — no prompt
// glyph; the active tab gets the highlighted background). Long titles
// truncate with an ellipsis so a wide working directory can't push the
// close square or the "+" button out of the header. The tab swallows
// mouse-down so the header's resize-drag never steals the click.
func renderTermTab(cfg PaneConfig, t ui.Theme, i int, tab Tab) gpui.Element {
        el := elements.NewDiv().
                ID(elements.ButtonID("terminal-tab-" + tab.Title)).
                Flex().ItemsCenter().Gap(ui.DefPx(5)).
                H(ui.Px(termTabH)).Px(ui.DefPx(7)).Rounded(ui.AbsPx(4)).
                MaxW(ui.Px(200)).
                WhitespaceNowrap().TextEllipsis().OverflowHidden().
                CursorPointer().
                OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if ev.Button != platform.ButtonLeft {
                                return
                        }
                        w.StopPropagation() // not a resize grab
                }).
                OnClick(func(ev gpui.ClickEvent, w *gpui.Window) {
                        if cfg.OnSelectTab != nil {
                                cfg.OnSelectTab(i)
                        }
                        w.Refresh()
                })
        if tab.Active {
                el = el.BgColor(t.Surface2)
                el = el.Child(elements.NewText(tab.Title).WithTextColor(t.Text))
        } else {
                el = el.Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) })
                el = el.Child(elements.NewText(tab.Title).WithTextColor(t.Dim))
        }
        if cfg.OnCloseTab != nil {
                el = el.Child(elements.NewDiv().
                        ID(elements.ButtonID(fmt.Sprintf("terminal-close-tab-%d", i))).TooltipBuilder(ui.Tooltip("Close terminal tab")).
                        FlexShrink(0).
                        Flex().ItemsCenter().JustifyCenter().
                        W(ui.Px(termClosePx)).H(ui.Px(termClosePx)).Rounded(ui.AbsPx(3)).
                        CursorPointer().
                        Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
                        OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                                if ev.Button == platform.ButtonLeft {
                                        w.StopPropagation()
                                }
                        }).
                        OnClick(func(ev gpui.ClickEvent, w *gpui.Window) {
                                cfg.OnCloseTab(i)
                                w.Refresh()
                        }).
                        Child(ui.Icon("x", t.Dim, 12)))
        }
        return el
}

// headerButton is a small flat action button (hover highlight only). The
// 16px line height inherited from the header keeps its glyph inside the
// 20px box.
func headerButton(t ui.Theme, id, icon, tip string, color gc.Hsla, onClick func(w *gpui.Window)) gpui.Element {
        return elements.NewDiv().
                ID(elements.ButtonID("terminal-" + id)).
                TooltipBuilder(ui.Tooltip(tip)).
                Flex().ItemsCenter().JustifyCenter().
                H(ui.Px(20)).Px(ui.DefPx(6)).Rounded(ui.AbsPx(4)).
                CursorPointer().
                Child(ui.Icon(icon, color, 14)).
                Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
                OnClick(func(ev gpui.ClickEvent, w *gpui.Window) { onClick(w) })
}

// termKey routes a keystroke to the shell (raw bytes — the shell owns
// line editing) with the upstream editor's clipboard bindings on top: ctrl-shift-c copies
// the selection, ctrl-shift-v pastes (bracketed), ctrl+` toggles the dock.
func termKey(cfg PaneConfig, ev platform.KeyDownEvent, w *gpui.Window) {
        k := ev.Keystroke
        mods := k.Modifiers
        secondary := mods.Control || mods.Platform

        if secondary && mods.Shift {
                switch k.Key {
                case "c":
                        if cfg.Term.HasSelection() {
                                if pw := w.PlatformWindow(); pw != nil {
                                        pw.WriteClipboard(platform.ClipboardItem{Text: cfg.Term.SelectedText()})
                                }
                        }
                        w.Refresh()
                        return
                case "v":
                        if pw := w.PlatformWindow(); pw != nil {
                                if item, ok := pw.ReadClipboard(); ok && item.Text != "" {
                                        cfg.Term.Paste(item.Text)
                                        w.Refresh()
                                }
                        }
                        return
                }
        }

        if secondary && k.Key == "`" {
                if cfg.OnTerminalToggle != nil {
                        cfg.OnTerminalToggle()
                }
                w.Refresh()
                return
        }

        // Everything else — letters, digits, Enter, arrows, Ctrl+C (0x03),
        // Tab, Escape — goes to the shell exactly as typed (the upstream editor's terminal
        // passes Escape through; Ctrl+` is the only local binding).
        cfg.Term.SendKey(k.Key, k.KeyChar, mods.Control, mods.Alt, mods.Shift)
        w.Refresh()
}
