package workspace

import (
        "testing"

        "github.com/FlameInTheDark/flint/internal/gotools"
)

// TestBottomDocksAreExclusive pins the single-placeholder contract: the
// bottom of the window docks exactly one tool window at a time. Every
// toggle must close all sibling docks (including Git Log, which was
// missing from every sibling list before the fix — opening Git Log and
// then any other panel stacked both into the one placeholder).
func TestBottomDocksAreExclusive(t *testing.T) {
        type dock struct {
                name  string
                open  func(ws *Workspace)
                shown func(ws *Workspace) bool
        }
        docks := []dock{
                {"terminal", func(ws *Workspace) { ws.ToggleTerminal(nil) }, func(ws *Workspace) bool { return ws.ShowTerminal }},
                {"go output", func(ws *Workspace) {
                        // toggleGoOutput needs a live (or finished) task handle: start
                        // the cheapest real process so the toggle's guard passes.
                        ws.GoTask = gotools.Start(gotools.Spec{Program: "true", Dir: "."}, nil)
                        ws.toggleGoOutput()
                }, func(ws *Workspace) bool { return ws.ShowGoOutput }},
                {"problems", func(ws *Workspace) { ws.toggleProblems() }, func(ws *Workspace) bool { return ws.ShowProblems }},
                {"debug", func(ws *Workspace) { ws.showDebug() }, func(ws *Workspace) bool { return ws.ShowDebug }},
                {"todos", func(ws *Workspace) { ws.toggleTodos(nil, nil) }, func(ws *Workspace) bool { return ws.ShowTodos }},
                {"vulns", func(ws *Workspace) { ws.toggleVulns() }, func(ws *Workspace) bool { return ws.ShowVulns }},
                {"profile", func(ws *Workspace) { ws.toggleProfile() }, func(ws *Workspace) bool { return ws.ShowProfile }},
                {"git log", func(ws *Workspace) { ws.toggleGitLog(nil, nil) }, func(ws *Workspace) bool { return ws.ShowGitLog }},
        }

        newWS := func(t *testing.T) *Workspace {
                t.Helper()
                ws := New("")
                // The terminal toggle spawns a real shell session otherwise.
                ws.Term = nil
                ws.NewTerminal()
                return ws
        }

        for _, first := range docks {
                for _, second := range docks {
                        if first.name == second.name {
                                continue
                        }
                        t.Run(first.name+" then "+second.name, func(t *testing.T) {
                                ws := newWS(t)
                                first.open(ws)
                                if !first.shown(ws) {
                                        t.Fatalf("opening %q did not raise its flag", first.name)
                                }
                                second.open(ws)
                                for _, d := range docks {
                                        shown := d.shown(ws)
                                        want := d.name == second.name
                                        if shown != want {
                                                t.Fatalf("after opening %q over %q, %q shown=%v want %v", second.name, first.name, d.name, shown, want)
                                        }
                                }
                        })
                }
        }
}

// TestBottomDockToggleClosesItself: flipping an open dock's toggle hides
// it again (the plain off path must survive the hideBottomDocks refactor).
func TestBottomDockToggleClosesItself(t *testing.T) {
        ws := New("")
        ws.NewTerminal()

        ws.ToggleTerminal(nil)
        if !ws.ShowTerminal {
                t.Fatalf("terminal toggle did not open the dock")
        }
        ws.ToggleTerminal(nil)
        if ws.ShowTerminal {
                t.Fatalf("terminal toggle did not close the dock")
        }

        ws.toggleProblems()
        if !ws.ShowProblems {
                t.Fatalf("problems toggle did not open the dock")
        }
        ws.toggleProblems()
        if ws.ShowProblems {
                t.Fatalf("problems toggle did not close the dock")
        }

        ws.toggleGitLog(nil, nil)
        if !ws.ShowGitLog {
                t.Fatalf("git log toggle did not open the dock")
        }
        ws.toggleGitLog(nil, nil)
        if ws.ShowGitLog {
                t.Fatalf("git log toggle did not close the dock")
        }
}
