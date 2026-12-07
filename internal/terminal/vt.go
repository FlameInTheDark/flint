package terminal

import (
        "fmt"
        "strings"
        "unicode/utf8"
)

// vt.go — a compact VT100/xterm emulator: the byte stream from the pty is
// parsed into a cell grid the pane renders directly. Supported: C0
// controls, CSI (cursor movement, ED/EL, insert/delete, scrolling regions,
// SGR incl. 256-color/truecolor), OSC (title, cwd via OSC 7), alternate
// screen (1049/1047/1048), DECAWM, DECCKM, bracketed paste (2004), origin
// mode, and the query replies programs expect (DSR, DA). Scrolled-off
// primary-screen rows feed the scrollback history; the alternate screen
// never pushes history (the upstream editor/vte semantics).

// vtColor is a cell color: default, a palette index (0-255), or direct RGB.
type vtColor struct {
        rgb     bool
        def     bool // theme default; distinct from palette index 0 (black)
        idx     uint8
        r, g, b uint8
}

// defaultColor means "the theme decides" (the pane maps it to the
// theme's default fg/bg). It must not collide with palette index 0.
var defaultColor = vtColor{def: true}

// blankCell is an untouched cell: blank rune with default colors.
func blankCell() vtCell {
        return vtCell{fg: defaultColor, bg: defaultColor}
}

// makeBlankCells builds n blank cells.
func makeBlankCells(n int) []vtCell {
        cells := make([]vtCell, n)
        for i := range cells {
                cells[i] = blankCell()
        }
        return cells
}

// eraseCell is the blank cell erase operations leave behind: under
// BCE (background-color erase, xterm behavior) erased cells take the
// *current* SGR background, not the theme default — full-screen TUIs
// repaint regions by setting a bg then erasing, and expect the
// erased area to take that bg.
func (e *vtEmu) eraseCell() vtCell {
        return vtCell{fg: e.fg, bg: e.bg}
}

func (e *vtEmu) makeEraseCells(n int) []vtCell {
        cells := make([]vtCell, n)
        c := e.eraseCell()
        for i := range cells {
                cells[i] = c
        }
        return cells
}

// cellAttrs are the SGR character attributes a run can carry.
type cellAttrs uint16

const (
        attrBold cellAttrs = 1 << iota
        attrDim
        attrItalic
        attrUnderline
        attrStrike
        attrReverse
)

// vtCell is one grid cell. Wide characters occupy their cell plus a tail
// cell with r == 0 (width 2 total).
type vtCell struct {
        r    rune
        fg   vtColor
        bg   vtColor
        at   cellAttrs
        tail bool // second half of a wide pair
}

// savedCursor is the DECSC/DECRSC saved state (cursor + SGR + charset).
type savedCursor struct {
        x, y                   int
        fg, bg                 vtColor
        attrs                  cellAttrs
        g0Dec, g1Dec, g1Locked bool
}

// vtScreen is one screen buffer (primary or alternate).
type vtScreen struct {
        grid           [][]vtCell
        curX, curY     int
        saved savedCursor
        top, bottom    int // scroll region (inclusive rows)
}

// vtEmu is the emulator state: two screens, scrollback, modes, parser.
type vtEmu struct {
        cols, rows int
        prim, alt  vtScreen
        cur        *vtScreen

        history    [][]vtCell // scrolled-off primary rows (maxHistory cap)
        maxHistory int

        altActive      bool
        cursorVisible  bool
        autowrap       bool
        pendingWrap    bool // last-column flag (DEC autowrap)
        originMode     bool
        appCursor      bool
        bracketedPaste bool
        title          string
        cwd            string // OSC 7 report

        // mouse reporting (DECSET 1000/1002/1003/1006), focus reporting (1004)
        // and synchronized output (2026): apps enable them, the pane forwards
        // events only when the corresponding mode is on.
        mousePress  bool // 1000: report press/release
        mouseDrag   bool // 1002: report motion while a button is held
        mouseAny    bool // 1003: report all motion
        mouseSGR    bool // 1006: SGR-encoded (CSI < b ; x ; y M/m)
        focusMode   bool // 1004: report focus in/out
        syncOutput  bool // 2026: apps batch updates; no functional effect here
        cursorShape int  // DECSCUSR: 0/2 block, 4 underline, 6 bar
        g0Dec, g1Dec, g1Locked bool // DEC special-graphics designation + G1 lock (SO/SI)

        // colors/pixels reported by OSC 10/11 and CSI 14 t queries: the pane
        // keeps them in sync with the theme and the grid geometry.
        fgR, fgG, fgB uint8
        bgR, bgG, bgB uint8
        pxW, pxH      int

        // current SGR state, applied to cells as they are placed
        fg    vtColor
        bg    vtColor
        attrs cellAttrs

        // parser
        state    int
        params   []int
        paramBuf int
        paramAny bool
        // ITU T.416 colon sub-parameters: "4:3" and "38:2:1:5:9" carry the
        // extra values as sub-parameters of the main one. subLists[i] holds
        // the colon values following params[i] (nil when none); subExpect is
        // true while the accumulator belongs to the current sub list.
        subLists  [][]int
        subExpect bool
        private   byte
        inter     byte // CSI intermediate byte (" " DECSCUSR, "$" DECRQM)
        osc       []byte
        utf8      []byte

        // replies collected for the pty (DSR / DA responses)
        replies []byte

        dirty bool
}

// parser states
const (
        stGround = iota
        stEsc
        stCsi
        stOsc
        stOscEsc
        stConsumeUntilST // DCS / PM / APC payloads
)

// newEmu creates an emulator with the given grid size.
func newEmu(cols, rows, maxHistory int) *vtEmu {
        e := &vtEmu{maxHistory: maxHistory, cursorVisible: true, autowrap: true, fg: defaultColor, bg: defaultColor}
        // Dark-theme defaults for OSC 10/11 replies; the pane overrides them
        // with the live theme colors (SetColors).
        e.fgR, e.fgG, e.fgB = 0xd5, 0xd5, 0xd5
        e.bgR, e.bgG, e.bgB = 0x1e, 0x1e, 0x1e
        e.resize(cols, rows)
        e.cur = &e.prim
        e.resetScreen(&e.prim)
        e.resetScreen(&e.alt)
        return e
}

