package terminal

import (
        "os/exec"
        "strings"
        "testing"
        "time"
)

// The TUI compatibility suite: full-screen programs (htop, vim, neovim,
// bubbletea/charm apps like OpenCode) probe the terminal at startup and
// expect xterm's reporting surface. Each test pins one piece of that
// contract at the emulator level (byte streams in, grid + replies out).

func feed(t *testing.T, e *vtEmu, s string) {
        t.Helper()
        e.Feed([]byte(s))
}

// TestOSCBelSequenceNoLeak pins the OSC terminator bug: a BEL-terminated
// OSC must return the parser to ground state, so the NEXT sequence after
// it is parsed, not printed. vim's startup sends two color queries back
// to back (OSC 10 ? BEL, OSC 11 ? BEL); the leaked version printed the
// second sequence's head as literal "]11;?" into the grid.
func TestOSCBelSequenceNoLeak(t *testing.T) {
        e := newEmu(80, 25, 500)
        feed(t, e, "\x1b]10;?\x07\x1b]11;?\x07\x1b[2J\x1b[1;1Hhello")
        row, _ := e.absoluteRow(0)
        text := string(runesOf(row))
        if strings.Contains(text, "]11") || strings.Contains(text, "]10") {
                t.Fatalf("OSC query leaked into the grid: %q", text)
        }
        if !strings.Contains(text, "hello") {
                t.Fatalf("text after OSC queries missing: %q", text)
        }
}

func runesOf(row []vtCell) []rune {
        out := make([]rune, 0, len(row))
        for _, c := range row {
                if !c.tail {
                        out = append(out, c.r)
                }
        }
        return out
}

// TestOSCColorQueriesReply pins the OSC 10/11 foreground/background
// probes: every modern TUI detects dark/light through them.
func TestOSCColorQueriesReply(t *testing.T) {
        e := newEmu(80, 25, 500)
        feed(t, e, "\x1b]10;?\x07\x1b]11;?\x07")
        r := e.takeReplies()
        if !strings.Contains(string(r), "\x1b]10;rgb:") || !strings.Contains(string(r), "\x1b]11;rgb:") {
                t.Fatalf("color query replies missing: %q", r)
        }
        if !strings.HasSuffix(string(r), "\x1b\\") {
                t.Fatalf("replies must be ST-terminated: %q", r)
        }
}

// TestOSCReplyUsesThemeColors pins the pane→emulator color sync.
func TestOSCReplyUsesThemeColors(t *testing.T) {
        tr := New(t.TempDir())
        tr.AutoStart = false
        tr.SetColors(0xaa, 0xbb, 0xcc, 0x11, 0x22, 0x33)
        tr.mu.Lock()
        tr.emu = newEmu(80, 25, 500)
        tr.emu.fgR, tr.emu.fgG, tr.emu.fgB = tr.fgR, tr.fgG, tr.fgB
        tr.emu.bgR, tr.emu.bgG, tr.emu.bgB = tr.bgR, tr.bgG, tr.bgB
        e := tr.emu
        tr.mu.Unlock()
        feed(t, e, "\x1b]11;?\x07")
        rep := string(e.takeReplies())
        want := "\x1b]11;rgb:1111/2222/3333\x1b\\"
        if !strings.Contains(rep, want) {
                t.Fatalf("theme bg not reported: want %q in %q", want, rep)
        }
}

