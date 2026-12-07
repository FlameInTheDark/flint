package editor

import (
        "fmt"
        "math"
        "sort"
        "unicode"
        "unicode/utf8"

        gc "github.com/FlameInTheDark/go-gpui/color"
        "github.com/FlameInTheDark/go-gpui/elements"
        "github.com/FlameInTheDark/go-gpui/geometry"
        "github.com/FlameInTheDark/go-gpui/gpui"
        "github.com/FlameInTheDark/go-gpui/platform"
        "github.com/FlameInTheDark/go-gpui/style"
        "github.com/FlameInTheDark/go-gpui/text"

        "github.com/FlameInTheDark/flint/internal/ui"
)

// Metrics are the pane's fixed text metrics.
type Metrics struct {
        CharAdvance float32
        LineHeight  float32
}

// PaneHeight is the visible line count for a viewport of viewportH px.
func (m Metrics) VisibleLines(viewportH float32) int {
        if m.LineHeight <= 0 {
                return 1
        }
        n := int(viewportH / m.LineHeight)
        if n < 1 {
                n = 1
        }
        return n
}

// PaneConfig configures RenderPane. All callbacks run inside a workspace
// update (they mutate the buffer through OnEdit's update scope).
type PaneConfig struct {
        Buf     *Buffer
        Theme   ui.Theme
        Metrics Metrics
        Shaper  CodeShaper
        // CaretLineWidth comes from the styled shaping, not the monospace
        // advance estimate (fallback glyphs may be wider).
        CaretLineWidth float32
        // Scroll is the first visible line (virtualized scrolling). The
        // whole-row paths (keys, caret, seeks) read it; it is the scroll
        // target rounded to rows.
        Scroll int
        // ScrollF is the RENDERED scroll position in fractional rows (the
        // wheel ease). When it equals float32(Scroll) the pane renders
        // exactly as it always has; a fractional part shifts the visible
        // window between rows for the smooth glide.
        ScrollF float32
        // ViewportH is the pane height in px (for the visible line count).
        ViewportH float32
        // ScrollX is the code column's horizontal pixel offset (wide lines
        // pan; the gutter and the minimap rail stay fixed).
        ScrollX float32
        // ViewportW is the pane width in px (window minus the project
        // panel). 0 disables the horizontal scrollbar and the minimap rail
        // ( callers that do not know their width yet).
        ViewportW float32
        // ShowGutter toggles line numbers.
        ShowGutter bool
        // Debug markers use the existing gutter inset, even if numbers are hidden.
        // Line numbers in this set and ExecutionLine are one-based.
        Breakpoints   map[int]BreakpointMarker
        ExecutionLine int
        OnBreakpoint  func(line int)
        // ShowMinimap toggles the minimap rail right of the code (the upstream editor's
        // minimap; the settings panel switches it).
        ShowMinimap bool
        // ShowIndentGuides paints the thin vertical guide lines at each
        // indentation level (Xcode/VSCode-style indent guides). Guides only
        // occupy leading-whitespace cells: a guide is drawn at a tab stop
        // only when the row's first glyph starts further right, so the line
        // never touches a character. Blank lines inside a block keep their
        // guides via the nearest code line below.
        ShowIndentGuides bool
        // FontSizePx overrides the glyph size (0 = the window default). The
        // workspace passes the settings panel's font size here; the metrics
        // (CharAdvance, LineHeight) are measured at the same size so cursor
        // mapping stays exact.
        FontSizePx float32
        // Find highlights matches when non-nil.
        Find *FindState
        // Focus is the editor's keyboard focus handle.
        Focus gpui.FocusHandle
        // ReadOnly blocks text-changing edits (typing, paste, smart
        // pairs) while keeping cursor movement and selection working
        // (the API response viewer).
        ReadOnly bool
        // OnEdit applies a buffer mutation (the caller wraps its update).
        OnEdit func(f func(*Buffer))
        // OnScroll scrolls by whole lines (positive = down). Snap paths:
        // minimap/scrollbar seeks and caret scrolling land exactly.
        OnScroll func(delta int)
        // OnScrollTo seeks to an absolute first-visible line. Drag and
        // caret-scroll listeners can belong to an older frame (pointer
        // capture keeps delivering moves to a closure whose captured Scroll
        // no longer matches the live position, and relative deltas then
        // compound), so snap seeks prefer the absolute form when provided.
        OnScrollTo func(target int)
        // OnWheelScroll applies a raw wheel delta (fractional rows) through
        // the workspace's smooth-scroll ease. When nil the pane falls back
        // to OnScroll with the delta truncated to rows.
        OnWheelScroll func(deltaF float32)
        // OnScrollX applies a horizontal pixel delta (wheel / scrollbar).
        OnScrollX func(deltaPx float32)
        // OnContext opens a context menu at the position (right-click).
        OnContext func(pos geometry.Point[geometry.Pixels])
        // OnSave runs Ctrl+S.
        OnSave func()
        // OnFind runs Ctrl+F.
        OnFind func()
        // OnTerminalToggle runs Ctrl+`.
        OnTerminalToggle func()
        // OnKey gets first refusal for completion/documentation shortcuts.
        OnKey func(platform.KeyDownEvent) bool
        // OnDefinition requests the definition of the Ctrl-clicked symbol.
        OnDefinition func(offset int)
        // AutoClosePairs drives the smart auto-pairing keys (typing ( inserts
        // the closing half, selections wrap). The settings panel toggles it.
        AutoClosePairs bool
        // RainbowBrackets enables the depth-colored bracket pairs and the
        // caret's matching-bracket highlight (the settings panel toggles it).
        RainbowBrackets bool
        // CaretVisible drives the blinking caret (the workspace flips it on a
        // timer and forces it on around cursor activity).
        CaretVisible bool
        // DiffLines carries the buffer's per-line git working-tree marks
        // (1-based line → kind) for the gutter's change bars; nil or empty
        // shows no marks (no repository, clean file, or the async diff has
        // not landed yet).
        DiffLines map[int]LineDiffKind
        // DiffSegments is the same marks pre-folded into scrollbar spans
        // (see DiffScrollSegments). The workspace folds once per marks
        // update; the rail used to re-fold every frame, which re-sorted
        // every marked line on each paint.
        DiffSegments []ScrollSegment
        // MinimapDrag carries the minimap pointer gesture's click-vs-drag
        // state across frames. The element tree rebuilds every render and the
        // press/move/release closures may belong to different frames, so the
        // grab offset and the moved flag live in caller-owned storage; nil
        // gives every gesture a fresh frame-local state (bare-state callers,
        // single-frame tests).
        MinimapDrag *MinimapDragState
}

// MinimapDragState is one minimap pointer gesture (press..release): grab
// semantics for thumb drags, click-vs-drag disambiguation for the release
// jump. Stored by the workspace so the state survives frame rebuilds.
type MinimapDragState struct {
        // GrabOffset is the pointer's offset within the thumb at press (drag
        // keeps the thumb under the finger); outside-thumb presses store the
        // thumb half-height (jump-drag centers it, like a scrollbar).
        GrabOffset float32
        // PressY is the rail-local press position (moved detection).
        PressY float32
        // OnThumb reports a press within the thumb: drag-only (a release
        // without movement must not re-seek).
        OnThumb bool
        // Moved reports a drag past a small threshold: release then skips the
        // click jump so it cannot overwrite the drag's final position.
        Moved bool
        // Active spans press..release (a move listener on a later frame must
        // know a gesture is in flight).
        Active bool
}

type BreakpointMarker struct {
        Rejected bool
}

// Rail metrics: the minimap + vertical scrollbar column on the pane's
// right edge (the upstream editor's minimap lives left of the scrollbar).
const (
        MinimapWidth      = 96.0 // minimap block area
        VScrollWidth      = 10.0 // vertical scrollbar track
        RailWidth         = MinimapWidth + VScrollWidth + 12
        MinimapLineHeight = 3.0 // px per line in the minimap
        MinimapBlockH     = 2.0 // block height (1px gap)
        HScrollHeight     = 9.0 // horizontal scrollbar track
        // maxMinimapRunsPerLine caps the per-line token blocks so a
        // pathological line cannot blow up the minimap's paint cost.
        maxMinimapRunsPerLine = 14
)

// The highlight cache memoizes Highlight per (lang, line, context,
// palette): the code pane and minimap share the runs when computing
// geometry. Keys carry the language and the line's starting context (a
// raw string or block comment carried over from the previous lines) so
// the same text highlights differently per file type and per position.
//
// Entries age in two generations. When the current generation fills, it
// becomes the previous one and a fresh map takes its place — a plain
// clear-all emptied EVERY memoized line at once, and scrolling a long
// file then re-tokenized hundreds of lines inside a single frame (the
// minimap ring and the rows all missed together): periodic stutter that
// grew with the document. The swap keeps the previous generation
// reachable (a hit there promotes the entry into the current one), so
// the working set of a steady scroll never falls off a cliff, while
// memory stays bounded at twice the cap.
type highlightKey struct {
        lang, line string
        palette    Palette
        state      LineState
}

type highlightVal struct {
        runs  []text.TextRun
        state LineState // the context the next line starts in
}

var (
        highlightCachePrev = map[highlightKey]highlightVal{}
        highlightCacheCur  = map[highlightKey]highlightVal{}
)

// highlightCacheCap caps one cache generation (x2 total across both).
const highlightCacheCap = 16384

// HighlightCached returns Highlight's runs, memoized per line text + lang
// (top-of-file context).
func HighlightCached(line, lang string, p Palette) []text.TextRun {
        runs, _ := HighlightCachedIn(line, lang, StateNormal, p)
        return runs
}

// HighlightCachedIn is HighlightIn, memoized per (lang, line, context,
// palette). The starting context is part of the key: identical line text
// highlights differently inside a raw string than at the top level.
func HighlightCachedIn(line, lang string, st LineState, p Palette) ([]text.TextRun, LineState) {
        key := highlightKey{lang: lang, line: line, palette: p, state: st}
        if v, ok := highlightCacheCur[key]; ok {
                return v.runs, v.state
        }
        if v, ok := highlightCachePrev[key]; ok {
                highlightCacheCur[key] = v // promote into the current generation
                return v.runs, v.state
        }
        runs, end := HighlightIn(line, lang, st, p)
        if len(highlightCacheCur) >= highlightCacheCap {
                highlightCachePrev = highlightCacheCur
                highlightCacheCur = map[highlightKey]highlightVal{}
        }
        highlightCacheCur[key] = highlightVal{runs: runs, state: end}
        return runs, end
}