func (e *vtEmu) resetScreen(s *vtScreen) {
        s.curX, s.curY = 0, 0
        s.top, s.bottom = 0, e.rows-1
        s.saved = savedCursor{fg: defaultColor, bg: defaultColor}
        for i := range s.grid {
                s.grid[i] = e.makeEraseCells(e.cols)
        }
}

// resize re-sizes the grid: rows are padded/truncated in place (no reflow
// — programs redraw after SIGWINCH anyway), the scroll region resets and
// the cursor clamps. Growing rows pulls lines back from the history when
// there is one (the screen grows into the scrollback, like xterm).
func (e *vtEmu) resize(cols, rows int) {
        if cols < 2 {
                cols = 2
        }
        if rows < 2 {
                rows = 2
        }
        grew := rows > e.rows
        e.cols, e.rows = cols, rows
        for _, s := range []*vtScreen{&e.prim, &e.alt} {
                // Fit columns.
                for i := range s.grid {
                        row := s.grid[i]
                        if len(row) < cols {
                                s.grid[i] = append(row, makeBlankCells(cols-len(row))...)
                        } else if len(row) > cols {
                                s.grid[i] = row[:cols]
                        }
                }
                // Fit rows: grow pulls from history on the primary screen.
                if len(s.grid) < rows {
                        // Pulled-back history rows re-enter at the TOP:
                        // the screen grows upward into the scrollback
                        // (xterm semantics), so existing lines keep their
                        // order. Appending them at the bottom interleaved
                        // scrolled-off output below the prompt after the
                        // dock was enlarged.
                        var pulled [][]vtCell
                        if s == &e.prim && grew {
                                for len(pulled) < rows-len(s.grid) && len(e.history) > 0 {
                                        row := e.history[len(e.history)-1]
                                        e.history = e.history[:len(e.history)-1]
                                        if len(row) < cols {
                                                row = append(row, makeBlankCells(cols-len(row))...)
                                        } else if len(row) > cols {
                                                row = row[:cols]
                                        }
                                        pulled = append([][]vtCell{row}, pulled...)
                                }
                        }
                        if len(pulled) > 0 {
                                grown := make([][]vtCell, 0, rows)
                                grown = append(grown, pulled...)
                                grown = append(grown, s.grid...)
                                s.grid = grown
                                // Content shifted down; the cursor (and its
                                // saved slot) follows its line.
                                s.curY += len(pulled)
                                s.saved.y += len(pulled)
                        }
                        for len(s.grid) < rows {
                                s.grid = append(s.grid, makeBlankCells(cols))
                        }
                } else if len(s.grid) > rows {
                        // Shrink: drop blank rows first, then scroll rows off the top
                        // into the history (primary only).
                        for len(s.grid) > rows {
                                last := s.grid[len(s.grid)-1]
                                if blankRow(last) {
                                        s.grid = s.grid[:len(s.grid)-1]
                                        continue
                                }
                                if s == &e.prim {
                                        e.pushHistory(s.grid[0])
                                }
                                s.grid = append(s.grid[:0], s.grid[1:]...)
                                if s.curY > 0 {
                                        s.curY--
                                }
                        }
                }
                s.top, s.bottom = 0, e.rows-1
                if s.curY >= e.rows {
                        s.curY = e.rows - 1
                }
                if s.curX >= cols {
                        s.curX = cols - 1
                }
                // The DECSC slot clamps too: leaving the alternate screen
                // after a shrink restores it verbatim, and an out-of-range
                // saved position would write cells outside the grid.
                s.saved.x = clamp(s.saved.x, 0, cols-1)
                s.saved.y = clamp(s.saved.y, 0, rows-1)
        }
        e.pendingWrap = false
}

func blankRow(row []vtCell) bool {
        for _, c := range row {
                if c.r != 0 && c.r != ' ' {
                        return false
                }
        }
        return true
}

func (e *vtEmu) pushHistory(row []vtCell) {
        cp := make([]vtCell, len(row))
        copy(cp, row)
        e.history = append(e.history, cp)
        if len(e.history) > e.maxHistory {
                e.history = e.history[len(e.history)-e.maxHistory:]
        }
}

// noticeRow appends a synthetic dim row to the scrollback (exit notices,
// spawn errors): the pty stream cannot produce it, so the model writes it.
func (e *vtEmu) noticeRow(text string) {
        row := e.makeEraseCells(e.cols)
        for i, r := range text {
                if i >= e.cols {
                        break
                }
                row[i] = vtCell{r: r, fg: vtColor{idx: 8}}
        }
        e.pushHistory(row)
}

// rowTotal is the absolute row count: scrollback + live screen.
func (e *vtEmu) rowTotal() int {
        return len(e.history) + e.rows
}

// absoluteRow returns the scrollback+screen row at index i (a copy; rows
// are shared with the reader goroutine and may be trimmed at any time).
func (e *vtEmu) absoluteRow(i int) ([]vtCell, bool) {
        if i < 0 {
                return nil, false
        }
        var row []vtCell
        if i < len(e.history) {
                row = e.history[i]
        } else {
                y := i - len(e.history)
                if y >= e.rows {
                        return nil, false
                }
                row = e.cur.grid[y]
        }
        cp := make([]vtCell, len(row))
        copy(cp, row)
        return cp, true
}

// ---------------------------------------------------------------------------
// feed: byte-stream parsing
// ---------------------------------------------------------------------------