// TestMouseReportingModes pins DECSET 1000/1002/1003/1006 tracking and the
// SGR + X10 encodings SendMouse produces.
func TestMouseReportingModes(t *testing.T) {
        tr := New(t.TempDir())
        tr.AutoStart = false
        tr.Inject("\x1b[?1000h\x1b[?1006h")
        tr.mu.Lock()
        e := tr.emu
        tr.mu.Unlock()
        if e == nil {
                t.Fatal("no emulator after Inject")
        }
        press := string(e.takeReplies()) // DECSET produces no replies
        _ = press
        if !tr.MouseTracking() {
                t.Fatal("mouse tracking not detected after DECSET 1000/1006")
        }

        // SGR press/release at cell (5,3): CSI < btn ; col ; row M / m.
        tr.SetTestWriteSink(func(b []byte) {
                switch string(b) {
                case "\x1b[<0;5;3M", "\x1b[<0;5;3m":
                default:
                        t.Errorf("unexpected SGR mouse bytes: %q", b)
                }
        })
        tr.SendMouse(MousePress, 5, 3, 0)
        tr.SendMouse(MouseRelease, 5, 3, 0)

        // X10 encoding without 1006: ESC [ M + (32+btn) (32+col) (32+row).
        tr.Inject("\x1b[?1006l")
        var x10 []byte
        tr.SetTestWriteSink(func(b []byte) { x10 = append(x10, b...) })
        tr.SendMouse(MousePress, 5, 3, 0)
        want := "\x1b[M" + string(rune(32+0)) + string(rune(32+5)) + string(rune(32+3))
        if !strings.Contains(string(x10), want) {
                t.Fatalf("X10 press encoding wrong: got %q want %q", x10, want)
        }

        // Wheel: buttons 64 (up) and 65 (down).
        x10 = nil
        tr.SendMouse(MouseWheelUp, 1, 1, 0)
        tr.SendMouse(MouseWheelDown, 1, 1, 0)
        if !strings.Contains(string(x10), "\x1b[M"+string(rune(32+64))) || !strings.Contains(string(x10), "\x1b[M"+string(rune(32+65))) {
                t.Fatalf("wheel encoding wrong: %q", x10)
        }

        // Motion without any-motion/drag modes: nothing sent.
        x10 = nil
        tr.SendMouse(MouseMotion, 2, 2, 0)
        if len(x10) != 0 {
                t.Fatalf("motion sent without 1002/1003: %q", x10)
        }
        // Drag mode with a held button reports motion.
        tr.Inject("\x1b[?1002h")
        tr.SetTestWriteSink(nil)
        tr.SendMouse(MousePress, 1, 1, 0)
        x10 = nil
        tr.SetTestWriteSink(func(b []byte) { x10 = append(x10, b...) })
        tr.SendMouse(MouseMotion, 4, 2, 0)
        // button 0 | 32 = 32
        if !strings.Contains(string(x10), "\x1b[M"+string(rune(32+0|32))) {
                t.Fatalf("drag motion encoding wrong: %q", x10)
        }
}

// TestFocusReporting pins DECSET 1004 focus in/out reporting.
func TestFocusReporting(t *testing.T) {
        tr := New(t.TempDir())
        tr.AutoStart = false
        var sent []byte
        tr.SetTestWriteSink(func(b []byte) { sent = append(sent, b...) })

        // Mode off: no reports.
        tr.SetFocusState(true)
        tr.SetFocusState(false)
        if len(sent) != 0 {
                t.Fatalf("focus reports without DECSET 1004: %q", sent)
        }
        tr.Inject("\x1b[?1004h")
        tr.SetFocusState(true)
        tr.SetFocusState(true) // deduplicated
        if !strings.Contains(string(sent), "\x1b[I") || strings.Count(string(sent), "\x1b[I") != 1 {
                t.Fatalf("focus-in reports wrong: %q", sent)
        }
        sent = nil
        tr.SetFocusState(false)
        if string(sent) != "\x1b[O" {
                t.Fatalf("focus-out report wrong: %q", sent)
        }
}