// GutterWidth returns the gutter's pixel width for a line count (the
// workspace reuses it to size popups against the code column; folds adds
// the fold-marker column).
func GutterWidth(lines int, adv float32, folds bool) float32 { return gutterWidth(lines, adv, folds) }

// GutterLeftInset is the gutter's left inset (logical px): the leftmost
// digits - or the code text when line numbers are hidden - never touch the
// pane's left edge (the upstream editor keeps the same breathing room).
const GutterLeftInset = 16.0

// GutterCodeGap is the clear separation (logical px) between the line
// numbers' right edge and the first code glyph: without it the code text
// touches the numbers column and the two visually blend together.
const GutterCodeGap = 16.0

// FoldGutterW is the fold-marker column's width (the chevron buttons in
// their own band left of the line numbers, like the fold gutter and
// glyph margin; added to the gutter only when the language can
// fold).
const FoldGutterW = 16.0

// CodeDividerGap is the portion of GutterCodeGap on the code side of the
// divider. Keeping it in the gutter's footprint leaves the text origin,
// clipping and pointer-to-column mapping identical when horizontally panned.
const CodeDividerGap = 6.0

// gutterWidth returns the gutter's pixel width for a line count.
func gutterWidth(lines int, adv float32, folds bool) float32 {
        digits := 1
        for n := lines; n >= 10; n /= 10 {
                digits++
        }
        w := GutterLeftInset + float32(digits)*adv + GutterCodeGap
        if folds {
                w += FoldGutterW
        }
        return w
}

// absF is the float32 absolute value.
func absF(v float32) float32 {
        if v < 0 {
                return -v
        }
        return v
}

// CodeViewportWidth is shared by the drawing and caret-reveal paths.
func CodeViewportWidth(paneWidth float32, lineCount int, advance float32, gutter, minimap, folds bool) float32 {
        width := paneWidth - 1
        if minimap && paneWidth > 0 {
                width -= RailWidth
        }
        if gutter {
                width -= gutterWidth(lineCount, advance, folds)
        } else {
                width -= GutterLeftInset
        }
        return max(40, width)
}

func CodeContentWidth(b *Buffer, advance, shapedLineWidth float32) float32 {
        return max(float32(b.MaxLineCols())*advance, shapedLineWidth) + 16
}

// maxScroll clamps the first visible line.
func maxScroll(totalLines, visible int) int {
        if totalLines <= visible {
                return 0
        }
        return totalLines - visible
}

// MaxScrollF is the wheel ease's largest scroll TARGET in fractional rows:
// the pixel-exact end of the document (scrollBeyondLastLine=false).
// The viewport is rarely a whole number of lines tall, so the whole-row
// ceiling (maxScroll) overshoots it: resting there pins the document's last
// line above the pane's bottom edge and strands the viewport's bottom slack
// as a blank strip. The exact ceiling is total - viewportH/lineH — the last
// line's bottom lands on the pane's bottom edge exactly, with the top row
// partially scrolled out (the pane paints it; see the row budget below).
// It never exceeds the whole-row ceiling by more than a row, and whole-row
// seek paths (keys, caret, scrollbar) keep snapping to maxScroll.
func MaxScrollF(totalLines, visible int, viewportH, lineH float32) float32 {
        maxInt := float32(maxScroll(totalLines, visible))
        if totalLines <= visible {
                return maxInt
        }
        exact := float32(totalLines) - viewportH/lineH
        if exact > maxInt {
                exact = maxInt // a viewportH/lineH above ceil would lie; stay whole-row
        }
        if exact < maxInt-1 {
                exact = maxInt - 1 // never more than one row below the whole-row ceiling
        }
        if exact < 0 {
                exact = 0
        }
        return exact
}