// Feed parses one output chunk. Replies (DSR/DA) accumulate in e.replies;
// the caller drains them via e.takeReplies() and writes them to the pty.
func (e *vtEmu) Feed(b []byte) {
        for i := 0; i < len(b); i++ {
                c := b[i]
                switch e.state {
                case stGround:
                        e.ground(c)
                case stEsc:
                        e.escDispatch(c, &i, b)
                case stCsi:
                        e.csiByte(c)
                case stOsc:
                        if c == 0x07 { // BEL terminator
                                e.oscEnd()
                                e.state = stGround
                        } else if c == 0x1b {
                                e.state = stOscEsc
                        } else {
                                e.osc = append(e.osc, c)
                        }
                case stOscEsc:
                        if c == '\\' { // ST
                                e.oscEnd()
                                e.state = stGround
                        } else {
                                e.oscEnd() // ESC in OSC without ST: end it, reprocess
                                e.state = stGround
                                i--
                        }
                case stConsumeUntilST:
                        if c == 0x1b {
                                e.state = stGround
                                if i+1 < len(b) && b[i+1] == '\\' {
                                        i++
                                }
                        } else if c == 0x07 {
                                e.state = stGround
                        }
                }
        }
        e.dirty = true
}

func (e *vtEmu) ground(c byte) {
        switch {
        case c == 0x1b:
                e.state = stEsc
                e.private = 0
                e.inter = 0
                e.params = e.params[:0]
                e.paramBuf, e.paramAny = 0, false
        case c < 0x20:
                e.control(c)
        case c == 0x7f:
                // DEL: ignored
        default:
                // UTF-8 continuation: accumulate partial runes.
                if n := utf8FullLen(c); n > 1 && len(e.utf8) == 0 {
                        e.utf8 = append(e.utf8, c)
                        return
                }
                if len(e.utf8) > 0 {
                        e.utf8 = append(e.utf8, c)
                        r, size := utf8.DecodeRune(e.utf8)
                        if size == 1 && r == utf8.RuneError {
                                if len(e.utf8) < utf8FullLen(e.utf8[0]) {
                                        return // still incomplete
                                }
                                e.utf8 = e.utf8[:0]
                                return // invalid sequence: dropped
                        }
                        e.utf8 = e.utf8[:0]
                        e.putRune(r)
                        return
                }
                r, _ := utf8.DecodeRune([]byte{c}) // ASCII fast path
                e.putRune(r)
        }
}

// utf8FullLen returns the encoded length a lead byte announces (1 for ASCII).
func utf8FullLen(b byte) int {
        switch {
        case b&0x80 == 0:
                return 1
        case b&0xE0 == 0xC0:
                return 2
        case b&0xF0 == 0xE0:
                return 3
        case b&0xF8 == 0xF0:
                return 4
        }
        return 1
}

// control handles C0 controls in the ground state.
func (e *vtEmu) control(c byte) {
        switch c {
        case 0x07: // BEL
        case 0x08: // BS
                if e.cur.curX > 0 {
                        e.cur.curX--
                        e.pendingWrap = false
                }
        case 0x09: // HT: next 8-column stop
                e.cur.curX = nextTab(e.cur.curX, e.cols)
                e.pendingWrap = false
        case 0x0a, 0x0b, 0x0c: // LF VT FF
                e.index()
        case 0x0d: // CR
                e.cur.curX = 0
                e.pendingWrap = false
        case 0x0e, 0x0f: // SO locks G1, SI locks G0
                e.g1Locked = c == 0x0e
        case 0x1a, 0x18: // CAN/SUB: cancel sequences
                e.state = stGround
        }
}

func nextTab(x, cols int) int {
        n := (x/8 + 1) * 8
        if n >= cols {
                return cols - 1
        }
        return n
}

// escDispatch processes bytes after ESC.
func (e *vtEmu) escDispatch(c byte, i *int, b []byte) {
        switch c {
        case '[':
                e.state = stCsi
                e.private = 0
                e.params = e.params[:0]
                e.subLists = e.subLists[:0]
                e.subExpect = false
                e.paramBuf, e.paramAny = 0, false
        case ']':
                e.state = stOsc
                e.osc = e.osc[:0]
                e.inter = 0
        case 'P', '^', '_', 'X': // DCS PM APC SOS: consume until ST
                e.state = stConsumeUntilST
        case '7': // DECSC save cursor
                e.saveCursor()
                e.state = stGround
        case '8': // DECRSC restore
                e.restoreCursor()
                e.pendingWrap = false
                e.state = stGround
        case 'D': // IND: index
                e.index()
                e.state = stGround
        case 'E': // NEL: next line
                e.cur.curX = 0
                e.index()
                e.state = stGround
        case 'M': // RI: reverse index
                e.reverseIndex()
                e.state = stGround
        case 'c': // RIS: full reset
                e.fullReset()
                e.state = stGround
        case '(', ')':
                // Designate G0/G1 character set: '0' = DEC special
                // graphics, anything else (e.g. 'B') = ASCII.
                e.state = stGround
                if *i+1 < len(b) {
                        *i++
                        if b[*i] == '0' {
                                if c == '(' {
                                        e.g0Dec = true
                                } else {
                                        e.g1Dec = true
                                }
                        } else if c == '(' {
                                e.g0Dec = false
                        } else {
                                e.g1Dec = false
                        }
                }
        case '*', '+', '#', '%': // G2/G3 designations, DECALN, UTF-8 mode: consume one byte
                e.state = stGround
                if *i+1 < len(b) {
                        *i++
                }
        case '=', '>': // keypad modes: ignored
                e.state = stGround
        case '\\': // ST
                e.state = stGround
        default:
                e.state = stGround
        }
}

