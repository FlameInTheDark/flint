package workspace

import (
        "context"
        "fmt"
        "path/filepath"
        "time"

        "github.com/FlameInTheDark/flint/internal/editor"
        "github.com/FlameInTheDark/flint/internal/ui"
        "github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
        "github.com/FlameInTheDark/go-gpui/gpui"
        "github.com/FlameInTheDark/go-gpui/platform"
        "github.com/FlameInTheDark/go-gpui/style"
)

const toolRailWidth = 36

type toolLoad struct {
        cancel context.CancelFunc
        result toolResult
}

type toolPanels struct {
        rail                            bool
        left                            string // empty selects the project tree when ShowTree is set
        git, todos                      *toolLoad
        gitOp                           *gitOperation
        gitRefresh                      bool
        gitRefreshQueued                bool
        gitMessage                      string
        gitMessageError                 bool
        gitHistory                      bool
        gitCollapsed                    [3]bool
        gitDraft                        ui.InputState
        gitFocus                        gpui.FocusHandle
        gitLog                          *gitLogLoad
        gitLogFiles                     *gitLogFilesLoad
        gitLogSel                       int
        gitLogFileSel                   int
        gitLogRef                       string // branch filter (full ref; "" = current HEAD)
        gitLogScroll                    *elements.ScrollHandle
        gitLogTop, gitLogLeft           float32
        gitLogListScroll                *elements.ScrollHandle
        gitLogListTop, gitLogListLeft   float32
        gitLogFilesScroll               *elements.ScrollHandle
        gitLogFilesTop, gitLogFilesLeft float32
        outlineBuffer                   *editor.Buffer
        outlineRevision                 uint64
        outline                         []toolEntry
        leftScroll, todoScroll          *elements.ScrollHandle
        leftTop, leftLeft               float32
        todoTop, todoLeft               float32
}

func (p *toolPanels) resetProject() {
        for _, load := range []*toolLoad{p.git, p.todos} {
                if load != nil {
                        load.cancel()
                }
        }
        if p.gitLog != nil {
                p.gitLog.cancel()
        }
        if p.gitLogFiles != nil {
                p.gitLogFiles.cancel()
        }
        p.gitLog, p.gitLogFiles, p.gitLogRef = nil, nil, ""
        p.gitLogSel, p.gitLogFileSel = 0, 0
        p.git, p.todos, p.left = nil, nil, ""
        p.gitMessage, p.gitRefresh = "", false
        p.gitMessageError = false
        p.gitHistory, p.gitCollapsed, p.gitDraft = false, [3]bool{}, ui.InputState{}
        if p.gitOp != nil {
                p.gitOp.cancel()
                p.gitOp = nil
        }
}

func (ws *Workspace) railWidth() float32 {
        if ws.tools.rail {
                return toolRailWidth
        }
        return 0
}

func (ws *Workspace) paneLeft() float32 {
        x := ws.railWidth()
        if ws.tools.left != "" || (ws.ShowTree && ws.Tree != nil) {
                x += ws.effectiveTreeWidth()
        }
        return x
}

func (ws *Workspace) outline() toolResult {
        b := ws.Buf()
        if b == nil || b.Kind != editor.KindText || b.LanguageOf() != "go" {
                return toolResult{info: "Open a Go source file to see its structure."}
        }
        p := &ws.tools
        if p.outlineBuffer != b || p.outlineRevision != b.Revision {
                p.outlineBuffer, p.outlineRevision = b, b.Revision
                p.outline = goOutline(b.Text())
        }
        info := b.Name
        if len(p.outline) == 0 {
                info += " · no declarations"
        }
        return toolResult{entries: p.outline, info: info}
}