// RenderPane renders the interactive code pane: gutter, virtualized rows,
// selection, caret and the full editing keymap.
func RenderPane(cfg PaneConfig) gpui.Element {
        t := cfg.Theme
        buf := cfg.Buf
        m := cfg.Metrics
        lineH := max(1, m.LineHeight)

        total := buf.LineCount()
        visible := m.VisibleLines(cfg.ViewportH)
        scroll := min(max(cfg.Scroll, 0), maxScroll(total, visible))
        // The rendered position (fractional rows). At rest ScrollF == Scroll
        // and frac is 0: the render is bit-identical to the integer path.
        // Mid-ease the fractional part slides the window between rows. The
        // clamp stays on the whole-row ceiling: wheel targets stop earlier,
        // at MaxScrollF (the pixel-exact document end), but caret and
        // scrollbar seeks may legitimately render up to the last whole row.
        scrollF := cfg.ScrollF
        if scrollF < 0 {
                scrollF = 0
        }
        if maxF := float32(maxScroll(total, visible)); scrollF > maxF {
                scrollF = maxF
        }
        firstF := float32(math.Floor(float64(scrollF)))
        frac := scrollF - firstF
        first := int(firstF)

        // Folding: ranges for the language (nil when it cannot fold). A
        // scroll that lands inside a collapsed region rests on the first
        // line after it — the view never shows mid-fold.
        lang, palette := buf.LanguageOf(), paletteOf(t)
        folds := buf.FoldRanges() // memoize + validate the folded set for this revision
        foldable := Foldable(lang)
        if foldable {
                for {
                        f := buf.foldedRangeContaining(first)
                        if f == nil {
                                break
                        }
                        // Step past the whole collapsed region. A fold that
                        // ends on the document's last line steps to total
                        // (no rows left to paint); clamping back to
                        // total-1 would land inside the fold again and
                        // loop forever.
                        first = f.End + 1
                }
        }

        gutterW := gutterWidth(total, m.CharAdvance, foldable)
        if !cfg.ShowGutter {
                // Line numbers hidden: the gutter collapses to the left inset alone,
                // so the code text keeps a small gap from the pane's left edge
                // instead of touching it (the old always-rendered full-width strip
                // also kept drawing the numbers it was supposed to hide).
                gutterW = GutterLeftInset
        }
        shifted := frac > 0.0005
        // The painted rows: buffer lines from `first`, advancing through
        // collapsed regions, up to the row budget. Without folds this is
        // exactly the consecutive first..first+budget-1 range. The budget
        // covers the partially visible bottom row whenever the viewport is
        // not a whole number of lines tall: `visible` floors the height
        // ratio, so the slack under the last full row holds the TOP of the
        // next line, and every editor paints it. Skipping it culled a line
        // that was still on screen — the bottom strip went blank as soon
        // as a scroll settled ("the bottom line disappears too early").
        // The fractional wheel slide can reveal one more row on top.
        budget := visible
        if slack := cfg.ViewportH - float32(visible)*lineH; slack > 0.5 {
                budget++ // the partially visible bottom row
        }
        if shifted {
                budget++ // the slide reveals one more row at the bottom edge
        }
        rows := make([]int, 0, budget)
        for line, n := first, 0; line < total && n < budget; line = buf.NextVisible(line) {
                rows = append(rows, line)
                n++
        }
        if len(rows) == 0 && total > 0 {
                rows = append(rows, min(first, total-1))
        }
        // Buffer line -> painted row index (the fold mapping for hit tests).
        rowOf := make(map[int]int, len(rows))
        for i, line := range rows {
                rowOf[line] = i
        }

        // Indent guides: per visible row, the display column of the line's
        // first glyph (tabs expanded). Blank lines inherit the nearest
        // non-blank line below (else 0) so the guides run through the empty
        // lines inside a block. The painter draws a guide only at tab stops
        // strictly inside that whitespace run, so no guide line ever touches
        // a character on the row it marks.
        guideUnit := TabSize()
        if guideUnit < 1 {
                guideUnit = 4
        }
        guideIndent := make([]int, len(rows))
        if cfg.ShowIndentGuides {
                below := 0
                for r := len(rows) - 1; r >= 0; r-- {
                        cols, blank := indentDisplayCols(buf.Line(rows[r]))
                        if blank {
                                guideIndent[r] = below
                        } else {
                                guideIndent[r] = cols
                                below = cols
                        }
                }
        }

        // Local helpers operating through the update callback.
        // Per-buffer element-ID suffix: split panes must not share hitbox
        // keys (pointer capture matches by key, so a click in one pane
        // would otherwise fire the other's handlers too).
        idSuffix := fmt.Sprintf("-%p", buf)
        edit := func(f func(*Buffer)) {
                if cfg.ReadOnly {
                        rev := buf.Revision
                        cur, anc := buf.Cursor, buf.Anchor
                        cfg.OnEdit(f)
                        if buf.Revision != rev {
                                buf.Undo()
                                buf.Cursor, buf.Anchor = cur, anc
                        }
                        return
                }
                cfg.OnEdit(f)
        }

        // ---------------------------------------------------------------------------
        // Horizontal geometry: the code column pans wide lines like any
        // editor (the gutter and the minimap rail stay put).
        // ---------------------------------------------------------------------------
        railW := float32(0)
        if cfg.ViewportW > 0 && cfg.ShowMinimap {
                railW = RailWidth
        }
        codeW := CodeViewportWidth(cfg.ViewportW, total, m.CharAdvance, cfg.ShowGutter, cfg.ShowMinimap, foldable)
        contentW := CodeContentWidth(buf, m.CharAdvance, cfg.CaretLineWidth)
        maxScrollX := contentW - codeW
        if maxScrollX < 0 {
                maxScrollX = 0
        }
        scrollX := cfg.ScrollX
        if scrollX < 0 {
                scrollX = 0
        }
        if scrollX > maxScrollX {
                scrollX = maxScrollX
        }

        // Cross-line highlighting context per line (raw strings, block
        // comments, triple quotes): memoized on the buffer per revision.
        states := buf.LineStates(lang)
        // Rainbow brackets: per-line start depths (memoized per revision,
        // the same cost class as the highlight states) plus the caret's
        // matching bracket — both endpoints get the match background
        // (the matching-bracket highlight).
        depths := buf.LineBracketDepths(lang)
        rainbow := cfg.RainbowBrackets && palette.Brackets[0].A > 0 && hasBrackets(lang)
        var matchOffs []int
        if rainbow {
                if off, _, ok := buf.bracketAtCursor(); ok {
                        if pair, ok := buf.bracketMatchOf(off, lang, states, depths); ok {
                                matchOffs = []int{off, pair}
                        }
                }
        }
        lines := make([]codeLine, len(rows))
        // Use the laid-out rows, not viewport Y divided by a nominal height.
        // Their actual positions include any fractional vertical pan and flex
        // positioning that the frame used. Extrapolation is only for drags or
        // caret clicks outside the laid-out rows (e.g. below the last line).
        lineForY := func(w *gpui.Window, y geometry.Pixels, extrapolate bool) (int, bool) {
                if len(lines) == 0 {
                        return 0, false
                }
                // Rows inside kit-mounted subtrees may have no recorded bounds
                // (ElementBounds returns zero): fall back to the listener
                // hitbox top minus the fractional pan.
                if b0 := w.ElementBounds(lines[0].row); b0.Size.Width.AsF32() == 0 && b0.Size.Height.AsF32() == 0 {
                        hb, ok := w.ListenerHitbox()
                        if !ok {
                                return 0, false
                        }
                        topY := hb.Bounds.Origin.Y.AsF32() - frac*lineH
                        idx := int(math.Floor(float64((y.AsF32() - topY) / lineH)))
                        if !extrapolate && (idx < 0 || idx >= len(rows)) {
                                return 0, false
                        }
                        if idx < 0 {
                                idx = 0
                        }
                        if idx >= len(rows) {
                                idx = len(rows) - 1
                        }
                        return rows[idx], true
                }
                slot := sort.Search(len(lines), func(i int) bool {
                        return y < w.ElementBounds(lines[i].row).Bottom()
                })
                if slot < len(lines) && y >= w.ElementBounds(lines[slot].row).Origin.Y {
                        return rows[slot], true
                }
                if !extrapolate {
                        return 0, false
                }
                // Dragging below the painted rows: walk the visible-line chain
                // (fold-aware) from the first painted line.
                startY := w.ElementBounds(lines[0].row).Origin.Y
                idx := int(math.Floor(float64((y - startY).AsF32() / lineH)))
                row := rows[0]
                for k := 0; k < idx; k++ {
                        row = buf.NextVisible(row)
                }
                return min(max(row, 0), total-1), true
        }
        lineAt := func(line int, w *gpui.Window, fallbackX float32) (codeLine, *text.LineLayout, float32) {
                if rowIdx, ok := rowOf[line]; ok {
                        l := lines[rowIdx]
                        if l.element != nil {
                                if shaped := l.element.Layout(); shaped != nil {
                                        // Kit-mounted subtrees may lack recorded bounds: fall back
                                        // to the caller's hitbox-derived origin (scroll applied).
                                        if b := w.ElementBounds(l.element); b.Size.Width.AsF32() > 0 || b.Size.Height.AsF32() > 0 {
                                                return l, shaped, b.Origin.X.AsF32()
                                        }
                                        return l, shaped, fallbackX + visualOriginShift(shaped).AsF32()
                                }
                        }
                }
                // Dragging past the viewport can target a row that wasn't painted.
                l := newCodeLine(buf.Line(line))
                shaped := cfg.Shaper.shape(l, lang, palette)
                return l, shaped, fallbackX + visualOriginShift(shaped).AsF32()
        }
        // positionToOffset maps through the actual laid-out text origin and
        // shaped caret slots, then takes the result back to a buffer byte.
        positionToOffset := func(pos geometry.Point[geometry.Pixels], w *gpui.Window) int {
                bounds := geometry.Bounds[geometry.Pixels]{}
                if hb, ok := w.ListenerHitbox(); ok {
                        bounds = hb.Bounds
                }
                line, ok := lineForY(w, pos.Y, true)
                if !ok {
                        return 0
                }
                l, shaped, originX := lineAt(line, w, bounds.Origin.X.AsF32()-scrollX)
                return buf.LCToOffset(line, l.caretAt(shaped, pos.X.AsF32()-originX))
        }

        // Navigation must target the glyph actually clicked, rather than the
        // nearest caret boundary (which can resolve blank space to an unrelated
        // identifier on the previous line or at the end of a line).
        positionToSymbol := func(pos geometry.Point[geometry.Pixels], w *gpui.Window) (int, bool) {
                hb, ok := w.ListenerHitbox()
                if !ok {
                        return 0, false
                }
                if pos.Y < hb.Bounds.Origin.Y || pos.Y >= hb.Bounds.Bottom() {
                        return 0, false
                }
                line, ok := lineForY(w, pos.Y, false)
                if !ok {
                        return 0, false
                }
                l, shaped, originX := lineAt(line, w, hb.Bounds.Origin.X.AsF32()-scrollX)
                if shaped == nil || l.display == "" {
                        return 0, false
                }
                penX := geometry.Px(pos.X.AsF32()-originX) + shaped.XForIndex(0)
                index, inside := shaped.IndexForX(penX)
                if penX < 0 || !inside || index < 0 || index >= len(l.display) {
                        return 0, false
                }
                byteCol, _ := l.sourceByte(index)
                if byteCol >= len(l.source) {
                        return 0, false
                }
                r, _ := utf8.DecodeRuneInString(l.source[byteCol:])
                if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && r != '_' && r != '$' {
                        return 0, false
                }
                return buf.LCToOffset(line, byteCol), true
        }

        // scrollIntoView keeps the cursor's line visible. Fold-aware: the
        // caret's own painted row (if any) means it is already on screen —
        // hidden lines above it must not trigger a scroll.
        scrollIntoView := func() {
                line, _ := buf.OffsetToLC(buf.Cursor)
                if rowIdx, ok := rowOf[line]; ok && rowIdx < visible {
                        return
                }
                s := scroll
                if line < s {
                        s = line
                }
                if line > s+visible-1 {
                        s = line - visible + 1
                }
                if s != scroll {
                        final := s
                        if cfg.OnScrollTo != nil {
                                cfg.OnScrollTo(final)
                        } else {
                                cfg.OnScroll(final - cfg.Scroll)
                        }
                }
        }

        selStart, selEnd := buf.Selection()
        // One cursor-line lookup per frame: the previous version called
        // isCursorLine per gutter row and per code row, each converting the
        // cursor offset to a line (an O(document) scan in the old buffer).
        cursorLine, _ := buf.OffsetToLC(buf.Cursor)

        // ---------------------------------------------------------------------------
        // Gutter column
        // ---------------------------------------------------------------------------
        // WhitespaceNowrap keeps the fit-content rows from ever wrapping their
        // number: the row hugs the text (align-items: flex-end), so the text's
        // available width equals its own shaped width and scale-dependent
        // rounding could wrap 3-digit numbers onto a phantom second row (the
        // "broken after line 99" Windows bug). The numbers use the same
        // monospace face as the code, so gutterWidth's advance estimate
        // matches the rendered width and right-aligned numbers keep a slack
        // margin instead of touching the border.
        gutter := elements.NewDiv().Flex().FlexCol().ItemsEnd().FlexShrink(0).
                WhitespaceNowrap().
                W(ui.Px(gutterW)).BgColor(t.Surface).Relative()
        if !cfg.ShowGutter {
                // Hidden: an invisible slim spacer (editor background, no
                // border, NO number rows) holding the code column off the
                // pane's left edge. The old branch only recolored the strip
                // and kept drawing the numbers it was supposed to hide.
                gutter = elements.NewDiv().FlexShrink(0).
                        W(ui.Px(gutterW)).BgColor(t.EditorBg)
        }
        if cfg.FontSizePx > 0 {
                gutter = gutter.TextSize(ui.AbsPx(cfg.FontSizePx))
        }
        // The wheel ease slides the window between rows: the rows move into
        // an absolutely positioned wrapper shifted by the fractional part
        // (the same Absolute().Left pan the wide-line rows use). At rest the
        // wrapper is skipped and the structure is exactly the integer path's.
        var gutterRows *elements.Div
        if shifted && cfg.ShowGutter {
                gutterRows = elements.NewDiv().
                        Absolute().Right(ui.Px(0)).Top(ui.Px(-frac * lineH)).
                        Flex().FlexCol().ItemsEnd()
        }
        if cfg.ShowGutter {
                for _, i := range rows {
                        numColor := t.Dim
                        cursorLine := cursorLine == i
                        if cursorLine {
                                numColor = t.Accent
                        }
                        num := fmt.Sprintf("%d", i+1)
                        numRow := elements.NewDiv().
                                H(ui.Px(lineH)).FlexShrink(0).Flex().ItemsCenter().Pr(ui.DefPx(GutterCodeGap)).
                                Child(elements.NewText(num).WithRuns([]text.TextRun{
                                        {Len: len(num), Font: mono(false), Color: numColor},
                                }))
                        if gutterRows != nil {
                                gutterRows = gutterRows.Child(numRow)
                        } else {
                                gutter = gutter.Child(numRow)
                        }
                }
        }
        if gutterRows != nil {
                gutter = gutter.Child(gutterRows)
        }
        if cfg.ShowGutter {
                gutter.Child(elements.NewDiv().Absolute().Right(ui.Px(0)).Top(ui.Px(0)).Bottom(ui.Px(0)).
                        W(ui.Px(CodeDividerGap)).BgColor(t.EditorBg).
                        Child(ui.EdgeStrip("l", t.Surface1)))
        }
        if cfg.OnBreakpoint != nil || cfg.ExecutionLine > 0 {
                gutter.Relative()
                markers := elements.NewDiv().Absolute().Left(ui.Px(0)).Top(ui.Px(-frac * lineH)).W(ui.Px(GutterLeftInset)).Flex().FlexCol()
                for _, i := range rows {
                        marker := elements.NewDiv().H(ui.Px(lineH)).FlexShrink(0).Flex().ItemsCenter().JustifyCenter()
                        if cfg.OnBreakpoint != nil {
                                marker.CursorPointer().Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) })
                        }
                        if i+1 == cfg.ExecutionLine {
                                marker.Child(elements.NewText("›").WithTextColor(t.Yellow))
                        } else if bp, ok := cfg.Breakpoints[i+1]; ok {
                                dot := elements.NewDiv().W(ui.Px(8)).H(ui.Px(8)).Rounded(ui.AbsPx(4)).Border_1().BorderColor(t.Red)
                                if !bp.Rejected {
                                        dot.BgColor(t.Red)
                                }
                                marker.Child(dot)
                        }
                        markers.Child(marker)
                }
                gutter.Child(markers)
        }
        // Fold markers: chevron buttons in their own band LEFT of the line
        // numbers (the fold gutter and glyph margin). Headers show
        // down/right chevrons; clicking toggles the region. The band sits
        // between the breakpoint strip and the numbers, so a chevron never
        // overlaps a digit and the hover highlight is a small rounded button
        // around the glyph only — not a full-height strip.
        if foldable && cfg.ShowGutter {
                gutter.Relative()
                foldLeft := float32(0)
                if cfg.OnBreakpoint != nil || cfg.ExecutionLine > 0 {
                        foldLeft = GutterLeftInset // keep the breakpoint strip clear
                }
                foldCol := elements.NewDiv().
                        Absolute().Left(ui.Px(foldLeft)).Top(ui.Px(-frac * lineH)).
                        W(ui.Px(FoldGutterW)).Flex().FlexCol()
                for _, i := range rows {
                        cell := elements.NewDiv().H(ui.Px(lineH)).FlexShrink(0).Flex().ItemsCenter().JustifyCenter()
                        if f, ok := buf.FoldAt(i); ok {
                                folded := buf.IsFolded(i)
                                icon, tip := "chevron-down", "Fold"
                                if folded {
                                        icon, tip = "chevron-right", "Unfold"
                                }
                                start := f.Start
                                cell = cell.Child(elements.NewDiv().
                                        W(ui.Px(FoldGutterW)).H(ui.Px(FoldGutterW)).
                                        Rounded(ui.AbsPx(4)).
                                        Flex().ItemsCenter().JustifyCenter().
                                        ID(elements.ButtonID(fmt.Sprintf("fold-chev-%d%s", start, idSuffix))).
                                        CursorPointer().
                                        Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
                                        TooltipBuilder(ui.Tooltip(tip)).
                                        OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                                                if ev.Button != platform.ButtonLeft {
                                                        return
                                                }
                                                edit(func(b *Buffer) { b.ToggleFold(start) })
                                                w.StopPropagation()
                                                w.Refresh()
                                        }).
                                        Child(ui.Icon(icon, t.Dim, 12)))
                        }
                        foldCol = foldCol.Child(cell)
                }
                gutter.Child(foldCol)
        }
        // Git change bars: a thin colored band between the line numbers and
        // the divider — added lines carry a green bar, changed lines a blue
        // one, and a removed range collapses into a wide red marker on the
        // line where the removal lands. Contiguous lines of one kind merge
        // into ONE continuous bar (the gutter convention — a changed block
        // reads as a single strip, never a stack of stubs). The band rides
        // an absolutely positioned wrapper (the fractional-scroll ease
        // slides it with the rows), sits inside the numbers' reserved right
        // padding, and never overlaps a digit or the fold/breakpoint bands.
        //
        // The runs paint through one canvas (plain axis-aligned rects, no
        // corner radii): a div stack per frame cost layout nodes and the
        // rasterizer's expensive rounded path for what is visually a crisp
        // 3px bar — the same change the scrollbar's segments got.
        if cfg.ShowGutter && len(cfg.DiffLines) > 0 {
                runs := DiffGutterRuns(rows, cfg.DiffLines)
                colH := float32(len(rows)) * lineH
                diffCol := elements.NewCanvas(nil, func(bounds geometry.Bounds[geometry.Pixels], w *gpui.Window) {
                        y := float32(0)
                        for _, run := range runs {
                                h := float32(run.Rows) * lineH
                                var bg gc.Background
                                switch run.Kind {
                                case DiffAdded, DiffModified:
                                        color := t.Green
                                        if run.Kind == DiffModified {
                                                color = t.Sky
                                        }
                                        bg = gc.SolidBackground(color)
                                        b := bounds
                                        b.Origin.X = b.Origin.X.Add(geometry.Px(GitGutterW - GitMarkW))
                                        b.Origin.Y = b.Origin.Y.Add(geometry.Px(y))
                                        b.Size = geometry.SizePixels(GitMarkW, h)
                                        w.PaintQuad(style.Style{Background: &bg}, b)
                                case DiffDeleted:
                                        // Removal markers stay per-line (the wide red tick,
                                        // vertically centered on the landing row).
                                        bg = gc.SolidBackground(t.Red)
                                        b := bounds
                                        b.Origin.X = b.Origin.X.Add(geometry.Px(1))
                                        b.Origin.Y = b.Origin.Y.Add(geometry.Px(y + (lineH-3)/2))
                                        b.Size = geometry.SizePixels(GitGutterW-1, 3)
                                        w.PaintQuad(style.Style{Background: &bg}, b)
                                }
                                y += h
                        }
                }).Absolute().Right(ui.Px(CodeDividerGap)).Top(ui.Px(-frac * lineH)).
                        W(ui.Px(GitGutterW)).H(ui.Px(colH))
                gutter.Child(diffCol)
        }
        // Gutter clicks place the cursor at the clicked line's start (the code
        // column's own handlers cover only the code area to their right);
        // right-click still opens the editor context menu.
        gutter.OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                if ev.Button != platform.ButtonLeft {
                        return
                }
                var left float32
                if hb, ok := w.ListenerHitbox(); ok {
                        left = hb.Bounds.Origin.X.AsF32()
                }
                if cfg.OnBreakpoint != nil && ev.Position.X.AsF32()-left < GutterLeftInset {
                        if line, ok := lineForY(w, ev.Position.Y, false); ok {
                                cfg.OnBreakpoint(line + 1)
                        }
                        w.StopPropagation()
                        w.Refresh()
                        return
                }
                if line, ok := lineForY(w, ev.Position.Y, true); ok {
                        edit(func(b *Buffer) { b.SetCursor(b.LineStart(line)) })
                }
                w.StopPropagation()
                w.Refresh()
        })
        if cfg.OnContext != nil {
                gutter.OnRightDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if line, ok := lineForY(w, ev.Position.Y, true); ok {
                                edit(func(b *Buffer) { b.SetCursor(b.LineStart(line)) })
                        }
                        cfg.OnContext(ev.Position)
                        w.StopPropagation()
                        w.Refresh()
                })
        }

        // The gutter's right hairline is a solid strip, not a border: a
        // bordered quad walks the per-pixel SDF raster path over its WHOLE
        // area (the gutter spans the pane's full height), while the strip
        // paints the same line on the solid fast path. Appended after every
        // gutter child so it paints over row content exactly where the
        // border sat (inside the gutter bounds).
        gutter = gutter.Child(ui.EdgeStrip("r", t.EditorBg))

        // ---------------------------------------------------------------------------
        // Code column
        // ---------------------------------------------------------------------------
        // The pointer handlers live HERE (not on the pane): the code column's
        // hitbox origin is the exact text origin, so positionToOffset never
        // estimates the gutter width. The mouse-down captures the pointer for
        // the whole gesture, so drag-selection keeps extending while the
        // cursor moves over the gutter, the rail or past the window edges.
        code := elements.NewDiv().
                ID(elements.ButtonID("editor-code" + idSuffix)).
                Flex().FlexCol().Flex1().Relative().
                CursorText(). // the code text surface gets the I-beam caret cursor
                OverflowHidden()
        if cfg.FontSizePx > 0 {
                code = code.TextSize(ui.AbsPx(cfg.FontSizePx))
        }
        // The wheel ease slides the window between rows: rows move into an
        // absolutely positioned wrapper shifted by the fractional part (see
        // the gutter wrapper). At rest the structure is the integer path's.
        var codeRows *elements.Div
        if shifted {
                codeRows = elements.NewDiv().
                        Absolute().Left(ui.Px(0)).Top(ui.Px(-frac * lineH)).
                        Flex().FlexCol()
        }
        var firstRowElement gpui.Element
        var rowEls []gpui.Element
        for rowIdx, i := range rows {
                lineText := buf.Line(i)
                lineStart := buf.LineStart(i)
                cursorLine := cursorLine == i

                row := elements.NewDiv().
                        H(ui.Px(lineH)).FlexShrink(0).Flex().ItemsCenter().Relative().
                        WhitespaceNowrap()
                if cursorLine {
                        row = row.BgColor(t.Accent.Alpha(0.10))
                }
                if i+1 == cfg.ExecutionLine {
                        row = row.BgColor(t.Yellow.Alpha(0.18))
                }

                // Shaping and styling take byte indices in the tab-expanded text.
                l := newCodeLine(lineText)
                startState := StateNormal
                if i < len(states) {
                        startState = states[i]
                }
                runs, _ := HighlightCachedIn(l.display, lang, startState, palette)
                if len(runs) == 0 && l.display == "" {
                        runs = []text.TextRun{{Len: 0, Font: mono(false), Color: t.Text}}
                }
                // Rainbow brackets: repaint the six pair characters by their
                // nesting depth (depths[0] is the depth the line starts at, so
                // pairs spanning lines keep one color end to end). Matching
                // brackets then get the match background; selection and find
                // overlays apply after and win over both.
                if rainbow {
                        startDepth := 0
                        if i < len(depths) {
                                startDepth = int(depths[i])
                        }
                        if hits, _ := bracketScanIn(l.display, lang, startState, startDepth); len(hits) > 0 {
                                runs = paintBrackets(runs, hits, palette)
                        }
                        for _, off := range matchOffs {
                                if off >= lineStart && off < lineStart+len(lineText) {
                                        s0 := l.displayByte(off - lineStart)
                                        runs = splitRunsWithBg(runs, s0, s0+1, false, true, nil, &palette.BracketMatch)
                                }
                        }
                }
                var spans []Span
                if cfg.Find != nil {
                        for _, mt := range cfg.Find.MatchesOnLine(lineStart, lineStart+len(lineText)) {
                                s0 := l.displayByte(mt[0] - lineStart)
                                s1 := l.displayByte(mt[1] - lineStart)
                                if s1 > s0 {
                                        spans = append(spans, Span{Start: s0, End: s1})
                                }
                        }
                }
                if selEnd > selStart {
                        s0 := l.displayByte(selStart - lineStart)
                        s1 := l.displayByte(selEnd - lineStart)
                        if s1 > s0 {
                                spans = append(spans, Span{Start: s0, End: s1, Sel: true})
                        }
                }
                runs = OverlaySpans(runs, spans, t.SelectionBackground(), t.MatchBackground())
                textEl := elements.NewText(l.display).WithRuns(runs)
                l.element = textEl
                if rowIdx == 0 {
        firstRowElement = textEl
                }

                textLeft := -scrollX
                if text.IsRTL(l.display) {
                        textLeft += visualOriginShift(cfg.Shaper.shape(l, lang, palette)).AsF32()
                }
                if textLeft != 0 {
                        row = row.Child(elements.NewDiv().
                                Absolute().Left(ui.Px(textLeft)).Child(textEl))
                } else {
                        row = row.Child(textEl)
                }

                // Collapsed fold placeholder: the `{…}` inline summary
                // (paren blocks show a bare `…`). Clicking it expands the
                // region again, like every editor's ghost marker.
                if f, ok := buf.FoldAt(i); ok && buf.IsFolded(i) {
                        ph := " {…}"
                        if f.Paren {
                                ph = " …"
                        }
                        start := f.Start
                        phEl := elements.NewDiv().
                                ID(elements.ButtonID(fmt.Sprintf("fold-ph-%d%s", start, idSuffix))).
                                Flex().ItemsCenter().CursorPointer().
                                TooltipBuilder(ui.Tooltip("Unfold")).
                                OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                                        if ev.Button != platform.ButtonLeft {
                                                return
                                        }
                                        edit(func(b *Buffer) { b.Unfold(start) })
                                        w.StopPropagation()
                                        w.Refresh()
                                }).
                                Child(elements.NewText(ph).WithRuns([]text.TextRun{
                                        {Len: len(ph), Font: mono(false), Color: t.Dim},
                                }))
                        row = row.Child(phEl)
                }

                // Caret. Two device-independent px wide so it survives rounding
                // (a 1.5px bar rounds to a single faint pixel merged with the
                // glyph's left bearing - effectively invisible). It blinks like
                // any other editor: the workspace toggles CaretVisible on a
                // timer and forces it on around cursor activity.
                //
                // The overlay element stays MOUNTED while the caret blinks —
                // only the paint callback skips drawing when hidden. Toggling
                // the element on and off used to restructure the tree twice a
                // second, renumbering every positional element id after the
                // editor and wiping the dock panels' per-element state (their
                // tooltips' 500ms show delay never elapsed on a stationary
                // hover, so profiler/vulncheck tooltips never appeared).
                if cursorLine {
                        row = row.Child(l.caretOverlay(cursorCol(buf, lineStart), lineH, t.Accent, cfg.CaretVisible))
                }
                l.row = row
                lines[rowIdx] = l
                rowEls = append(rowEls, row)
        }
        // The indent guides ride the rows' wrapper so the fractional scroll
        // slide keeps them glued to the code lines (one canvas per frame paints
        // every visible guide segment; paint callbacks do not inherit the pane
        // overflow clip, so the quads clip themselves to the code column).
        //
        // The canvas mounts BEFORE the row elements: the frame is one painter's
        // sequence in tree order, so the guide quads land under the glyphs.
        // Quads are placed only at tab stops strictly inside the row's leading
        // whitespace run, so no segment ever sits beside or across ink — every
        // quad lies on space/tab cells with only whitespace around it.
        if cfg.ShowIndentGuides && firstRowElement != nil && len(rows) > 0 {
                guides := paintIndentGuides(firstRowElement, guideIndent, guideUnit, lineH, m.CharAdvance, codeW, t.Surface1)
                rowEls = append([]gpui.Element{guides}, rowEls...)
        }
        for _, el := range rowEls {
                if codeRows != nil {
                        codeRows = codeRows.Child(el)
                } else {
                        code = code.Child(el)
                }
        }
        if codeRows != nil {
                code = code.Child(codeRows)
        }

        // ---------------------------------------------------------------------------
        // Scrollbars + minimap rail
        // ---------------------------------------------------------------------------
        codeArea := elements.NewDiv().Flex().FlexCol().Flex1().
                Child(code)
        if maxScrollX > 0 {
                codeArea = codeArea.Child(renderHScrollBar(hScrollBarConfig{
                        Theme:     t,
                        IDSuffix:  idSuffix,
                        TrackW:    codeW,
                        ContentW:  contentW,
                        ViewportW: codeW,
                        ScrollX:   scrollX,
                        MaxScroll: maxScrollX,
                        Drag: cfg.MinimapDrag,
                        OnSeek: func(target float32) {
                                if cfg.OnScrollX != nil {
                                        cfg.OnScrollX(target - scrollX)
                                }
                        },
                }))
        }

        var rail gpui.Element
        if railW > 0 {
                // Collapsed ranges paint a dim band in the minimap where the
                // hidden lines live.
                var foldedRanges []FoldRange
                if foldable {
                        for _, f := range folds {
                                if buf.IsFolded(f.Start) {
                                        foldedRanges = append(foldedRanges, f)
                                }
                        }
                }
                rail = renderRail(railConfig{
                        Theme:         t,
                        Buf:           buf,
                        Advance:       m.CharAdvance,
                        Height:        cfg.ViewportH,
                        Scroll:        scroll,
                        ScrollF:       scrollF,
                        Visible:       visible,
                        ScrollX:       scrollX,
                        Folds:         foldedRanges,
                        DiffSegments:  cfg.DiffSegments,
                        MinimapDrag:   cfg.MinimapDrag,
                        OnScroll:      cfg.OnScroll,
                        OnScrollTo:    cfg.OnScrollTo,
                        OnWheelScroll: cfg.OnWheelScroll,
                        OnScrollX:     cfg.OnScrollX,
                        CursorLine:    cursorLine,
                })
        }

        // ---------------------------------------------------------------------------
        // The pane
        // ---------------------------------------------------------------------------
        pane := elements.NewDiv().
                ID(elements.ButtonID("editor-pane" + idSuffix)).
                Flex().Flex1().Relative().
                // The pane clips its own rows and takes the available height (basis 0):
                // its content must never inflate the flex chain above it.
                OverflowHidden().
                BgColor(t.EditorBg).
                TrackFocus(cfg.Focus).
                OnScroll(func(ev platform.ScrollEvent, w *gpui.Window) {
                        if dx := ev.Delta.PixelDelta(geometry.Px(1)).X.AsF32(); dx != 0 {
                                if cfg.OnScrollX != nil {
                                        cfg.OnScrollX(dx)
                                }
                        }
                        // Wheel down arrives as a negative delta (raw platform sign):
                        // negate into the buffer's top-line position so the view moves
                        // toward later lines. The RAW fractional delta goes through
                        // the workspace's smooth-scroll ease (OnWheelScroll); whole-row
                        // seek paths keep using OnScroll.
                        delta := -ev.Delta.PixelDelta(geometry.Px(lineH)).Y.AsF32() / lineH
                        if delta != 0 {
                                if cfg.OnWheelScroll != nil {
                                        cfg.OnWheelScroll(delta)
                                } else if cfg.OnScroll != nil {
                                        cfg.OnScroll(int(delta))
                                }
                        }
                        w.Refresh()
                }).
                OnKeyDown(func(ev platform.KeyDownEvent, w *gpui.Window) {
                        if cfg.OnKey != nil && cfg.OnKey(ev) {
                                w.Refresh()
                                return
                        }
                        handlePaneKey(cfg, buf, edit, scrollIntoView, visible, ev, w)
                })

        // Pointer handlers on the code column (see the comment above it).
        code.OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                if ev.Button != platform.ButtonLeft {
                        return
                }
                // Clicking into the code focuses the pane (TrackFocus
                // alone does not steal focus on click — embedded panes
                // such as the API body editor received cursor placement
                // but keyboard input kept going to the previously
                // focused field, e.g. the URL bar).
                if cfg.Focus.IsValid() {
                        w.Focus(cfg.Focus)
                }
                if (ev.Modifiers.Control || ev.Modifiers.Platform) && cfg.OnDefinition != nil {
                        if off, ok := positionToSymbol(ev.Position, w); ok {
                                cfg.OnDefinition(off)
                        }
                        w.Refresh()
                        return
                }
                if hb, ok := w.ListenerHitbox(); ok {
                        // Capture the whole gesture: drag-selection keeps working
                        // when the pointer leaves the code column.
                        w.CapturePointer(hb.ID)
                }
                off := positionToOffset(ev.Position, w)
                switch ev.ClickCount {
                case 2:
                        edit(func(b *Buffer) { b.SelectWordAt(off) })
                case 3:
                        edit(func(b *Buffer) { b.SelectLineAt(off) })
                default:
                        edit(func(b *Buffer) {
                                if ev.Modifiers.Shift {
                                        b.ExtendCursor(off)
                                } else {
                                        b.SetCursor(off)
                                }
                        })
                }
                w.Refresh()
        }).
                OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
                        if !ev.Dragging() {
                                return
                        }
                        // A gpui drag in flight (e.g. dragging a dock tab across
                        // the pane) must not extend the text selection.
                        if w.ActiveDrag() != nil {
                                return
                        }
                        off := positionToOffset(ev.Position, w)
                        edit(func(b *Buffer) { b.ExtendCursor(off) })
                        w.Refresh()
                }).
                OnMouseUp(func(ev platform.MouseUpEvent, w *gpui.Window) {
                        w.ReleasePointer()
                }).
                OnRightDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if cfg.OnContext != nil {
                                // Select under the cursor first (editor convention), then
                                // open the menu at the mouse position.
                                off := positionToOffset(ev.Position, w)
                                if !offsetInSelection(buf, off) {
                                        edit(func(b *Buffer) { b.SetCursor(off) })
                                }
                                cfg.OnContext(ev.Position)
                                w.Refresh()
                        }
                })

        pane = pane.Child(gutter).Child(codeArea)
        if rail != nil {
                pane = pane.Child(rail)
        }
        return pane
}