// csiByte accumulates a CSI sequence until the final byte.
func (e *vtEmu) csiByte(c byte) {
        switch {
        case c >= '0' && c <= '9':
                e.paramBuf = e.paramBuf*10 + int(c-'0')
                e.paramAny = true
        case c == ';':
                e.finishParam()
                e.subExpect = false
        case c == ':':
                // Colon sub-parameter (ITU T.416: "4:3", "38:2:1:5:9"): the
                // first colon ends the main parameter, everything after it
                // hangs off that parameter as subs.
                if e.subExpect {
                        e.finishParam()
                } else {
                        e.params = append(e.params, e.paramValue())
                        e.paramBuf, e.paramAny = 0, false
                        e.subExpect = true
                        for len(e.subLists) < len(e.params) {
                                e.subLists = append(e.subLists, nil)
                        }
                }
        case c == '$' || c == '"' || c == '\'' || c == ' ' || c == '!':
                // intermediate byte (" " DECSCUSR, "$" DECRQM): the first one wins
                if e.inter == 0 {
                        e.inter = c
                }
        case c == '?':
                e.private = '?'
        case c == '>':
                e.private = '>'
        case c == '<':
                e.private = '<'
        case c >= '@' && c <= '~':
                // final byte: dispatch
                if e.paramAny || len(e.params) > 0 || e.subExpect {
                        e.finishParam()
                }
                e.csiDispatch(c)
                e.state = stGround
        default:
                e.state = stGround // malformed: abort
        }
}

func (e *vtEmu) paramValue() int {
        if !e.paramAny {
                return 0
        }
        return e.paramBuf
}

// finishParam stores the accumulated value: as the first colon
// sub-parameter of the previous main parameter when one is pending, as a
// further sub-parameter when already inside a sub list, otherwise as a
// main parameter.
func (e *vtEmu) finishParam() {
        v := e.paramValue()
        if e.subExpect {
                i := len(e.params) - 1
                if i >= 0 {
                        e.subLists[i] = append(e.subLists[i], v)
                }
        } else {
                e.params = append(e.params, v)
                for len(e.subLists) < len(e.params) {
                        e.subLists = append(e.subLists, nil)
                }
        }
        e.paramBuf, e.paramAny = 0, false
}

// p returns param i (1-based position in the sequence) or def when absent/0.
func (e *vtEmu) p(i int, def int) int {
        if i < len(e.params) && e.params[i] != 0 {
                return e.params[i]
        }
        return def
}

func (e *vtEmu) csiDispatch(final byte) {
        cur := e.cur
        switch final {
        case 'A': // CUU
                cur.curY = max(cur.top, cur.curY-e.p(0, 1))
                e.pendingWrap = false
        case 'B', 'e': // CUD
                cur.curY = min(cur.bottom, cur.curY+e.p(0, 1))
                e.pendingWrap = false
        case 'C': // CUF
                cur.curX = min(e.cols-1, cur.curX+e.p(0, 1))
                e.pendingWrap = false
        case 'D': // CUB
                cur.curX = max(0, cur.curX-e.p(0, 1))
                e.pendingWrap = false
        case 'E': // CNL
                cur.curY = min(cur.bottom, cur.curY+e.p(0, 1))
                cur.curX = 0
        case 'F': // CPL
                cur.curY = max(cur.top, cur.curY-e.p(0, 1))
                cur.curX = 0
        case 'G', '`': // CHA / HPA
                cur.curX = clamp(e.p(0, 1)-1, 0, e.cols-1)
                e.pendingWrap = false
        case 'H', 'f': // CUP / HVP
                e.moveCursor(e.p(0, 1)-1, e.p(1, 1)-1)
        case 'd': // VPA
                y := e.p(0, 1) - 1
                if e.originMode {
                        y += cur.top
                }
                cur.curY = clamp(y, 0, e.rows-1)
        case 'J': // ED
                e.eraseDisplay(e.p(0, 0))
        case 'K': // EL
                e.eraseLine(e.p(0, 0))
        case 'L': // IL
                if cur.curY >= cur.top && cur.curY <= cur.bottom {
                        n := e.p(0, 1)
                        for k := 0; k < n; k++ {
                                e.insertLine(cur.curY)
                        }
                }
        case 'M': // DL
                if cur.curY >= cur.top && cur.curY <= cur.bottom {
                        n := e.p(0, 1)
                        for k := 0; k < n; k++ {
                                e.deleteLine(cur.curY)
                        }
                }
        case 'P': // DCH
                e.deleteChars(e.p(0, 1))
        case '@': // ICH
                e.insertChars(e.p(0, 1))
        case 'X': // ECH
                e.eraseChars(e.p(0, 1))
        case 'S': // SU
                for k := 0; k < e.p(0, 1); k++ {
                        e.scrollUp()
                }
        case 'T': // SD
                for k := 0; k < e.p(0, 1); k++ {
                        e.scrollDown()
                }
        case 'r': // DECSTBM
                top := e.p(0, 1) - 1
                bottom := e.p(1, e.rows) - 1
                if top < 0 {
                        top = 0
                }
                if bottom >= e.rows {
                        bottom = e.rows - 1
                }
                if top < bottom {
                        cur.top, cur.bottom = top, bottom
                        e.moveCursor(0, 0) // cursor homes (origin-relative)
                }
        case 'h': // SM
                e.setModes(e.params, e.private == '?', true)
        case 'l': // RM
                e.setModes(e.params, e.private == '?', false)
        case 'm': // SGR — but only without a private marker. CSI > Ps;Ps m is
                // XTMODKEYS (modifyOtherKeys, "CSI > 4;1 m" — OpenCode sends it
                // right before it paints its first frame); CSI < ... m selects
                // the pointer-encoding variant. Running those parameter lists
                // through sgr() read "4;1" as SGR 4;1 — underline and bold
                // stuck on — and every blank cell the app padded its rows with
                // afterwards stored the attribute: a full-width white underline
                // under every row of the TUI.
                if e.private == 0 {
                        e.sgr(e.params, e.subLists)
                }
        case 'n': // DSR
                switch e.p(0, 0) {
                case 5:
                        e.replies = append(e.replies, "\x1b[0n"...)
                case 6:
                        y := cur.curY + 1
                        if e.originMode {
                                y = cur.curY - cur.top + 1
                        }
                        e.replies = append(e.replies, []byte(fmt.Sprintf("\x1b[%d;%dR", y, cur.curX+1))...)
                }
        case 'p': // DECRQM (CSI ? Ps $ p): report mode state
                if e.private == '?' && e.inter == '$' {
                        m, v := e.p(0, 0), 0 // 0 = unrecognized
                        if m != 0 {
                                v = e.modeValue(m)
                        }
                        e.replies = append(e.replies, []byte(fmt.Sprintf("\x1b[?%d;%d$y", m, v))...)
                }
        case 'q': // DECSCUSR (CSI Ps SP q) / XTVERSION (CSI > q)
                switch {
                case e.inter == ' ':
                        switch e.p(0, 1) {
                        case 0, 1, 2:
                                e.cursorShape = 2 // block (blinking variants render steady)
                        case 3, 4:
                                e.cursorShape = 4 // underline
                        case 5, 6:
                                e.cursorShape = 6 // bar
                        }
                case e.private == '>':
                        // XTVERSION: honest identity — apps pick safe fallbacks for
                        // terminals they do not know.
                        e.replies = append(e.replies, "\x1bP>|flint vt100;go-gpui\x1b\\"...)
                }
        case 'c': // DA
                if e.private == '>' {
                        e.replies = append(e.replies, "\x1b[>0;0;0c"...)
                } else {
                        e.replies = append(e.replies, "\x1b[?6c"...)
                }
        case 's': // save cursor (ANSI.SYS)
                e.saveCursor()
        case 'u': // restore cursor
                e.restoreCursor()
                e.pendingWrap = false
        case 't': // window manipulation: report size queries
                switch e.p(0, 0) {
                case 18: // text area size in cells
                        e.replies = append(e.replies, []byte(fmt.Sprintf("\x1b[8;%d;%dt", e.rows, e.cols))...)
                case 14: // text area size in pixels
                        w, h := e.pxW, e.pxH
                        if w <= 0 {
                                w = e.cols * 8
                        }
                        if h <= 0 {
                                h = e.rows * 16
                        }
                        e.replies = append(e.replies, []byte(fmt.Sprintf("\x1b[4;%d;%dt", h, w))...)
                }
        }
}