// TestModifiedNavKeys pins the xterm modifier encodings full-screen apps
// bind: ctrl/alt/shift + arrows, tilde keys and F-keys.
func TestModifiedNavKeys(t *testing.T) {
        tr := New(t.TempDir())
        cases := []struct {
                key   string
                ctrl  bool
                alt   bool
                shift bool
                want  string
        }{
                {"up", true, false, false, "\x1b[1;5A"},
                {"right", false, true, false, "\x1b[1;3C"},
                {"left", false, false, true, "\x1b[1;2D"},
                {"home", true, true, false, "\x1b[1;7H"},
                {"pageup", false, false, true, "\x1b[5;2~"},
                {"delete", true, false, false, "\x1b[3;5~"},
                {"f5", false, true, false, "\x1b[15;3~"},
                {"f1", false, false, false, "\x1bOP"},   // SS3 unmodified
                {"f4", true, false, false, "\x1b[1;5S"}, // modified: CSI form
        }
        for _, c := range cases {
                got := string(tr.EncodeKey(c.key, "", c.ctrl, c.alt, c.shift))
                if got != c.want {
                        t.Errorf("EncodeKey(%q, ctrl=%v alt=%v shift=%v) = %q, want %q", c.key, c.ctrl, c.alt, c.shift, got, c.want)
                }
        }
        // Unmodified arrows stay DECCKM-aware: application mode → SS3.
        tr.Inject("\x1b[?1h")
        tr.mu.Lock()
        app := tr.emu.appCursor
        tr.mu.Unlock()
        if !app {
                t.Fatal("DECCKM not tracked")
        }
        if got := string(tr.EncodeKey("up", "", false, false, false)); got != "\x1bOA" {
                t.Errorf("application-mode arrow = %q, want SS3", got)
        }
        // ctrl+letters are still control bytes…
        if got := string(tr.EncodeKey("c", "", true, false, false)); got != "\x03" {
                t.Errorf("ctrl+c = %q, want 0x03", got)
        }
}

// TestWindowOpsQueries pins the CSI 18 t (cells) and 14 t (pixels) size
// reports and the DECRQM mode query.
func TestWindowOpsQueries(t *testing.T) {
        tr := New(t.TempDir())
        tr.AutoStart = false
        tr.Inject("\x1b[18t\x1b[14t")
        tr.mu.Lock()
        e := tr.emu
        tr.mu.Unlock()
        rep := string(e.takeReplies())
        if !strings.Contains(rep, "\x1b[8;24;80t") {
                t.Fatalf("CSI 18 t reply missing: %q", rep)
        }
        if !strings.Contains(rep, "\x1b[4;") {
                t.Fatalf("CSI 14 t reply missing: %q", rep)
        }
        tr.SetPixels(640, 400)
        feed(t, e, "\x1b[14t")
        rep = string(e.takeReplies())
        if !strings.Contains(rep, "\x1b[4;400;640t") {
                t.Fatalf("CSI 14 t with pixels wrong: %q", rep)
        }
        // DECRQM: bracketed paste off → 2; enabled → 1.
        feed(t, e, "\x1b[?2004$p")
        if rep := string(e.takeReplies()); !strings.Contains(rep, "\x1b[?2004;2$y") {
                t.Fatalf("DECRQM reset reply wrong: %q", rep)
        }
        feed(t, e, "\x1b[?2004h\x1b[?2004$p")
        if rep := string(e.takeReplies()); !strings.Contains(rep, "\x1b[?2004;1$y") {
                t.Fatalf("DECRQM set reply wrong: %q", rep)
        }
}

// TestDECSCUSR pins the cursor shape requests.
func TestDECSCUSR(t *testing.T) {
        tr := New(t.TempDir())
        tr.AutoStart = false
        tr.Inject("\x1b[4 q")
        if s := tr.Snapshot(); s.CursorShape != 4 {
                t.Fatalf("underline cursor: shape = %d", s.CursorShape)
        }
        tr.Inject("\x1b[6 q")
        if s := tr.Snapshot(); s.CursorShape != 6 {
                t.Fatalf("bar cursor: shape = %d", s.CursorShape)
        }
        tr.Inject("\x1b[2 q")
        if s := tr.Snapshot(); s.CursorShape != 2 {
                t.Fatalf("block cursor: shape = %d", s.CursorShape)
        }
}