// Span is a line-relative display-column range painted with a background
// (selection or find match) over the tab-expanded line.
type Span struct {
        Start, End int
        Sel        bool // selection wins over find matches
}

// hScrollBarConfig configures the horizontal scrollbar under the code.
type hScrollBarConfig struct {
        Theme     ui.Theme
        IDSuffix  string
        TrackW    float32
        ViewportW float32
        ContentW  float32
        ScrollX   float32
        MaxScroll float32
        OnSeek    func(targetX float32)
        Drag      *MinimapDragState // own-press latch shared with the rail (nil = legacy)
}

// renderHScrollBar builds the wide-line scrollbar: a full-width track with
// a proportional thumb; clicking or dragging seeks (thumb centers on the
// pointer, like editors' jump-to-click).
func renderHScrollBar(cfg hScrollBarConfig) gpui.Element {
        t := cfg.Theme
        thumbW := cfg.TrackW * cfg.ViewportW / max(cfg.ContentW, 1)
        if thumbW < 24 {
                thumbW = 24
        }
        if thumbW > cfg.TrackW {
                thumbW = cfg.TrackW
        }
        travel := cfg.TrackW - thumbW
        thumbX := float32(0)
        if cfg.MaxScroll > 0 && travel > 0 {
                thumbX = (cfg.ScrollX / cfg.MaxScroll) * travel
        }
        seek := func(localX float32) {
                if travel <= 0 || cfg.OnSeek == nil {
                        return
                }
                ratio := (localX - thumbW/2) / travel
                if ratio < 0 {
                        ratio = 0
                }
                if ratio > 1 {
                        ratio = 1
                }
                cfg.OnSeek(ratio * cfg.MaxScroll)
        }
        track := elements.NewDiv().
                ID(elements.ButtonID("hscroll" + cfg.IDSuffix)).
                H(ui.Px(HScrollHeight)).Relative().
                BgColor(t.Surface).
                OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if ev.Button != platform.ButtonLeft {
                                return
                        }
                        if hb, ok := w.ListenerHitbox(); ok {
                                seek(ev.Position.X.AsF32() - float32(hb.Bounds.Origin.X))
                                // Capture for the whole drag (see the vertical
                                // scrollbar): dragging off the track keeps seeking
                                // and cannot start a text selection in the pane.
                                w.CapturePointer(hb.ID)
                                if cfg.Drag != nil {
                                        cfg.Drag.Active = true
                                }
                        }
                        w.StopPropagation()
                        w.Refresh()
                }).
                OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
                        if !ev.Dragging() {
                                if cfg.Drag != nil {
                                        cfg.Drag.Active = false
                                }
                                return
                        }
                        if cfg.Drag != nil && !cfg.Drag.Active {
                                return
                        }
                        // Not while a gpui drag (dock tab drag) owns the pointer.
                        if w.ActiveDrag() != nil {
                                return
                        }
                        if hb, ok := w.ListenerHitbox(); ok {
                                seek(ev.Position.X.AsF32() - float32(hb.Bounds.Origin.X))
                        }
                        w.StopPropagation()
                        w.Refresh()
                }).
                OnMouseUp(func(ev platform.MouseUpEvent, w *gpui.Window) {
                        if cfg.Drag != nil {
                                cfg.Drag.Active = false
                        }
                        w.ReleasePointer()
                        w.Refresh()
                }).
                Child(elements.NewDiv().
                        Absolute().Left(ui.Px(thumbX)).Top(ui.Px(1.5)).
                        W(ui.Px(thumbW)).H(ui.Px(HScrollHeight - 3)).
                        Rounded(ui.AbsPx(3)).
                        BgColor(t.Surface2))
        return track
}