// startToolLoad only accesses snapshots of workspace inputs off the UI thread.
func (ws *Workspace) startToolLoad(kind string, update updateFn, w *gpui.Window) {
        var work func(context.Context) toolResult
        var dest **toolLoad
        if kind == "git" {
                if ws.tools.gitOp != nil {
                        return
                }
                ws.tools.gitRefresh = false
                dest = &ws.tools.git
                dir := ws.Root
                if b := ws.Buf(); dir == "" && b != nil && b.Path != "" {
                        dir = filepath.Dir(b.Path)
                }
                if old := ws.tools.git; dir == "" && old != nil {
                        dir = old.result.repo
                }
                history := ws.tools.gitHistory
                work = func(ctx context.Context) toolResult { return gitStatus(ctx, dir, history) }
        } else {
                dest = &ws.tools.todos
                root := ws.Root
                opened := make(map[string]string)
                for _, b := range ws.Buffers {
                        if path, err := filepath.Abs(b.Path); canBreakpoint(b) && err == nil {
                                opened[path] = b.Text()
                        }
                }
                work = func(ctx context.Context) toolResult { return scanTodos(ctx, root, opened) }
        }
        if old := *dest; old != nil {
                old.cancel()
        }
        ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
        load := &toolLoad{cancel: cancel, result: toolResult{info: "Loading…"}}
        *dest = load
        if dispatch := ws.dispatch; dispatch != nil {
                go func() {
                        result := work(ctx)
                        cancel()
                        defer func() { _ = recover() }()
                        dispatch(func() {
                                defer func() { _ = recover() }()
                                update(func(s *Workspace) {
                                        if (kind == "git" && s.tools.git == load) || (kind == "todo" && s.tools.todos == load) {
                                                load.result = result
                                        }
                                })
                                w.Refresh()
                        })
                }()
        } else {
                load.result = work(ctx)
                cancel()
        }
}

func (ws *Workspace) selectLeftTool(kind string, update updateFn, w *gpui.Window) {
        if ws.tools.left == kind {
                ws.tools.left = ""
        } else {
                ws.tools.left = kind
                ws.tools.leftScroll = elements.NewScrollHandle()
                if kind == "git" {
                        ws.startToolLoad(kind, update, w)
                }
        }
        ws.ShowTree = false
}

// rightRailWidth is the width reserved for the right tool rail (the
// Database/API buttons live there so their explorers can open as full
// editor tabs without crowding the left project panel).
func (ws *Workspace) rightRailWidth() float32 {
	if ws.tools.rail {
		return toolRailWidth
	}
	return 0
}

// explorerTabIndex finds the open explorer tab of a kind, or -1.
func (ws *Workspace) explorerTabIndex(kind editor.BufferKind) int {
	for i, b := range ws.Buffers {
		if b.Kind == kind {
			return i
		}
	}
	return -1
}

// toggleDBExplorerTab flips the Database RIGHT panel (IntelliJ-style
// structure dock): tree on top, selected-object detail below.
func (ws *Workspace) toggleDBExplorerTab(update updateFn, w *gpui.Window) {
	ws.db.panelOpen = !ws.db.panelOpen
	if ws.db.panelOpen {
		ws.ensureDBProfiles()
	}
	if w != nil {
		w.Refresh()
	}
}

// toggleAPIExplorerTab opens/focuses the API explorer tab, or closes
// it when it is already the active tab.
func (ws *Workspace) toggleAPIExplorerTab(update updateFn, w *gpui.Window) {
	ws.ensureAPIAutoCollection()
	kind := editor.KindAPIExplorer
	if idx := ws.explorerTabIndex(kind); idx >= 0 {
		if ws.Active == idx {
			ws.CloseEditor()
		} else {
			ws.Active = idx
			ws.lastActiveBuf = nil
		}
	} else {
		ws.openAPIExplorerTab()
	}
	if w != nil {
		w.Focus(ws.FocusEditor)
		w.Refresh()
	}
}

// openDBExplorerTab shows the Database right panel (call inside an update).
func (ws *Workspace) openDBExplorerTab() {
	ws.db.panelOpen = true
	ws.ensureDBProfiles()
}

// openAPIExplorerTab creates the API explorer tab if absent and
// activates it (call inside an update).
func (ws *Workspace) openAPIExplorerTab() {
	ws.ensureAPIState()
	if idx := ws.explorerTabIndex(editor.KindAPIExplorer); idx >= 0 {
		ws.Active = idx
		return
	}
	ws.ensureAPITabs()
	buf := editor.NewBuffer("", "API Client", "")
	buf.Kind = editor.KindAPIExplorer
	ws.addBuffer(buf)
	ws.apiTabs[buf] = &apiTabState{subTab: "explorer", respSub: "body", respPretty: true, respScroll: elements.NewScrollHandle()}
}