// takeReplies drains the accumulated query responses.
func (e *vtEmu) takeReplies() []byte {
        if len(e.replies) == 0 {
                return nil
        }
        r := e.replies
        e.replies = nil
        return r
}

// moveCursor places the cursor (CUP); origin mode offsets within the region.
func (e *vtEmu) moveCursor(row, col int) {
        cur := e.cur
        if e.originMode {
                row += cur.top
                row = clamp(row, cur.top, cur.bottom)
        } else {
                row = clamp(row, 0, e.rows-1)
        }
        cur.curY = row
        cur.curX = clamp(col, 0, e.cols-1)
        e.pendingWrap = false
}

// setModes applies SM/RM (and DEC private modes).
func (e *vtEmu) setModes(params []int, private, on bool) {
        for _, m := range params {
                if !private {
                        continue // ANSI SM/RM (IRM insert mode, new-line mode): ignored
                }
                switch m {
                case 1:
                        e.appCursor = on
                case 6:
                        e.originMode = on
                        e.moveCursor(0, 0)
                case 7:
                        e.autowrap = on
                        if !on {
                                e.pendingWrap = false
                        }
                case 25:
                        e.cursorVisible = on
                case 47, 1047:
                        // Alternate screen (47) / alternate + clear (1047):
                        // like 1049, the entry state (cursor + SGR) is saved
                        // and restored on exit — without this, the app's last
                        // SGR background leaks into the shell screen (the
                        // gray wash after a TUI closes).
                        if on {
                                if !e.altActive {
                                        e.saveCursor()
                                }
                                e.switchScreen(true)
                                if m == 1047 {
                                        e.eraseDisplay(2)
                                }
                        } else {
                                e.switchScreen(false)
                                e.restoreCursor()
                        }
                case 1048:
                        if on {
                                e.saveCursor()
                        } else {
                                e.restoreCursor()
                                e.pendingWrap = false
                        }
                case 1049:
                        if on {
                                if !e.altActive {
                                        e.saveCursor()
                                }
                                e.switchScreen(true)
                                e.eraseDisplay(2)
                        } else {
                                e.switchScreen(false)
                                e.restoreCursor()
                                e.pendingWrap = false
                        }
                case 2004:
                        e.bracketedPaste = on
                case 1000, 1001, 1005: // mouse press/release (1001/1005 legacy encodings: tracked as 1000)
                        e.mousePress = on
                case 1002:
                        e.mouseDrag = on
                case 1003:
                        e.mouseAny = on
                case 1004:
                        e.focusMode = on
                case 1006:
                        e.mouseSGR = on
                case 2026:
                        e.syncOutput = on
                }
        }
}

// modeValue answers DECRQM: 1 set, 2 reset, 0 unrecognized.
func (e *vtEmu) modeValue(m int) int {
        switch m {
        case 1:
                return b2v(e.appCursor)
        case 6:
                return b2v(e.originMode)
        case 7:
                return b2v(e.autowrap)
        case 25:
                return b2v(e.cursorVisible)
        case 47, 1047, 1049:
                return b2v(e.altActive)
        case 1000:
                return b2v(e.mousePress)
        case 1002:
                return b2v(e.mouseDrag)
        case 1003:
                return b2v(e.mouseAny)
        case 1004:
                return b2v(e.focusMode)
        case 1006:
                return b2v(e.mouseSGR)
        case 2004:
                return b2v(e.bracketedPaste)
        case 2026:
                return b2v(e.syncOutput)
        }
        return 0
}

func b2v(on bool) int {
        if on {
                return 1
        }
        return 2
}

// switchScreen toggles between primary and alternate. The alternate screen
// never touches the history.
// saveCursor captures cursor position + SGR + charset (DECSC).
func (e *vtEmu) saveCursor() {
        s := e.cur
        s.saved = savedCursor{x: s.curX, y: s.curY, fg: e.fg, bg: e.bg, attrs: e.attrs, g0Dec: e.g0Dec, g1Dec: e.g1Dec, g1Locked: e.g1Locked}
}