// railConfig configures the minimap + vertical scrollbar rail.
type railConfig struct {
        Theme   ui.Theme
        Buf     *Buffer
        Advance float32
        Height  float32
        Scroll  int
        // ScrollF is the rendered fractional scroll (the wheel ease) — the
        // miniature's top offset and the thumb track it smoothly.
        ScrollF  float32
        Visible  int
        ScrollX  float32
        OnScroll func(delta int)
        // OnScrollTo seeks to an absolute first-visible line: drag-accurate
        // seeks (see PaneConfig.OnScrollTo). When nil, seek falls back to
        // a relative OnScroll delta against the captured Scroll.
        OnScrollTo func(target int)
        // OnWheelScroll, when set, carries the rail's wheel deltas through the
        // smooth-scroll ease (drag seeks stay on the snapped OnScroll).
        OnWheelScroll func(deltaF float32)
        OnScrollX     func(deltaPx float32)
        CursorLine    int
        // Folds lists the collapsed ranges: the miniature draws a dim band
        // over the hidden lines (the upstream editor's folded-region strip).
        Folds []FoldRange
        // DiffSegments carries the buffer's git change marks pre-folded
        // into scrollbar spans (the diff summary the vertical scrollbar
        // draws on its track; the workspace folds them once per marks
        // update, never per frame).
        DiffSegments []ScrollSegment
        // MinimapDrag carries the minimap pointer gesture's click-vs-drag
        // state across frames (see PaneConfig.MinimapDrag).
        MinimapDrag *MinimapDragState
}