// renderRightRail builds the right-edge tool rail (Database / API
// Client buttons opening their explorer tabs).
func renderRightRail(ws *Workspace, t ui.Theme, update updateFn) gpui.Element {
	height := max(0, ws.WindowSize.Height.AsF32()-ws.chromeTop()-ui.StatusHeight)
	rail := elements.NewDiv().Flex().FlexCol().ItemsCenter().W(ui.Px(toolRailWidth)).H(ui.Px(height)).FlexShrink(0).MinH_0().
		OverflowYScroll().Py(ui.DefPx(4)).BgColor(t.Crust).BorderL_1().BorderColor(t.Surface1)
	btn := func(id, label string, active bool, run func(*gpui.Window)) *elements.Div {
		color := t.Dim
		b := elements.NewDiv().ID(elements.ButtonID("tool-" + id)).Flex().FlexShrink(0).ItemsCenter().JustifyCenter().
			W(ui.Px(30)).H(ui.Px(30)).Rounded(ui.AbsPx(5)).TooltipBuilder(ui.Tooltip(label)).CursorPointer().
			Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
			OnClick(func(_ gpui.ClickEvent, w *gpui.Window) { run(w); w.Refresh() })
		if active {
			b = b.BgColor(t.Surface2)
			color = t.Accent
		}
		return b.Child(ui.ToolbarIcon(id, color))
	}
	isActive := func(kind editor.BufferKind) bool {
		idx := ws.explorerTabIndex(kind)
		return idx >= 0 && ws.Active == idx
	}
	return rail.
		Child(btn("database", "Database · structure (Ctrl+Shift+D)", ws.db.panelOpen, func(w *gpui.Window) {
			update(func(s *Workspace) { s.toggleDBExplorerTab(update, w) })
		})).
		Child(btn("api", "API client · collections (Ctrl+Shift+I)", isActive(editor.KindAPIExplorer), func(w *gpui.Window) {
			update(func(s *Workspace) { s.toggleAPIExplorerTab(update, w) })
		}))
}

func (ws *Workspace) toggleTodos(update updateFn, w *gpui.Window) {
        ws.ShowTodos = !ws.ShowTodos
        if ws.ShowTodos {
                ws.hideBottomDocks()
                ws.ShowTodos = true
                if ws.tools.todoScroll == nil {
                        ws.tools.todoScroll = elements.NewScrollHandle()
                }
                ws.startToolLoad("todo", update, w)
        }
}