// restoreCursor restores a DECSC save (DECRSC).
func (e *vtEmu) restoreCursor() {
        s := e.cur
        s.curX = clamp(s.saved.x, 0, e.cols-1)
        s.curY = clamp(s.saved.y, 0, e.rows-1)
        e.fg, e.bg, e.attrs = s.saved.fg, s.saved.bg, s.saved.attrs
        e.g0Dec, e.g1Dec, e.g1Locked = s.saved.g0Dec, s.saved.g1Dec, s.saved.g1Locked
        e.pendingWrap = false
}

// decSpecial maps DEC special-graphics runes to their Unicode glyphs.
var decSpecial = map[rune]rune{
        '`': '◆', 'a': '▒', 'b': '␉', 'c': '␌', 'd': '␍', 'e': '␊', 'f': '°', 'g': '±',
        'h': '␤', 'i': '␋', 'j': '┘', 'k': '┐', 'l': '┌', 'm': '└', 'n': '┼', 'o': '⎺',
        'p': '⎻', 'q': '─', 'r': '⎼', 's': '⎽', 't': '├', 'u': '┤', 'v': '┴', 'w': '┬',
        'x': '│', 'y': '≤', 'z': '≥', '{': 'π', '|': '≠', '}': '£', '~': '·', '_': '\u00a0',
}

func (e *vtEmu) activeDEC() bool {
        if e.g1Locked {
                return e.g1Dec
        }
        return e.g0Dec
}
func (e *vtEmu) switchScreen(alt bool) {
        if alt == e.altActive {
                return
        }
        e.altActive = alt
        if alt {
                e.cur = &e.alt
                // The alternate screen starts with a full scroll region;
                // the primary's region is preserved across the switch.
                e.cur.top, e.cur.bottom = 0, e.rows-1
        } else {
                e.cur = &e.prim
        }
        e.pendingWrap = false
}

// fullReset (ESC c).
func (e *vtEmu) fullReset() {
        e.altActive = false
        e.cur = &e.prim
        e.cursorVisible = true
        e.autowrap = true
        e.originMode = false
        e.appCursor = false
        e.bracketedPaste = false
        e.mousePress, e.mouseDrag, e.mouseAny, e.mouseSGR = false, false, false, false
        e.focusMode = false
        e.syncOutput = false
        e.cursorShape = 0
        e.g0Dec, e.g1Dec, e.g1Locked = false, false, false
        e.fg, e.bg = defaultColor, defaultColor
        e.attrs = 0
        e.resetScreen(&e.prim)
        e.resetScreen(&e.alt)
        e.pendingWrap = false
}

// ---------------------------------------------------------------------------
// cell placement and scrolling
// ---------------------------------------------------------------------------

// putRune writes one rune at the cursor (DEC autowrap semantics).
func (e *vtEmu) putRune(r rune) {
        cur := e.cur
        if e.activeDEC() {
                if m, ok := decSpecial[r]; ok {
                        r = m
                }
        }
        w := runeWidth(r)
        if e.pendingWrap {
                // The wrap-pending flag: the next glyph starts a new line.
                cur.curX = 0
                e.index()
                e.pendingWrap = false
        }
        if w == 2 && cur.curX == e.cols-1 {
                // A wide char straddling the edge: wrap first (or drop it).
                if e.autowrap {
                        cur.curX = 0
                        e.index()
                } else {
                        return
                }
        }
        cur.grid[cur.curY][cur.curX] = vtCell{r: r, fg: e.fg, bg: e.bg, at: e.attrs}
        if w == 2 && cur.curX+1 < e.cols {
                cur.grid[cur.curY][cur.curX+1] = vtCell{tail: true, fg: e.fg, bg: e.bg, at: e.attrs}
        }
        cur.curX += w
        if cur.curX >= e.cols {
                if e.autowrap {
                        cur.curX = e.cols - 1
                        e.pendingWrap = true
                } else {
                        cur.curX = e.cols - 1
                }
        }
}

// index moves the cursor down one row, scrolling the region at its bottom.
func (e *vtEmu) index() {
        cur := e.cur
        if cur.curY == cur.bottom {
                e.scrollUp()
        } else if cur.curY < e.rows-1 {
                cur.curY++
        }
}

func (e *vtEmu) reverseIndex() {
        cur := e.cur
        if cur.curY == cur.top {
                e.scrollDown()
        } else if cur.curY > 0 {
                cur.curY--
        }
}

// scrollUp scrolls the region one row: the top row leaves (to the history
// on the primary screen when the region is the full screen), a blank row
// lands at the region bottom.
func (e *vtEmu) scrollUp() {
        cur := e.cur
        if cur.top == 0 && cur.bottom == e.rows-1 && !e.altActive {
                e.pushHistory(cur.grid[0])
        }
        copy(cur.grid[cur.top:cur.bottom], cur.grid[cur.top+1:cur.bottom+1])
        cur.grid[cur.bottom] = e.makeEraseCells(e.cols)
}

// scrollDown scrolls the region down one row.
func (e *vtEmu) scrollDown() {
        cur := e.cur
        copy(cur.grid[cur.top+1:cur.bottom+1], cur.grid[cur.top:cur.bottom])
        cur.grid[cur.top] = e.makeEraseCells(e.cols)
}

// insertLine inserts a blank line at y inside the region (IL).
func (e *vtEmu) insertLine(y int) {
        cur := e.cur
        if y < cur.top || y > cur.bottom {
                return
        }
        copy(cur.grid[y+1:cur.bottom+1], cur.grid[y:cur.bottom])
        cur.grid[y] = e.makeEraseCells(e.cols)
}

// deleteLine removes the line at y inside the region (DL).
func (e *vtEmu) deleteLine(y int) {
        cur := e.cur
        if y < cur.top || y > cur.bottom {
                return
        }
        copy(cur.grid[y:cur.bottom], cur.grid[y+1:cur.bottom+1])
        cur.grid[cur.bottom] = e.makeEraseCells(e.cols)
}