// renderRail builds the right rail: a code map with a viewport indicator,
// next to a proportional vertical scrollbar.
//
// the upstream editor's minimap behavior (crates/editor/src/element.rs, MinimapLayout):
// the miniature scale is CONSTANT (upstream renders the buffer at a fixed
// 2px font, never shrinking it) - the rail always shows the same number of
// miniature lines. A document taller than the rail scrolls its miniature
// SLOWLY underneath it: the content top offset is the editor's scroll
// progress times the lines beyond the rail's capacity
// (calculate_minimap_top_offset). The viewport thumb is positioned on an
// oversized track and shifted by the miniature's own offset
// (ScrollbarLayout::for_minimap), so it covers exactly the miniature rows
// of the visible code — for a fitting document it sits right on those
// rows; for a taller one it sweeps the rail while the content slides
// underneath. The click/drag mapping stays anchored to the rail, so
// seeking remains stable across the whole document.

// seek scrolls the rail to an absolute target line. The listeners can
// still belong to an older frame — pointer capture keeps delivering
// drag moves to a closure built before the scroll moved, so a relative
// delta against the captured Scroll compounds and the pointer stops
// tracking the thumb. The absolute listener lands exactly; callers
// without one keep the relative fallback.
func (cfg railConfig) seek(target int) {
        if cfg.OnScrollTo != nil {
                cfg.OnScrollTo(target)
                return
        }
        if cfg.OnScroll == nil {
                return
        }
        cfg.OnScroll(target - cfg.Scroll)
}