func renderToolRail(ws *Workspace, t ui.Theme, update updateFn, project func(*gpui.Window)) gpui.Element {
        const buttonSize, gap, edge, divider = 30, 2, 4, 1
        height := max(0, ws.WindowSize.Height.AsF32()-ws.chromeTop()-ui.StatusHeight)
        rail := elements.NewDiv().Flex().FlexCol().W(ui.Px(toolRailWidth)).H(ui.Px(height)).FlexShrink(0).MinH_0().OverflowYScroll().Py(ui.DefPx(edge)).BgColor(t.Crust).BorderR_1().BorderColor(t.Surface1)
        icon := func(id, label string, active bool, run func(*gpui.Window)) *elements.Div {
                color := t.Dim
                b := elements.NewDiv().ID(elements.ButtonID("tool-" + id)).Flex().FlexShrink(0).ItemsCenter().JustifyCenter().W(ui.Px(buttonSize)).H(ui.Px(buttonSize)).Rounded(ui.AbsPx(5)).TooltipBuilder(ui.Tooltip(label)).CursorPointer().
                        Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).OnClick(func(_ gpui.ClickEvent, w *gpui.Window) { run(w); w.Refresh() })
                if active {
                        b.BgColor(t.Surface2)
                        color = t.Accent
                }
                return b.Child(ui.ToolbarIcon(id, color))
        }
        left := func(kind string) func(*gpui.Window) {
                return func(w *gpui.Window) { update(func(s *Workspace) { s.selectLeftTool(kind, update, w) }) }
        }
        bottom := func(f func(*Workspace, *gpui.Window)) func(*gpui.Window) {
                return func(w *gpui.Window) { update(func(s *Workspace) { f(s, w) }); w.Focus(ws.FocusEditor) }
        }
        sideTools := elements.NewDiv().Flex().FlexCol().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(gap)).
                Child(icon("project", "Project explorer (Ctrl+B)", ws.ShowTree && ws.Tree != nil && ws.tools.left == "", project)).
                Child(icon("structure", "Structure · Go declarations", ws.tools.left == "structure", left("structure"))).
                Child(icon("git", "Git version control · working tree status", ws.tools.left == "git", left("git")))
        dockTools := elements.NewDiv().Flex().FlexColReverse().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(gap)).
                BorderT_1().BorderColor(t.Surface1).Pt(ui.DefPx(edge)).
                Child(icon("terminal", "Toggle terminal (Ctrl+`)", ws.ShowTerminal, func(w *gpui.Window) { update(func(s *Workspace) { s.ToggleTerminal(w) }) })).
                Child(icon("problems", "Problems (Alt+6)", ws.ShowProblems, bottom(func(s *Workspace, _ *gpui.Window) { s.toggleProblems() }))).
                Child(icon("debug", "Toggle Go Debug", ws.ShowDebug, bottom(func(s *Workspace, _ *gpui.Window) { s.toggleDebug() }))).
                Child(icon("todo", "TODOs · Go source comments", ws.ShowTodos, bottom(func(s *Workspace, w *gpui.Window) { s.toggleTodos(update, w) }))).
                Child(icon("vulns", "Vulnerabilities · govulncheck", ws.ShowVulns, bottom(func(s *Workspace, _ *gpui.Window) { s.toggleVulns() }))).
                Child(icon("profile", "Profiler · pprof", ws.ShowProfile, bottom(func(s *Workspace, _ *gpui.Window) { s.toggleProfile() }))).
                Child(icon("gitlog", "Git Log · history and branches", ws.ShowGitLog, bottom(func(s *Workspace, w *gpui.Window) { s.toggleGitLog(update, w) })))

        dockCount := 7
        if ws.GoTask != nil {
                dockTools.Child(icon("output", "Go task output", ws.ShowGoOutput, bottom(func(s *Workspace, _ *gpui.Window) { s.toggleGoOutput() })))
                dockCount++
        }
        groupHeight := func(n int) int { return n*buttonSize + (n-1)*gap }
        // Scroll containers measure their children on the scroll axis. Reserve
        // the space explicitly so the lower group is anchored even in that pass.
        occupied := groupHeight(3) + groupHeight(dockCount) + 3*edge + divider
        spacer := max(8, height-float32(occupied))
        return rail.Child(sideTools).Child(elements.NewDiv().H(ui.Px(spacer)).FlexShrink(0)).Child(dockTools)
}

func renderLeftTool(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) gpui.Element {
        kind := ws.tools.left
        var panel *elements.Div
        if kind == "git" {
                panel = renderGitPanel(ws, t, update, w)
        } else {
                panel = renderToolList(ws, t, update, kind, "Structure", ws.outline(), ws.tools.leftScroll, &ws.tools.leftTop, nil, func(*gpui.Window) { update(func(s *Workspace) { s.tools.left = "" }) }, w)
        }
        panel.Relative().FlexShrink(0).W(ui.Px(ws.effectiveTreeWidth())).BorderR_1().BorderColor(t.Surface1)
        // The resize grip rides the panel's inner edge (the project tree's
        // grip twin): dragging it re-anchors the shared left-panel width. The
        // hover highlight makes the grip discoverable like the dock strips.
        panel.Child(elements.NewDiv().ID(elements.ButtonID("tool-left-resize")).Absolute().Right(ui.Px(0)).Top(ui.Px(0)).Bottom(ui.Px(0)).W(ui.Px(4)).CursorColResize().
                Hover(func(s *style.StyleRefinement) { s.BgColor(t.Accent.Alpha(0.45)) }).
                OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
                        if ev.Button == platform.ButtonLeft {
                                if hb, ok := w.ListenerHitbox(); ok {
                                        w.CapturePointer(hb.ID)
                                        w.StopPropagation()
                                        ws.gripDrag.press()
                                }
                        }
                }).OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
                if ws.gripDrag.owns(ev.Dragging()) {
                        update(func(s *Workspace) { s.SetTreeWidth(ev.Position.X.AsF32()) })
                        w.Refresh()
                        w.StopPropagation()
                }
        }).OnMouseUp(func(_ platform.MouseUpEvent, w *gpui.Window) { ws.gripDrag.release(); w.ReleasePointer(); w.Refresh() }))
        return panel
}