// eraseDisplay (ED): 0 cursor→end, 1 start→cursor, 2 all, 3 all + history.
func (e *vtEmu) eraseDisplay(n int) {
        cur := e.cur
        switch n {
        case 0:
                e.eraseCells(cur.curY, cur.curX, e.rows-1, e.cols-1)
        case 1:
                e.eraseCells(0, 0, cur.curY, cur.curX)
        case 2, 3:
                for i := range cur.grid {
                        cur.grid[i] = e.makeEraseCells(e.cols)
                }
                if n == 3 {
                        e.history = nil
                }
        }
}

// eraseLine (EL).
func (e *vtEmu) eraseLine(n int) {
        cur := e.cur
        switch n {
        case 0:
                e.eraseCells(cur.curY, cur.curX, cur.curY, e.cols-1)
        case 1:
                e.eraseCells(cur.curY, 0, cur.curY, cur.curX)
        case 2:
                e.eraseCells(cur.curY, 0, cur.curY, e.cols-1)
        }
}

// eraseCells blanks rows [r0..r1], columns [c0..c1] (inclusive).
func (e *vtEmu) eraseCells(r0, c0, r1, c1 int) {
        cur := e.cur
        for y := r0; y <= r1 && y < e.rows; y++ {
                row := cur.grid[y]
                for x := c0; x <= c1 && x < e.cols; x++ {
                        row[x] = e.eraseCell()
                }
        }
}

func (e *vtEmu) deleteChars(n int) {
        cur := e.cur
        row := cur.grid[cur.curY]
        x := cur.curX
        if x >= e.cols {
                return
        }
        if n > e.cols-x {
                n = e.cols - x
        }
        copy(row[x:], row[x+n:])
        tail := row[len(row)-n:]
        for i := range tail {
                tail[i] = e.eraseCell()
        }
}

func (e *vtEmu) insertChars(n int) {
        cur := e.cur
        row := cur.grid[cur.curY]
        x := cur.curX
        if x >= e.cols {
                return
        }
        if n > e.cols-x {
                n = e.cols - x
        }
        copy(row[x+n:], row[x:])
        for i := x; i < x+n; i++ {
                row[i] = e.eraseCell()
        }
}

func (e *vtEmu) eraseChars(n int) {
        cur := e.cur
        x := cur.curX
        end := x + n
        if end > e.cols {
                end = e.cols
        }
        for i := x; i < end; i++ {
                cur.grid[cur.curY][i] = e.eraseCell()
        }
}

// ---------------------------------------------------------------------------
// SGR
// ---------------------------------------------------------------------------

// sgr applies an SGR parameter list (CSI ... m) with ITU T.416 colon
// sub-parameters: "4:0" turns underline off, "4:1".."4:5" select an
// underline style (all rendered as the plain underline), and
// "38:..."/"48:..."/"58:..." carry extended colors through the colon
// form. Gluing the sub-parameter into the main value parsed "4:0" as
// SGR 40 (black background) and left underline stuck on — every row an
// app drew after an underlined header rendered as an underlined blank.
func (e *vtEmu) sgr(params []int, subs [][]int) {
        for i := 0; i < len(params); i++ {
                n := params[i]
                var s []int
                if i < len(subs) {
                        s = subs[i]
                }
                switch {
                case n == 0:
                        e.fg, e.bg = defaultColor, defaultColor
                        e.attrs = 0
                case n == 1:
                        e.attrs |= attrBold
                case n == 2:
                        e.attrs |= attrDim
                case n == 22:
                        e.attrs &^= attrBold | attrDim
                case n == 3:
                        e.attrs |= attrItalic
                case n == 23:
                        e.attrs &^= attrItalic
                case n == 4:
                        // With a colon sub-parameter: 0 clears the underline, 1-5
                        // select a style (single/double/curly/...) that all render
                        // as the plain underline here.
                        if len(s) > 0 {
                                if s[0] == 0 {
                                        e.attrs &^= attrUnderline
                                } else {
                                        e.attrs |= attrUnderline
                                }
                        } else {
                                e.attrs |= attrUnderline
                        }
                case n == 24:
                        e.attrs &^= attrUnderline
                case n == 21:
                        // Doubly underlined (xterm): renders as the plain underline.
                        e.attrs |= attrUnderline
                case n == 9:
                        e.attrs |= attrStrike
                case n == 29:
                        e.attrs &^= attrStrike
                case n == 7:
                        e.attrs |= attrReverse
                case n == 27:
                        e.attrs &^= attrReverse
                case n >= 30 && n <= 37:
                        e.fg = vtColor{idx: uint8(n - 30)}
                case n == 38, n == 48, n == 58:
                        // Extended color, semicolon ("38;5;n") or colon ("38:5:n")
                        // form. 58 is the underline color: consumed but not tracked
                        // (underlines render in the cell's foreground).
                        if n == 58 {
                                // consume the underline-color payload so its parameters
                                // are not read as SGR attributes
                                if len(s) > 0 {
                                        // colon form: subs are attached, nothing to skip
                                } else if _, adv := extendedColor(params[i+1:]); adv > 0 {
                                        i += adv
                                }
                                continue
                        }
                        var c vtColor
                        var adv int
                        if len(s) > 0 {
                                // colon form: subs hang off this parameter, the next
                                // main parameter follows immediately
                                c, _ = extendedColorSubs(s)
                        } else {
                                c, adv = extendedColor(params[i+1:])
                        }
                        if adv > 0 {
                                i += adv
                        }
                        if n == 38 {
                                e.fg = c
                        } else if n == 48 {
                                e.bg = c
                        }
                case n == 39:
                        e.fg = defaultColor
                case n == 59:
                        // underline color default: no-op (not tracked)
                case n >= 40 && n <= 47:
                        e.bg = vtColor{idx: uint8(n - 40)}
                case n == 49:
                        e.bg = defaultColor
                case n >= 90 && n <= 97:
                        e.fg = vtColor{idx: uint8(n - 90 + 8)}
                case n >= 100 && n <= 107:
                        e.bg = vtColor{idx: uint8(n - 100 + 8)}
                }
        }
}