func renderRail(cfg railConfig) gpui.Element {
        idSuffix := fmt.Sprintf("-%p", cfg.Buf)
        t := cfg.Theme
        buf := cfg.Buf
        total := buf.LineCount()
        if total == 0 {
                total = 1
        }

        // Constant miniature scale (never compressed into the rail).
        miniH := float32(MinimapLineHeight)
        minimapLines := int(cfg.Height / miniH) // rail capacity in miniature lines
        if minimapLines < 1 {
                minimapLines = 1
        }
        maxScrollLines := max(0, total-cfg.Visible)

        // The miniature's top line (fractional for smooth sub-line sliding):
        // the editor's RENDERED scroll progress maps onto the lines the rail
        // cannot show at once (upstream calculate_minimap_top_offset).
        contentTopF := float32(0)
        if maxScrollLines > 0 {
                progress := float32(min(max(cfg.ScrollF, 0), float32(maxScrollLines))) / float32(maxScrollLines)
                contentTopF = progress * float32(max(0, total-minimapLines))
        }

        // Gesture mapping helpers, shared by the minimap's press/drag/release
        // handlers and by the canvas paint below (same geometry, one source of
        // truth).
        indH := float32(cfg.Visible) * miniH
        if indH < 2 {
                indH = 2
        }
        thumbTravel := cfg.Height - indH
        thumbTopF := (min(max(cfg.ScrollF, 0), float32(maxScrollLines)) - contentTopF) * miniH
        thumbTopF = min(max(thumbTopF, 0), max(0, thumbTravel))

        // thumbToScroll inverts the render mapping. thumb top = (scroll -
        // contentTop) * miniH is linear in scroll (contentTop is itself
        // proportional to scroll), so the inverse is contentTop-free: a drag
        // that follows the finger lands the thumb exactly where the pointer
        // holds it, over the whole document — and the mapping cannot compound
        // across stale listener frames (absolute seeks only).
        thumbToScroll := func(thumbTop float32) float32 {
                if maxScrollLines <= 0 {
                        return 0
                }
                var target float32
                if total > minimapLines {
                        // The miniature slides underneath; undo both motions.
                        denom := float32(minimapLines - cfg.Visible)
                        if denom < 1 {
                                denom = 1
                        }
                        target = (thumbTop / miniH) * float32(maxScrollLines) / denom
                } else {
                        // The whole document fits the rail: thumb top = scroll * miniH.
                        target = thumbTop / miniH
                }
                return min(max(target, 0), float32(maxScrollLines))
        }
        // seekThumb seeks the thumb's top to an absolute rail y (the drag
        // follows the pointer with the gesture's grab offset).
        seekThumb := func(thumbTop float32) {
                if thumbTravel <= 0 || cfg.OnScroll == nil && cfg.OnScrollTo == nil {
                        return
                }
                cfg.seek(int(thumbToScroll(min(max(thumbTop, 0), thumbTravel))))
        }
        // clickJump implements the click semantic: the code row the pointer was
        // over AT PRESS — contentTop at press plus the clicked miniature row —
        // lands centered in the viewport. The miniature's content slides with
        // scroll, so a seek that only inverts the thumb position would land on
        // a different line than the one the user saw when clicking (on a 20k-line
        // file, a click at 25% of the rail used to land ~1700 lines past the code
        // that was visible at the clicked row). contentTop is unchanged between
        // press and release (a drag re-seeks per move; a click scrolls nothing
        // until release), so the press-time mapping stays valid here. For a
        // document that fits the rail contentTop is 0 and the formula degenerates
        // to the thumb-centering jump every scrollbar uses.
        clickJump := func(localY float32) {
                if thumbTravel <= 0 || cfg.OnScroll == nil && cfg.OnScrollTo == nil || maxScrollLines <= 0 {
                        return
                }
                target := contentTopF + localY/miniH - float32(cfg.Visible)/2
                cfg.seek(int(min(max(target, 0), float32(maxScrollLines))))
        }
        // The gesture's state outlives the frame: the element tree rebuilds
        // every render, and pointer capture only routes events to the
        // minimap's listeners — the press/move/release closures may belong to
        // different frames, so click-vs-drag disambiguation must live in
        // caller-owned storage (nil falls back to a frame-local gesture for
        // bare-state callers).
        drag := cfg.MinimapDrag
        if drag == nil {
                drag = &MinimapDragState{}
        }
        cacheKey := minimapKey{tabSize: TabSize(), revision: buf.Revision, language: buf.LanguageOf(), palette: paletteOf(t), dim: t.Dim,
                bg: t.EditorBg, scale: (MinimapWidth - 8) / max(float32(buf.MaxLineCols()), 40)}

        minimap := elements.NewDiv().
                ID(elements.ButtonID("minimap" + idSuffix)).
                Flex().FlexCol().Flex1().Relative().
                OverflowHidden().
                OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if ev.Button != platform.ButtonLeft {
                                return
                        }
                        if hb, ok := w.ListenerHitbox(); ok {
                                localY := ev.Position.Y.AsF32() - float32(hb.Bounds.Origin.Y)
                                // Grab semantics: pressing ON the thumb drags it with
                                // the finger's offset preserved; pressing outside it
                                // jump-drags (the thumb centers on the pointer on the
                                // first move, like every scrollbar). NO seek happens
                                // on press — press-and-release without movement is a
                                // click, and the click jumps on release (below), so
                                // a click can never be followed by a competing drag
                                // seek (the old press-seek made a click land on a
                                // different line than the release jump showed).
                                drag.Active = true
                                drag.Moved = false
                                drag.PressY = localY
                                drag.OnThumb = thumbTravel > 0 && localY >= thumbTopF && localY <= thumbTopF+indH
                                if drag.OnThumb {
                                        drag.GrabOffset = localY - thumbTopF
                                } else {
                                        drag.GrabOffset = indH / 2
                                }
                                // Capture the pointer for the whole drag: moves keep
                                // matching this hitbox even off the minimap, and the
                                // editor pane's drag-select listener is suppressed by
                                // the StopPropagation below while the button is held.
                                w.CapturePointer(hb.ID)
                        }
                        w.StopPropagation()
                        w.Refresh()
                }).
                OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
                        if !ev.Dragging() {
                                drag.Active = false
                                return
                        }
                        if !drag.Active {
                                return
                        }
                        // Not while a gpui drag (dock tab drag) owns the pointer.
                        if w.ActiveDrag() != nil {
                                return
                        }
                        if hb, ok := w.ListenerHitbox(); ok {
                                localY := ev.Position.Y.AsF32() - float32(hb.Bounds.Origin.Y)
                                drag.Moved = drag.Moved || absF(localY-drag.PressY) > 2
                                // Absolute thumb-top seek: stale listener frames
                                // cannot compound relative deltas.
                                seekThumb(localY - drag.GrabOffset)
                        }
                        w.StopPropagation()
                        w.Refresh()
                }).
                OnMouseUp(func(ev platform.MouseUpEvent, w *gpui.Window) {
                        w.ReleasePointer()
                        if drag.Active && !drag.Moved && !drag.OnThumb {
                                // Click (press + release, no drag) outside the thumb:
                                // the code row the pointer was over at press lands
                                // centered in the viewport (the overview semantic).
                                if hb, ok := w.ListenerHitbox(); ok {
                                        clickJump(ev.Position.Y.AsF32() - float32(hb.Bounds.Origin.Y))
                                }
                        }
                        drag.Active = false
                        w.Refresh()
                }).
                OnScroll(func(ev platform.ScrollEvent, w *gpui.Window) {
                        // Wheel down is negative (raw platform sign): negate into the
                        // buffer's top-line position. The raw delta rides the
                        // smooth-scroll ease when available.
                        delta := -ev.Delta.PixelDelta(geometry.Px(MinimapLineHeight)).Y.AsF32() / MinimapLineHeight
                        if delta != 0 && cfg.OnWheelScroll != nil {
                                cfg.OnWheelScroll(delta)
                                w.Refresh()
                        } else if delta != 0 && cfg.OnScroll != nil {
                                cfg.OnScroll(int(delta))
                                w.Refresh()
                        }
                })

        // Blocks + viewport indicator paint through one canvas element: a div
        // per line made the minimap the most expensive subtree in flexbox
        // (hundreds of layout nodes per frame).
        minimap = minimap.Child(elements.NewCanvas(nil, func(bounds geometry.Bounds[geometry.Pixels], w *gpui.Window) {
                // Viewport indicator behind the blocks (the minimap's thumb).
                // Upstream ScrollbarLayout::for_minimap positions the thumb on an
                // oversized track (the whole document at the miniature scale) and
                // shifts it by the miniature's own top offset, which resolves to
                // exactly this: the highlight covers the miniature rows of the code
                // the editor currently shows (thumb top = (scroll - contentTop) *
                // mini line height). For a document that fits the rail it sits right
                // on those rows; for a taller one it sweeps the rail linearly while
                // the miniature slides underneath at the slower rate.
                vh := float32(cfg.Visible) * miniH
                if vh < 2 {
                        vh = 2
                }
                if vh > cfg.Height {
                        vh = cfg.Height
                }
                travel := cfg.Height - vh
                vy := (min(max(cfg.ScrollF, 0), float32(maxScrollLines)) - contentTopF) * miniH
                if vy < 0 {
                        vy = 0
                }
                if vy > travel {
                        vy = travel
                }
                if vh > 0 {
                        ind := style.Style{Background: &gc.Background{
                                Tag:   gc.BackgroundTagSolid,
                                Solid: t.Text.Alpha(0.08),
                        }}
                        indBounds := bounds
                        indBounds.Origin.Y = indBounds.Origin.Y.Add(geometry.Px(vy))
                        indBounds.Size.Height = geometry.Px(vh)
                        w.PaintQuad(ind, indBounds)
                }

                // Whole-line mode: one token-colored row per line, relative to
                // the miniature's top line (only the rows inside the rail
                // paint, so the per-frame work is bounded by the rail height,
                // not the document length).
                //
                // Fold membership comes from one O(folds + rows) pass (see
                // minimapFoldMask): the previous per-row linear scan walked
                // every fold range, and building a fold-header map per frame
                // allocated thousands of entries on large files — both
                // burned milliseconds per frame while the wheel ease scrolled.
                firstRow := int(contentTopF)
                lastRow := min(total, firstRow+minimapLines+1)
                inside := minimapFoldMask(cfg.Folds, firstRow, lastRow)
                headerAt := minimapFoldHeaderAt(cfg.Folds)
                buf.minimap.prepare(cacheKey, min(total, 2*(minimapLines+1)))
                for i := firstRow; i < lastRow; i++ {
                        rowY := (float32(i) - contentTopF) * miniH
                        if rowY > cfg.Height {
                                break
                        }
                        if headerAt(i) {
                                // Collapsed region: a dim band stands in for the
                                // hidden lines (nothing else paints on them).
                                st := style.Style{Background: &gc.Background{
                                        Tag:   gc.BackgroundTagSolid,
                                        Solid: t.Dim.Alpha(0.35),
                                }}
                                b := bounds
                                b.Origin.Y = b.Origin.Y.Add(geometry.Px(rowY))
                                b.Size = geometry.Size[geometry.Pixels]{Width: geometry.Px(MinimapWidth - 4), Height: geometry.Px(min(MinimapBlockH, miniH))}
                                w.PaintQuad(st, b)
                                continue
                        }
                        if inside[i-firstRow] {
                                continue
                        }
                        if i == cfg.CursorLine {
                                // Cursor-line strip behind the token blocks.
                                st := style.Style{Background: &gc.Background{
                                        Tag:   gc.BackgroundTagSolid,
                                        Solid: t.Accent.Alpha(0.10),
                                }}
                                b := bounds
                                b.Origin.Y = b.Origin.Y.Add(geometry.Px(rowY))
                                b.Size = geometry.Size[geometry.Pixels]{Width: geometry.Px(MinimapWidth - 4), Height: geometry.Px(miniH)}
                                w.PaintQuad(st, b)
                        }
                        for _, block := range buf.minimap.blocks(buf, i) {
                                st := style.Style{Background: &gc.Background{
                                        Tag:   gc.BackgroundTagSolid,
                                        Solid: block.color,
                                }}
                                b := bounds
                                b.Origin.X = b.Origin.X.Add(geometry.Px(block.x))
                                b.Origin.Y = b.Origin.Y.Add(geometry.Px(rowY))
                                b.Size = geometry.Size[geometry.Pixels]{Width: geometry.Px(block.width), Height: geometry.Px(min(MinimapBlockH, miniH))}
                                w.PaintQuad(st, b)
                        }
                }
        }))

        // Vertical scrollbar: proportional thumb; click/drag seeks.
        trackH := cfg.Height
        thumbH := trackH * float32(cfg.Visible) / float32(total)
        if thumbH < 24 {
                thumbH = 24
        }
        if thumbH > trackH {
                thumbH = trackH
        }
        travel := trackH - thumbH
        thumbTop := float32(0)
        if maxScrollLines > 0 && travel > 0 {
                thumbTop = (min(max(cfg.ScrollF, 0), float32(maxScrollLines)) / float32(maxScrollLines)) * travel
        }
        seekV := func(localY float32) {
                if travel <= 0 || cfg.OnScroll == nil && cfg.OnScrollTo == nil {
                        return
                }
                ratio := (localY - thumbH/2) / travel
                if ratio < 0 {
                        ratio = 0
                }
                if ratio > 1 {
                        ratio = 1
                }
                cfg.seek(int(ratio * float32(maxScrollLines)))
        }
        vscroll := elements.NewDiv().
                ID(elements.ButtonID("vscroll" + idSuffix)).
                Flex().W(ui.Px(VScrollWidth)).FlexShrink(0).Relative().
                BgColor(t.Surface).
                OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if ev.Button != platform.ButtonLeft {
                                return
                        }
                        if hb, ok := w.ListenerHitbox(); ok {
                                seekV(ev.Position.Y.AsF32() - float32(hb.Bounds.Origin.Y))
                                drag.Active = true
                                // Pointer capture keeps the drag on the scrollbar:
                                // moves off the track still steer the thumb (the
                                // captured hitbox stays hovered) while the pane's
                                // text-selection listener is suppressed by the
                                // StopPropagation below (the scrollbar is painted
                                // after the pane, so its bubble handlers run first).
                                w.CapturePointer(hb.ID)
                        }
                        w.StopPropagation()
                        w.Refresh()
                }).
                OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
                        if !ev.Dragging() {
                                drag.Active = false
                                return
                        }
                        if !drag.Active {
                                return
                        }
                        // Not while a gpui drag (dock tab drag) owns the pointer.
                        if w.ActiveDrag() != nil {
                                return
                        }
                        if hb, ok := w.ListenerHitbox(); ok {
                                seekV(ev.Position.Y.AsF32() - float32(hb.Bounds.Origin.Y))
                        }
                        w.StopPropagation()
                        w.Refresh()
                }).
                OnMouseUp(func(ev platform.MouseUpEvent, w *gpui.Window) {
                        drag.Active = false
                        w.ReleasePointer()
                        w.Refresh()
                }).
                Child(elements.NewDiv().
                        Absolute().Left(ui.Px(1.5)).Top(ui.Px(thumbTop)).
                        W(ui.Px(VScrollWidth - 3)).H(ui.Px(thumbH)).
                        Rounded(ui.AbsPx(3)).
                        BgColor(t.Surface2))
        // Git change segments on the track (the diff summary beside the
        // minimap): each merged changed region maps to
        // (line-1)/total .. line/total of the track height — the same
        // proportional mapping the thumb resolves to, so a segment sits
        // where its code scrolls past. Segments paint over the thumb along
        // the track's left edge, like the reference editors' scrollbar.
        //
        // All segments paint through ONE canvas (the minimap's approach): a
        // div per hunk made the scrollbar the heaviest subtree in the window
        // on large files with many separate hunks — every frame rebuilt,
        // laid out and rasterized hundreds of absolutely positioned nodes,
        // and the scroll ease dropped frames badly. The canvas paints plain
        // axis-aligned rects (no corner radii: 3px-wide pills are
        // indistinguishable from crisp bars, and the rounded path costs an
        // order of magnitude more to rasterize). The spans arrive pre-folded
        // from the workspace (once per marks update) and the pixel projection
        // merges overlaps, bounding the quad count by the track height.
        if len(cfg.DiffSegments) > 0 {
                vscroll = vscroll.Child(elements.NewCanvas(nil, func(bounds geometry.Bounds[geometry.Pixels], w *gpui.Window) {
                        for _, seg := range MergeScrollSegmentsPixel(cfg.DiffSegments, float32(total), trackH) {
                                segColor := t.Green
                                switch seg.Kind {
                                case DiffModified:
                                        segColor = t.Sky
                                case DiffDeleted:
                                        segColor = t.Red
                                }
                                bg := gc.SolidBackground(segColor)
                                b := bounds
                                b.Origin.Y = b.Origin.Y.Add(geometry.Px(seg.Top))
                                b.Size = geometry.SizePixels(3, max(1, seg.End-seg.Top))
                                w.PaintQuad(style.Style{Background: &bg}, b)
                        }
                }).Absolute().Left(ui.Px(0)).Top(ui.Px(0)).W(ui.Px(VScrollWidth)).H(ui.Px(trackH)))
        }

        rail := elements.NewDiv().Flex().W(ui.Px(RailWidth)).FlexShrink(0).Relative().
                BgColor(t.EditorBg).
                OnScroll(func(ev platform.ScrollEvent, w *gpui.Window) {
                        if dx := ev.Delta.PixelDelta(geometry.Px(1)).X.AsF32(); dx != 0 && cfg.OnScrollX != nil {
                                cfg.OnScrollX(dx)
                        }
                        // Wheel down is negative (raw platform sign): negate into the
                        // buffer's top-line position.
                        delta := -ev.Delta.PixelDelta(geometry.Px(MinimapLineHeight)).Y.AsF32() / MinimapLineHeight
                        if delta != 0 && cfg.OnScroll != nil {
                                cfg.OnScroll(int(delta))
                        }
                        w.Refresh()
                }).
                Child(minimap).
                Child(vscroll).
                // Left hairline as a solid strip (see the gutter note): the
                // bordered rail body sat on the per-pixel SDF raster path.
                Child(ui.EdgeStrip("l", t.Surface1))
        return rail
}