func renderTodos(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
        result := toolResult{info: "Scan Go sources for TODO and FIXME comments."}
        if load := ws.tools.todos; load != nil {
                result = load.result
        }
        persistScroll(ws.tools.todoScroll, &ws.tools.todoTop)
        return elements.NewDiv().ID(elements.ButtonID("todos-panel")).Flex().FlexCol().H(ui.Px(ws.effectiveTermHeight())).FlexShrink(0).BgColor(t.EditorBg).BorderT_1().BorderColor(t.Surface1).
                // Shared dock resize strip: dragging the top edge re-anchors the
                // bottom dock's height (the terminal dock's edge behavior).
                Child(renderDockResize("todos-resize", t, &ws.gripDrag, func(y float32, w *gpui.Window) {
                        update(func(s *Workspace) { s.SetTermHeight(y) })
                        w.Refresh()
                })).
                Child(renderToolList(ws, t, update, "todo", "TODOs", result, ws.tools.todoScroll, &ws.tools.todoTop,
                        func(w *gpui.Window) { update(func(s *Workspace) { s.startToolLoad("todo", update, w) }) },
                        func(*gpui.Window) { update(func(s *Workspace) { s.ShowTodos = false }) }, w).Flex1().MinH_0())
}

func renderToolList(ws *Workspace, t ui.Theme, update updateFn, kind, title string, result toolResult, scroll *elements.ScrollHandle, stored *float32, refresh, close func(*gpui.Window), w *gpui.Window) *elements.Div {
        button := func(icon, label string, run func(*gpui.Window)) *elements.Div {
                return elements.NewDiv().ID(elements.ButtonID(kind + "-" + icon)).Flex().FlexShrink(0).ItemsCenter().JustifyCenter().W(ui.Px(23)).H(ui.Px(23)).Rounded(ui.AbsPx(4)).CursorPointer().TooltipBuilder(ui.Tooltip(label)).
                        Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).Child(ui.ToolbarIcon(icon, t.Dim)).OnClick(func(_ gpui.ClickEvent, w *gpui.Window) { run(w); w.Refresh() })
        }
        header := elements.NewDiv().Flex().ItemsCenter().H(ui.Px(32)).FlexShrink(0).Gap(ui.DefPx(3)).Px(ui.DefPx(8)).BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1).
                Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().Child(elements.NewText(title).WithTextColor(t.Text)))
        if refresh != nil {
                header.Child(button("refresh", "Refresh "+title, refresh))
        }
        header.Child(button("close", "Hide "+title, close))
        list := debugHList(kind+"-list", scroll, nil, stored, nil, w)
        persistScroll(scroll, stored)
        list.addText(result.info, t.Dim)
        for i, entry := range result.entries {
                label := entry.label
                if kind == "todo" {
                        path := entry.where.path
                        if p, err := filepath.Rel(ws.Root, path); ws.Root != "" && err == nil {
                                path = p
                        }
                        label = fmt.Sprintf("%s:%d · %s", path, entry.where.line, label)
                }
                row := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("%s-item-%d", kind, i))).Flex().FlexShrink(0).ItemsCenter().Gap(ui.DefPx(6)).H(ui.Px(23)).Px(ui.DefPx(4)).OverflowHidden().WhitespaceNowrap().
                        Child(ui.MonoText(entry.badge, t.Accent)).Child(elements.NewText(label).WithTextColor(t.Text))
                if !entry.deleted {
                        row.CursorPointer().Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).OnClick(func(_ gpui.ClickEvent, w *gpui.Window) {
                                update(func(s *Workspace) {
                                        if kind == "structure" {
                                                s.moveToSourceLine(entry.where.line, entry.where.column)
                                        } else {
                                                s.openGoDiagnostic(entry.where)
                                        }
                                })
                                w.Focus(ws.FocusEditor)
                                w.Refresh()
                        })
                }
                wid := float32(4 + measureMonoWidth(w, entry.badge) + 6 + measurePanelText(w, label))
                list.addRow(row, wid, 0)
        }
        return elements.NewDiv().Flex().FlexCol().MinH_0().BgColor(t.EditorBg).Child(header).Child(list.element(t))
}