// extendedColorSubs parses the colon sub-parameter list of an extended
// color ("38:5:n" -> [5 n], "38:2:r:g:b" -> [2 r g b]).
func extendedColorSubs(s []int) (vtColor, int) {
        if len(s) == 0 {
                return defaultColor, 0
        }
        switch s[0] {
        case 5:
                if len(s) < 2 {
                        return defaultColor, len(s)
                }
                return vtColor{idx: uint8(clamp(s[1], 0, 255))}, len(s)
        case 2:
                // "2:r:g:b" or ITU "2:colorspace:r:g:b"
                if len(s) >= 5 {
                        return vtColor{rgb: true,
                                r: uint8(clamp(s[2], 0, 255)),
                                g: uint8(clamp(s[3], 0, 255)),
                                b: uint8(clamp(s[4], 0, 255))}, len(s)
                }
                if len(s) < 4 {
                        return defaultColor, len(s)
                }
                return vtColor{rgb: true,
                        r: uint8(clamp(s[1], 0, 255)),
                        g: uint8(clamp(s[2], 0, 255)),
                        b: uint8(clamp(s[3], 0, 255))}, len(s)
        }
        return defaultColor, 0
}

// extendedColor parses 5;n / 2;r;g;b after 38/48; returns the advance.
func extendedColor(rest []int) (vtColor, int) {
        if len(rest) == 0 {
                return defaultColor, 0
        }
        switch rest[0] {
        case 5:
                if len(rest) < 2 {
                        return defaultColor, 1
                }
                return vtColor{idx: uint8(clamp(rest[1], 0, 255))}, 2
        case 2:
                if len(rest) < 4 {
                        return defaultColor, len(rest)
                }
                return vtColor{rgb: true,
                        r: uint8(clamp(rest[1], 0, 255)),
                        g: uint8(clamp(rest[2], 0, 255)),
                        b: uint8(clamp(rest[3], 0, 255))}, 4
        }
        return defaultColor, 0
}

// ---------------------------------------------------------------------------
// OSC
// ---------------------------------------------------------------------------

// oscEnd dispatches a completed OSC payload.
func (e *vtEmu) oscEnd() {
        defer func() {
                e.osc = e.osc[:0]
        }()
        payload := string(e.osc)
        sep := strings.IndexByte(payload, ';')
        if sep < 0 {
                return
        }
        code := payload[:sep]
        body := payload[sep+1:]
        switch code {
        case "0", "2":
                e.title = body
        case "7":
                // Shell integration cwd report: file://host/path → path.
                if p, ok := oscFileURL(body); ok {
                        e.cwd = p
                }
        case "10", "11":
                // Foreground/background color query — every modern TUI (vim,
                // bubbletea/charm apps) probes these at startup. Reply ST-terminated
                // with the theme colors the pane keeps in sync.
                if body == "?" {
                        if code == "10" {
                                e.replies = append(e.replies, []byte(fmt.Sprintf("\x1b]10;rgb:%02x%02x/%02x%02x/%02x%02x\x1b\\",
                                        e.fgR, e.fgR, e.fgG, e.fgG, e.fgB, e.fgB))...)
                        } else {
                                e.replies = append(e.replies, []byte(fmt.Sprintf("\x1b]11;rgb:%02x%02x/%02x%02x/%02x%02x\x1b\\",
                                        e.bgR, e.bgR, e.bgG, e.bgG, e.bgB, e.bgB))...)
                        }
                }
        }
}

// oscFileURL decodes file:// URLs from OSC 7 (percent escapes included).
func oscFileURL(u string) (string, bool) {
        u = strings.TrimPrefix(u, "file://")
        // strip host
        if i := strings.IndexByte(u, '/'); i > 0 {
                u = u[i:]
        } else {
                return "", false
        }
        var sb strings.Builder
        for i := 0; i < len(u); i++ {
                if u[i] == '%' && i+2 < len(u) {
                        hi, ok1 := hexVal(u[i+1])
                        lo, ok2 := hexVal(u[i+2])
                        if ok1 && ok2 {
                                sb.WriteByte(hi<<4 | lo)
                                i += 2
                                continue
                        }
                }
                sb.WriteByte(u[i])
        }
        return sb.String(), true
}

func hexVal(c byte) (byte, bool) {
        switch {
        case c >= '0' && c <= '9':
                return c - '0', true
        case c >= 'a' && c <= 'f':
                return c - 'a' + 10, true
        case c >= 'A' && c <= 'F':
                return c - 'A' + 10, true
        }
        return 0, false
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func clamp(v, lo, hi int) int {
        if v < lo {
                return lo
        }
        if v > hi {
                return hi
        }
        return v
}

// runeWidth is the display width: East Asian wide/fullwidth ranges are 2,
// everything else 1 (combining marks are folded to 1 — terminals rarely
// rely on exact zero-width layout).
func runeWidth(r rune) int {
        if r >= 0x1100 && (r <= 0x115F || // Hangul Jamo
                r == 0x2329 || r == 0x232A ||
                (r >= 0x2E80 && r <= 0x303E) || // CJK radicals, Kangxi
                (r >= 0x3041 && r <= 0x33FF) || // Hiragana .. CJK compat
                (r >= 0x3400 && r <= 0x4DBF) ||
                (r >= 0x4E00 && r <= 0x9FFF) || // CJK Unified
                (r >= 0xA000 && r <= 0xA4CF) || // Yi
                (r >= 0xAC00 && r <= 0xD7A3) || // Hangul syllables
                (r >= 0xF900 && r <= 0xFAFF) ||
                (r >= 0xFE30 && r <= 0xFE6F) ||
                (r >= 0xFF00 && r <= 0xFF60) || // fullwidth forms
                (r >= 0xFFE0 && r <= 0xFFE6) ||
                (r >= 0x20000 && r <= 0x2FFFD) ||
                (r >= 0x30000 && r <= 0x3FFFD)) {
                return 2
        }
        return 1
}