// handlePaneKey implements the editor keymap.
func handlePaneKey(cfg PaneConfig, buf *Buffer, edit func(func(*Buffer)),
        scrollIntoView func(), visible int, ev platform.KeyDownEvent, w *gpui.Window) {

        palette := paletteOf(cfg.Theme)
        k := ev.Keystroke
        key := k.Key
        mods := k.Modifiers
        secondary := mods.Control || mods.Platform

        if secondary {
                switch key {
                case "a":
                        edit(func(b *Buffer) { b.SelectAll() })
                        w.Refresh()
                        return
                case "c":
                        if buf.HasSelection() {
                                w.PlatformWindow().WriteClipboard(platform.ClipboardItem{Text: buf.SelectedText()})
                        }
                        return
                case "x":
                        if buf.HasSelection() {
                                w.PlatformWindow().WriteClipboard(platform.ClipboardItem{Text: buf.SelectedText()})
                                edit(func(b *Buffer) { b.Insert("") })
                                w.Refresh()
                        }
                        return
                case "v":
                        if item, ok := w.PlatformWindow().ReadClipboard(); ok && item.Text != "" {
                                edit(func(b *Buffer) { b.Insert(item.Text); b.UnfoldAtCursor() })
                                scrollIntoView()
                                w.Refresh()
                        }
                        return
                case "z":
                        if mods.Shift {
                                edit(func(b *Buffer) { b.Redo(); b.UnfoldAtCursor() })
                        } else {
                                edit(func(b *Buffer) { b.Undo(); b.UnfoldAtCursor() })
                        }
                        scrollIntoView()
                        w.Refresh()
                        return
                case "y":
                        edit(func(b *Buffer) { b.Redo(); b.UnfoldAtCursor() })
                        scrollIntoView()
                        w.Refresh()
                        return
                case "s":
                        if cfg.OnSave != nil {
                                cfg.OnSave()
                                w.Refresh()
                        }
                        return
                case "f":
                        if cfg.OnFind != nil {
                                cfg.OnFind()
                                w.Refresh()
                        }
                        return
                case "`":
                        if cfg.OnTerminalToggle != nil {
                                cfg.OnTerminalToggle()
                                w.Refresh()
                        }
                        return
                }
        }

        switch key {
        case "left", "right", "up", "down", "home", "end", "pageup", "pagedown":
                word := secondary && (key == "left" || key == "right")
                edit(func(b *Buffer) {
                        b.Move(key, mods.Shift, word, visible-1)
                        b.UnfoldAtCursor() // entering a folded region expands it
                })
                scrollIntoView()
                w.Refresh()
        case "backspace":
                edit(func(b *Buffer) { b.DeleteBackward(); b.UnfoldAtCursor() })
                scrollIntoView()
                w.Refresh()
        case "delete":
                edit(func(b *Buffer) { b.DeleteForward(); b.UnfoldAtCursor() })
                scrollIntoView()
                w.Refresh()
        case "enter":
                // Smart Enter between an empty pair ({|}, (|), [|]) expands
                // the block (smart-enter); otherwise auto-indent: the new line
                // continues the split line's indentation (one level deeper
                // after a trailing '{') — see Buffer.NewlineIndent.
                edit(func(b *Buffer) {
                        if !b.EnterBetweenPair() {
                                b.Insert("\n" + b.NewlineIndent())
                        }
                        b.UnfoldAtCursor()
                })
                scrollIntoView()
                w.Refresh()
        case "tab":
                edit(func(b *Buffer) { b.Insert(indentSpaces); b.UnfoldAtCursor() })
                scrollIntoView()
                w.Refresh()
        case "escape":
                if buf.HasSelection() {
                        edit(func(b *Buffer) { b.SetCursor(b.Cursor) })
                        w.Refresh()
                }
        default:
                if ch := k.KeyChar; ch != "" && !mods.Control && !mods.Alt && !mods.Platform {
                        // Smart pairs: auto-close brackets and quotes, type over
                        // closers, wrap the selection (see Buffer.SmartInsert).
                        edit(func(b *Buffer) {
                                b.SmartInsert(ch, palette, cfg.AutoClosePairs)
                                b.UnfoldAtCursor()
                        })
                        scrollIntoView()
                        w.Refresh()
                }
        }
}

func cursorCol(b *Buffer, lineStart int) int {
        return b.Cursor - lineStart
}

func offsetInSelection(b *Buffer, off int) bool {
        if !b.HasSelection() {
                return false
        }
        s, e := b.Selection()
        return off >= s && off < e
}

// paletteOf maps the UI theme onto the highlight palette.
// PaletteOfTheme exposes the highlight palette for a UI theme (tests and
// callers outside this package).
func PaletteOfTheme(t ui.Theme) Palette { return paletteOf(t) }

func paletteOf(t ui.Theme) Palette {
	p := Palette{
                Keyword:  t.Mauve,
                Type:     t.Peach,
                String:   t.Green,
                Comment:  t.Overlay,
                Number:   t.Peach,
                Function: t.Sky,
                Field:    t.Teal,
                Text:     t.Text,
                Heading:  t.Accent,
                Link:     t.Teal,
                Todo:     t.Orange,
                // Rainbow brackets: adjacent depths alternate hue families
                // (blue/orange/purple/green/yellow/red) so nested pairs never
                // blend into each other on the dark editor background.
                Brackets:     [6]gc.Hsla{t.Sky, t.Peach, t.Mauve, t.Green, t.Yellow, t.Red},
                BracketMatch: t.Surface2,
        }
	// Explicit syntax tokens (IntelliJ themes) win field by field; a
	// transparent token keeps the semantic derivation above.
	s := t.Syntax
	pick := func(dst *gc.Hsla, override gc.Hsla) {
		if !override.IsTransparent() {
			*dst = override
		}
	}
	pick(&p.Keyword, s.Keyword)
	pick(&p.Type, s.Type)
	pick(&p.String, s.String)
	pick(&p.Comment, s.Comment)
	pick(&p.Number, s.Number)
	pick(&p.Function, s.Function)
	pick(&p.Field, s.Field)
	pick(&p.Todo, s.Todo)
	pick(&p.BracketMatch, s.BracketMatch)
	if !s.Brackets[0].IsTransparent() {
		p.Brackets = s.Brackets
	}
	return p
}