// TestVimStartupGridClean is the end-to-end regression: vim's startup
// (two BEL-terminated color queries, DA/DSR probes, alt screen) must
// leave a clean splash grid — no leaked query fragments, no lost rows.
// Skipped when vim is not installed. GitHub-hosted Windows runners DO
// ship vim, so this runs there: the session must tear down synchronously
// (stopSession) before the TempDir cleanup, or the live shell keeps the
// directory locked and the TempDir removal fails on Windows.
func TestVimStartupGridClean(t *testing.T) {
        if _, err := exec.LookPath("vim"); err != nil {
                t.Skip("vim not installed")
        }
        tr := New(t.TempDir())
        t.Cleanup(func() { stopSession(t, tr) })
        tr.EnsureStarted(100, 25)
        tr.Write([]byte("vim -u NONE -N\r"))
        deadline := time.Now().Add(8 * time.Second)
        var grid string
        for time.Now().Before(deadline) {
                var b strings.Builder
                for _, row := range tr.VisibleRows(0, 25) {
                        line := make([]rune, 0, 100)
                        for _, c := range row {
                                if !c.Tail {
                                        line = append(line, c.R)
                                }
                        }
                        b.WriteString(strings.TrimRight(string(line), " "))
                        b.WriteByte('\n')
                }
                grid = b.String()
                if strings.Contains(grid, "VIM - Vi IMproved") {
                        break
                }
                time.Sleep(50 * time.Millisecond)
        }
        if !strings.Contains(grid, "VIM - Vi IMproved") {
                t.Fatalf("vim splash never rendered")
        }
        for _, leak := range []string{"]10;", "]11;", "[?25l", ">0;27;0c"} {
                if strings.Contains(grid, leak) {
                        t.Fatalf("query fragment %q leaked into the grid:\n%s", leak, grid)
                }
        }
        tr.Write([]byte(":q!\r"))
}

// TestSGRColonSubparameters pins ITU T.416 colon sub-parameter parsing:
// "4:0" clears the underline (modern lipgloss/charm TUIs like OpenCode
// style with "4:1" and unstyle with "4:0" — gluing the sub-parameter
// into the main value parsed "4:0" as SGR 40 and left the underline stuck
// on, painting a full-width underline under every following row), "4:3"
// selects a styled underline, and "38:5:n" colors through the colon form.
func TestSGRColonSubparameters(t *testing.T) {
        e := newEmu(40, 6, 500)
        // underline on (standard), then a colon-off — text after must be plain
        feed(t, e, "\x1b[4mtitle\x1b[4:0mplain")
        row, _ := e.absoluteRow(0)
        if row[0].at&attrUnderline == 0 {
                t.Fatalf("4m did not set underline")
        }
        for i := 5; i < 10; i++ {
                if row[i].at&attrUnderline != 0 {
                        t.Fatalf("4:0 did not clear underline at col %d (attrs=%v)", i, row[i].at)
                }
                if row[i].bg != defaultColor {
                        t.Fatalf("4:0 set a background color (col %d)", i)
                }
        }
        // a colon-styled underline keeps the underline on
        e2 := newEmu(40, 6, 500)
        feed(t, e2, "\x1b[4:3mcurly\x1b[4:0mplain")
        row2, _ := e2.absoluteRow(0)
        if row2[0].at&attrUnderline == 0 {
                t.Fatalf("4:3 did not set underline")
        }
        if row2[5].at&attrUnderline != 0 {
                t.Fatalf("4:0 after 4:3 did not clear underline")
        }
        // colon extended colors
        e3 := newEmu(40, 6, 500)
        feed(t, e3, "\x1b[38:5:196mR\x1b[0m")
        row3, _ := e3.absoluteRow(0)
        if row3[0].fg.idx != 196 {
                t.Fatalf("38:5:196 foreground not applied: got %+v", row3[0].fg)
        }
        e4 := newEmu(40, 6, 500)
        feed(t, e4, "\x1b[48:2:10:20:30mB\x1b[0m")
        row4, _ := e4.absoluteRow(0)
        if !row4[0].bg.rgb || row4[0].bg.r != 10 || row4[0].bg.g != 20 || row4[0].bg.b != 30 {
                t.Fatalf("48:2:r:g:b background not applied: got %+v", row4[0].bg)
        }
        // the value after a colon color is a new main parameter (SGR 1 bold)
        e5 := newEmu(40, 6, 500)
        feed(t, e5, "\x1b[38:5:196;1mX\x1b[0m")
        row5, _ := e5.absoluteRow(0)
        if row5[0].fg.idx != 196 || row5[0].at&attrBold == 0 {
                t.Fatalf("bold after colon color lost: fg=%+v attrs=%v", row5[0].fg, row5[0].at)
        }
}
