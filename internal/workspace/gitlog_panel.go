package workspace

// gitlog_panel.go — the IntelliJ-style Git Log tool window: the branch and
// tag tree on the left, the commit list with its graph in the middle, and
// the selected commit's changed files plus details on the right. Branches
// check out (double-click or context menu), files open their commit diff.

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/FlameInTheDark/flint/internal/ui"
	gc "github.com/FlameInTheDark/go-gpui/color"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/render"
	"github.com/FlameInTheDark/go-gpui/style"
)

// graph lane geometry.
const (
	gitLogLaneW   = 11.0
	gitLogRowH    = 24.0
	gitLogBranchW = 200.0
	gitLogFilesW  = 240.0
	// gitLogMaxGraphLanes caps the fixed graph column: history with more
	// in-flight lanes than this scrolls the extra columns horizontally
	// with the row (the subject column never shifts row to row).
	gitLogMaxGraphLanes = 8
	// gitLogPaletteSize is the number of branch-line colors cycling through
	// the graph (each lineage keeps one color for its whole run).
	gitLogPaletteSize = 6
)

// gitLogLaneColor is the graph palette: one stable color per branch line
// (IntelliJ colors lineages, not lane positions — lanes shift as branches
// merge and collapse, colors must not).
func gitLogLaneColor(t ui.Theme, i int) gc.Hsla {
	palette := []gc.Hsla{t.Sky, t.Mauve, t.Peach, t.Teal, t.Yellow, t.Green}
	return palette[i%len(palette)]
}

// gitLogLabel is the panel's shared text factory.
func gitLogLabel(value string, c gc.Hsla) *elements.Text {
	return elements.NewText(value).WithTextColor(c)
}

// renderGitLog builds the Git Log dock panel.
func renderGitLog(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	height := ws.effectiveTermHeight()
	load := ws.tools.gitLog
	label := gitLogLabel

	button := func(id, text, tooltip string, run func(*gpui.Window)) *elements.Div {
		el := elements.NewDiv().ID(elements.ButtonID("gitlog-" + id)).H(ui.Px(25)).Flex().ItemsCenter().FlexShrink(0).
			Px(ui.DefPx(6)).Rounded(ui.AbsPx(4)).BgColor(t.Surface1).TooltipBuilder(ui.Tooltip(tooltip))
		if run == nil {
			return el.Child(label(text, t.Dim))
		}
		return el.CursorPointer().Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
			OnClick(func(_ gpui.ClickEvent, win *gpui.Window) { run(win); win.Refresh() }).Child(label(text, t.Text))
	}

	panel := elements.NewDiv().ID(elements.ButtonID("gitlog-panel")).
		Flex().FlexCol().H(ui.Px(height)).FlexShrink(0).MinH_0().MinW_0().BgColor(t.EditorBg).TextSize(ui.AbsPx(12)).
		// Shared dock resize strip: dragging the panel's top edge
		// re-anchors the bottom dock's height, exactly like the
		// terminal/problems/todos/debug panels (the strip mounts as
		// the first flex child so it is hit-tested before the toolbar).
		Child(renderDockResize("gitlog-resize", t, &ws.gripDrag, func(y float32, w *gpui.Window) {
			update(func(s *Workspace) { s.SetTermHeight(y) })
			w.Refresh()
		}))

	// ---- toolbar -----------------------------------------------------------
	toolbar := elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(6)).FlexShrink(0).H(ui.Px(34)).Px(ui.DefPx(8)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface2).
		Child(ui.Icon("history", t.Accent, 14)).
		Child(label("Git Log", t.Text))
	busy := ws.tools.gitOp != nil
	if load != nil && load.data.branch != "" {
		toolbar.Child(elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(4)).Px(ui.DefPx(6)).H(ui.Px(22)).
			Rounded(ui.AbsPx(4)).BgColor(t.Surface1).TooltipBuilder(ui.Tooltip("Checked-out branch")).
			Child(ui.Icon("git-branch", t.Dim, 12)).Child(label(load.data.branch, t.Dim)))
	}
	toolbar.Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap())
	if msg := ws.tools.gitMessage; msg != "" {
		col := t.Dim
		if ws.tools.gitMessageError {
			col = t.Red
		}
		toolbar.Child(elements.NewDiv().MaxW(ui.Px(360)).OverflowHidden().WhitespaceNowrap().FlexShrink(0).
			TooltipBuilder(ui.Tooltip(strings.Join(strings.Fields(msg), " "))).
			Child(label(summaryShort(msg), col)))
	}
	toolbar.Child(button("refresh", "Refresh", "Reload history and branches", func(win *gpui.Window) {
		update(func(s *Workspace) { s.tools.gitMessage = ""; s.startGitLogLoad(update, win) })
	}))
	if load != nil && load.data.repo != "" && !busy {
		root := load.data.repo
		toolbar.Child(button("fetch", "Fetch", "Fetch remote changes without modifying files", func(win *gpui.Window) {
			update(func(s *Workspace) { s.startGitLogAction(root, "fetch", "", update, win) })
		}))
		toolbar.Child(button("pull", "Pull", "Pull (fast-forward only)", func(win *gpui.Window) {
			update(func(s *Workspace) { s.startGitLogAction(root, "pull", "", update, win) })
		}))
		toolbar.Child(button("push", "Push", "Push the current branch", func(win *gpui.Window) {
			update(func(s *Workspace) { s.startGitLogAction(root, "push", "", update, win) })
		}))
	}
	panel.Child(toolbar)

	// ---- body --------------------------------------------------------------
	body := elements.NewDiv().Flex().Flex1().MinH_0().MinW_0()
	panel.Child(body)

	if load == nil {
		body.Child(elements.NewDiv().Flex1().Flex().ItemsCenter().JustifyCenter().Child(label("Loading history…", t.Dim)))
		return panel
	}
	data := load.data
	if data.repo == "" {
		body.Child(elements.NewDiv().Flex1().Flex().ItemsCenter().JustifyCenter().Child(label(data.info, t.Dim)))
		return panel
	}
	if len(data.entries) == 0 {
		body.Child(elements.NewDiv().Flex1().Flex().ItemsCenter().JustifyCenter().Child(label(data.info, t.Dim)))
		return panel
	}

	body.Child(renderGitLogBranches(ws, t, update, w, data))
	body.Child(renderGitLogList(ws, t, update, w, data))

	if sel := ws.tools.gitLogSel; sel >= 0 && sel < len(data.entries) {
		body.Child(renderGitLogFiles(ws, t, update, w, data, data.entries[sel]))
	}
	return panel
}

// summaryShort shortens an error/notice to its first few words.
func summaryShort(msg string) string {
	fields := strings.Fields(msg)
	if len(fields) <= 6 {
		return strings.Join(fields, " ")
	}
	return strings.Join(fields[:6], " ") + "…"
}

// renderGitLogBranches builds the left branch/tag tree.
func renderGitLogBranches(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window, data gitLogData) gpui.Element {
	label := gitLogLabel
	if ws.tools.gitLogScroll == nil {
		ws.tools.gitLogScroll = elements.NewScrollHandle()
	}
	// The wrapped list flexes inside a fixed-width shell: the segment
	// carries Flex1 and would otherwise grow over the commit column.
	// The horizontal segment sizes a content column to the widest branch
	// label, so long names get the panel's horizontal scrollbar instead of
	// clipping mid-word.
	shell := elements.NewDiv().ID(elements.ButtonID("gitlog-branches")).
		Flex().FlexCol().W(ui.Px(gitLogBranchW)).FlexShrink(0).MinW_0().MinH_0().
		BorderR_1().BorderColor(t.Surface2)
	list := debugHList("gitlog-branches-list", ws.tools.gitLogScroll, nil, &ws.tools.gitLogTop, &ws.tools.gitLogLeft, w)
	persistScroll(ws.tools.gitLogScroll, &ws.tools.gitLogTop)
	persistScrollLeft(ws.tools.gitLogScroll, &ws.tools.gitLogLeft)

	row := func(id, name string, kind, pad int, active bool, run func(*gpui.Window)) *elements.Div {
		iconName := "git-branch"
		color := t.Text
		if kind == 1 {
			iconName = "download"
			color = t.Dim
		} else if kind == 2 {
			iconName = "tag"
			color = t.Yellow
		}
		el := elements.NewDiv().ID(elements.ButtonID("gitlog-branch-" + id)).
			Flex().ItemsCenter().H(ui.Px(23)).FlexShrink(0).Gap(ui.DefPx(5)).
			Pl(ui.DefPx(float32(10 + pad*12))).Pr(ui.DefPx(4)).Rounded(ui.AbsPx(4)).
			CursorPointer().OverflowHidden().WhitespaceNowrap().
			Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) })
		if active {
			el.BgColor(t.Accent.Alpha(0.15))
		}
		el.Child(ui.Icon(iconName, color, 13)).Child(label(name, color))
		if run != nil {
			el.OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
				run(win)
				if ev.Down.ClickCount == 2 {
					update(func(s *Workspace) {
						if s.tools.gitLog != nil {
							s.startGitLogAction(s.tools.gitLog.data.repo, "checkout", checkoutValue(name), update, win)
						}
					})
				}
			})
			el.OnRightDown(func(ev platform.MouseDownEvent, win *gpui.Window) {
				items := []ui.MenuItem{
					{Label: "Checkout" + checkoutHint(name), Action: func() {
						update(func(s *Workspace) {
							if s.tools.gitLog != nil {
								s.startGitLogAction(s.tools.gitLog.data.repo, "checkout", checkoutValue(name), update, win)
							}
						})
					}},
					{Label: "Show commits on " + name, Action: func() {
						update(func(s *Workspace) { s.setGitLogRef(name, update, win) })
					}},
					{Separator: true},
					{Label: "Copy Branch Name", Action: func() {
						if pw := win.PlatformWindow(); pw != nil {
							pw.WriteClipboard(platform.ClipboardItem{Text: name})
						}
					}},
				}
				openGitLogMenu(ws, update, win, items, ev.Position)
			})
		}
		return el
	}

	// HEAD pseudo-entry resets the filter to the checked-out branch.
	headActive := data.ref == ""
	list.Child(row("head", "HEAD (Current Branch)", 0, 0, headActive, func(win *gpui.Window) {
		update(func(s *Workspace) { s.setGitLogRef("", update, win) })
	}))

	group := func(title string) {
		list.Child(elements.NewDiv().Flex().ItemsCenter().H(ui.Px(22)).FlexShrink(0).
			Pl(ui.DefPx(6)).Child(label("▾  "+title, t.Dim)))
	}
	locals, remotes, tags := 0, 0, 0
	for _, b := range data.branches {
		switch b.kind {
		case 0:
			locals++
		case 1:
			remotes++
		case 2:
			tags++
		}
	}
	group(fmt.Sprintf("Local (%d)", locals))
	for _, b := range data.branches {
		if b.kind != 0 {
			continue
		}
		active := b.current && data.ref == "" || data.ref == b.full
		name := b.name
		if b.current {
			name += "  current"
		}
		bb := b
		list.addRow(row(b.name, name, 0, 1, active, func(win *gpui.Window) {
			update(func(s *Workspace) { s.setGitLogRef(bb.name, update, win) })
		}), branchRowWidth(w, name, 1), 1)
	}
	group(fmt.Sprintf("Remote (%d)", remotes))
	for _, b := range data.branches {
		if b.kind != 1 {
			continue
		}
		active := data.ref == b.name
		bb := b
		list.addRow(row(b.name, b.name, 1, 1, active, func(win *gpui.Window) {
			update(func(s *Workspace) { s.setGitLogRef(bb.name, update, win) })
		}), branchRowWidth(w, b.name, 1), 1)
	}
	group(fmt.Sprintf("Tags (%d)", tags))
	for _, b := range data.branches {
		if b.kind != 2 {
			continue
		}
		active := data.ref == b.name
		bb := b
		list.addRow(row(b.name, b.name, 2, 1, active, func(win *gpui.Window) {
			update(func(s *Workspace) { s.setGitLogRef(bb.name, update, win) })
		}), branchRowWidth(w, b.name, 1), 1)
	}
	return shell.Child(list.element(t))
}

func checkoutHint(name string) string {
	if strings.HasPrefix(name, "origin/") {
		return " (creates a local branch)"
	}
	return ""
}

func checkoutValue(name string) string { return name }

// setGitLogRef filters the log to one branch (full ref or branch name).
func (ws *Workspace) setGitLogRef(ref string, update updateFn, w *gpui.Window) {
	full := ref
	if ws.tools.gitLog != nil {
		for _, b := range ws.tools.gitLog.data.branches {
			if b.name == ref {
				full = b.full
				break
			}
		}
	}
	ws.tools.gitLogRef = full
	ws.tools.gitLogSel = 0
	ws.tools.gitLogFiles = nil
	ws.startGitLogLoad(update, w)
}

// renderGitLogList builds the middle commit list with the graph column.
func renderGitLogList(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window, data gitLogData) gpui.Element {
	label := gitLogLabel
	if ws.tools.gitLogListScroll == nil {
		ws.tools.gitLogListScroll = elements.NewScrollHandle()
	}
	list := debugHList("gitlog-list", ws.tools.gitLogListScroll, nil, &ws.tools.gitLogListTop, &ws.tools.gitLogListLeft, w)
	list.outer.Py(ui.DefPx(2))
	persistScroll(ws.tools.gitLogListScroll, &ws.tools.gitLogListTop)
	persistScrollLeft(ws.tools.gitLogListScroll, &ws.tools.gitLogListLeft)

	// The graph column is ONE fixed width for the whole list: the widest
	// lane count in the history (capped — deeper histories scroll with the
	// row instead of shifting the subject column row to row).
	maxLanes := 2
	for i := range data.entries {
		if n := data.entries[i].laneCount; n > maxLanes {
			n2 := n
			if n2 > gitLogMaxGraphLanes {
				n2 = gitLogMaxGraphLanes
			}
			if n2 > maxLanes {
				maxLanes = n2
			}
		}
	}
	graphW := float32(maxLanes) * gitLogLaneW

	for i := range data.entries {
		e := &data.entries[i]
		idx := i
		selected := ws.tools.gitLogSel == idx
		row := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("gitlog-commit-%d", idx))).
			Flex().ItemsCenter().H(ui.Px(gitLogRowH)).FlexShrink(0).MinW_0().
			Pl(ui.DefPx(6)).Pr(ui.DefPx(8)).Gap(ui.DefPx(6)).
			CursorPointer().OverflowHidden().WhitespaceNowrap().
			Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) })
		if selected {
			row.BgColor(t.Accent.Alpha(0.18))
		}

		// Graph glyph: the IntelliJ-style commit graph. Every row paints
		// the segments crossing its own height - straight quads for
		// the vertical line runs, stroked S-curves where a lane
		// shifts or a merge fans out from the dot - and a round dot
		// on the commit's lane. One canvas per row (the diff-bars
		// pattern); colors are stable per branch line.
		row.Child(elements.NewCanvas(nil, func(bounds geometry.Bounds[geometry.Pixels], win *gpui.Window) {
			origin := bounds.Origin
			laneX := func(l int) float32 {
				if l >= maxLanes {
					l = maxLanes - 1
				}
				return origin.X.AsF32() + float32(l)*gitLogLaneW + gitLogLaneW/2
			}
			dotY := origin.Y.AsF32() + gitLogRowH/2
			for _, ed := range e.edges {
				c := gitLogLaneColor(t, ed.color)
				x1, x2 := laneX(ed.from), laneX(ed.to)
				if ed.from == ed.to && !ed.fromDot {
					// Vertical line run across the whole row.
					bg := gc.SolidBackground(c)
					win.PaintQuad(style.Style{Background: &bg}, geometry.Bounds[geometry.Pixels]{
						Origin: geometry.Point[geometry.Pixels]{X: geometry.Px(x1 - 0.5), Y: origin.Y},
						Size:   geometry.SizePixels(1, gitLogRowH),
					})
					continue
				}
				// S-curve with horizontal tangents at both ends
				// (the IntelliJ lane-shift shape); fromDot edges
				// start at the dot instead of the row's top edge.
				y0 := origin.Y.AsF32()
				if ed.fromDot {
					y0 = dotY
				}
				y1 := origin.Y.AsF32() + gitLogRowH
				ym := (y0 + y1) / 2
				b := render.NewPathBuilder()
				b.MoveTo(geometry.Point[float32]{X: x1, Y: y0})
				b.CubicTo(
					geometry.Point[float32]{X: x1, Y: ym},
					geometry.Point[float32]{X: x2, Y: ym},
					geometry.Point[float32]{X: x2, Y: y1})
				win.PaintPath(b.Stroke(2), bounds, c)
			}
			// The incoming half of the commit's own line (a filtered
			// history jump starts at the dot: nothing above).
			if !e.jump {
				c := gitLogLaneColor(t, e.colorIdx)
				x := laneX(e.lane)
				bg := gc.SolidBackground(c)
				win.PaintQuad(style.Style{Background: &bg}, geometry.Bounds[geometry.Pixels]{
					Origin: geometry.Point[geometry.Pixels]{X: geometry.Px(x - 0.5), Y: origin.Y},
					Size:   geometry.SizePixels(1, gitLogRowH/2),
				})
			}
			// The commit dot: an editor-background halo first (it
			// separates the dot from the lines crossing under it),
			// then the colored circle - the IntelliJ node.
			x := laneX(e.lane)
			ring := render.NewPathBuilder()
			ring.AddCircle(geometry.Point[float32]{X: x, Y: dotY}, 4.5)
			win.PaintPath(ring, bounds, t.EditorBg)
			dot := render.NewPathBuilder()
			dot.AddCircle(geometry.Point[float32]{X: x, Y: dotY}, 3)
			win.PaintPath(dot, bounds, gitLogLaneColor(t, e.colorIdx))
		}).Absolute().Left(ui.Px(0)).Top(ui.Px(0)).W(ui.Px(graphW)).H(ui.Px(gitLogRowH)))

		// Spacer for the graph width (the canvas paints absolutely).
		row.Child(elements.NewDiv().W(ui.Px(graphW)).FlexShrink(0))

		subject := elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().
			TooltipBuilder(ui.Tooltip(e.subject)).
			Child(label(e.subject, t.Text))
		for _, r := range e.refs {
			col := t.Dim
			icon := "git-branch"
			if strings.HasPrefix(r, "tag:") || strings.Contains(r, "tag: ") {
				col = t.Yellow
				icon = "tag"
				r = strings.TrimSpace(strings.TrimPrefix(r, "tag:"))
			}
			subject.Child(elements.NewDiv().FlexShrink(0).Flex().ItemsCenter().Gap(ui.DefPx(3)).
				Px(ui.DefPx(5)).Ml(ui.Px(4)).H(ui.Px(17)).Rounded(ui.AbsPx(3)).BgColor(t.Surface1).
				Child(ui.Icon(icon, col, 11)).Child(label(r, col)))
		}
		row.Child(subject)
		row.Child(elements.NewDiv().W(ui.Px(96)).FlexShrink(0).OverflowHidden().WhitespaceNowrap().Child(label(e.author, t.Dim)))
		row.Child(elements.NewDiv().W(ui.Px(104)).FlexShrink(0).Child(label(e.when, t.Dim)))

		row.OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) {
				s.tools.gitLogSel = idx
				s.tools.gitLogFileSel = 0
				if s.tools.gitLog != nil && idx < len(s.tools.gitLog.data.entries) {
					s.startGitLogFiles(s.tools.gitLog.data.entries[idx].hash, update, win)
				}
			})
			win.Refresh()
		})
		row.OnRightDown(func(ev platform.MouseDownEvent, win *gpui.Window) {
			short, hash := e.short, e.hash
			subj := e.subject
			items := []ui.MenuItem{
				{Label: "Copy Commit Hash", Action: func() {
					if pw := win.PlatformWindow(); pw != nil {
						pw.WriteClipboard(platform.ClipboardItem{Text: hash})
					}
				}},
				{Label: "Copy Commit Message", Action: func() {
					if pw := win.PlatformWindow(); pw != nil {
						pw.WriteClipboard(platform.ClipboardItem{Text: subj})
					}
				}},
			}
			if len(e.parents) > 0 {
				items = append(items, ui.MenuItem{Separator: true},
					ui.MenuItem{Label: "Checkout Commit (detached HEAD)", Action: func() {
						update(func(s *Workspace) {
							if s.tools.gitLog != nil {
								s.startGitLogAction(s.tools.gitLog.data.repo, "checkout", short, update, win)
							}
						})
					}})
			}
			openGitLogMenu(ws, update, win, items, ev.Position)
		})
		list.addRow(row, commitRowWidth(w, e, graphW), 0)
	}
	return list.element(t)
}

// commitRowWidth measures a commit row's painted width: the graph column,
// the subject plus its ref badges, the fixed author/date columns and the
// row's own padding and gaps (6px between the four flex children).
func commitRowWidth(w *gpui.Window, e *gitLogEntry, graphW float32) float32 {
	width := 6 + graphW + measurePanelText(w, e.subject) + 96 + 104 + 8 + 6*3
	for _, r := range e.refs {
		r = strings.TrimSpace(strings.TrimPrefix(r, "tag:"))
		width += 4 + 5*2 + 11 + 3 + measurePanelText(w, r)
	}
	return width
}

// renderGitLogFiles builds the right column: the selected commit's changed
// files and the commit details.
func renderGitLogFiles(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window, data gitLogData, e gitLogEntry) gpui.Element {
	label := gitLogLabel
	col := elements.NewDiv().ID(elements.ButtonID("gitlog-files")).
		Flex().FlexCol().MinH_0().W(ui.Px(gitLogFilesW)).FlexShrink(0).
		BorderL_1().BorderColor(t.Surface2).BgColor(t.EditorBg).TextSize(ui.AbsPx(12))

	header := elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(5)).FlexShrink(0).H(ui.Px(30)).Px(ui.DefPx(8)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface2)
	if files := ws.tools.gitLogFiles; files != nil && files.hash == e.hash {
		header.Child(label(fmt.Sprintf("%d files", len(files.files)), t.Text))
	} else {
		header.Child(label("Loading files…", t.Dim))
	}
	header.Child(elements.NewDiv().Flex1())
	header.Child(elements.NewDiv().ID(elements.ButtonID("gitlog-files-close")).
		Flex().ItemsCenter().JustifyCenter().W(ui.Px(22)).H(ui.Px(22)).Rounded(ui.AbsPx(4)).
		CursorPointer().Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
		TooltipBuilder(ui.Tooltip("Hide changed files")).
		OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) { s.tools.gitLogSel = -1; s.tools.gitLogFiles = nil })
			win.Refresh()
		}).
		Child(ui.Icon("x", t.Dim, 13)))
	col.Child(header)

	if ws.tools.gitLogFilesScroll == nil {
		ws.tools.gitLogFilesScroll = elements.NewScrollHandle()
	}
	files := debugHList("gitlog-files-list", ws.tools.gitLogFilesScroll, nil, &ws.tools.gitLogFilesTop, &ws.tools.gitLogFilesLeft, w)
	persistScroll(ws.tools.gitLogFilesScroll, &ws.tools.gitLogFilesTop)
	persistScrollLeft(ws.tools.gitLogFilesScroll, &ws.tools.gitLogFilesLeft)
	if fl := ws.tools.gitLogFiles; fl != nil && fl.hash == e.hash {
		for i, f := range fl.files {
			fi := i
			entry := f
			color := t.Yellow
			switch f.badge {
			case "A":
				color = t.Green
			case "D":
				color = t.Red
			}
			sel := ws.tools.gitLogFileSel == fi
			frow := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("gitlog-file-%d", fi))).
				Flex().ItemsCenter().H(ui.Px(22)).FlexShrink(0).Gap(ui.DefPx(5)).
				Pl(ui.DefPx(4)).Pr(ui.DefPx(4)).Rounded(ui.AbsPx(4)).
				CursorPointer().OverflowHidden().WhitespaceNowrap().
				Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) })
			if sel {
				frow.BgColor(t.Accent.Alpha(0.15))
			}
			parent := ""
			if len(e.parents) > 0 {
				parent = e.parents[0]
			}
			frow.Child(ui.MonoText(f.badge, color)).
				Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().
					TooltipBuilder(ui.Tooltip(f.label + " · Double-click opens the commit diff")).
					Child(label(filepath.Base(f.label), t.Text)).
					Child(label("  "+filepath.Dir(filepath.ToSlash(f.label)), t.Dim))).
				OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
					update(func(s *Workspace) { s.tools.gitLogFileSel = fi })
					if ev.Down.ClickCount == 2 {
						ws.openGitCommitDiff(data.repo, e.hash, e.short, parent, entry.label, update, win)
						win.Focus(ws.FocusEditor)
					}
					win.Refresh()
				})
			text := filepath.Base(f.label) + "  " + filepath.Dir(filepath.ToSlash(f.label))
			files.addRow(frow, 8+measurePanelText(w, f.badge)+5+measurePanelText(w, text), 0)
		}
	}
	col.Child(files.element(t))

	// Details strip: the commit summary IntelliJ shows under the file list.
	details := elements.NewDiv().Flex().FlexCol().FlexShrink(0).Gap(ui.DefPx(2)).
		P(ui.DefPx(8)).BgColor(t.Surface).BorderT_1().BorderColor(t.Surface2)
	details.Child(elements.NewDiv().OverflowHidden().WhitespaceNowrap().Child(label(e.subject, t.Text)))
	details.Child(label(e.short+"  ·  "+e.author+"  ·  "+e.when, t.Dim))
	parents := "—"
	if len(e.parents) > 0 {
		shorts := make([]string, 0, len(e.parents))
		for _, p := range e.parents {
			if len(p) >= 8 {
				shorts = append(shorts, p[:8])
			} else {
				shorts = append(shorts, p)
			}
		}
		parents = strings.Join(shorts, ", ")
	}
	refLine := "Parent: " + parents
	if len(e.refs) > 0 {
		refLine += "  ·  " + strings.Join(e.refs, ", ")
	}
	details.Child(label(refLine, t.Dim))
	col.Child(details)
	return col
}

// openGitLogMenu opens the right-click popup at the pointer.
func openGitLogMenu(ws *Workspace, update updateFn, w *gpui.Window, items []ui.MenuItem, pos geometry.Point[geometry.Pixels]) {
	update(func(s *Workspace) {
		s.Menu.Open = -1
		s.Popup = &ui.PopupState{Items: items, X: float32(pos.X.AsF32()), Y: float32(pos.Y.AsF32()), Hover: -1, SubFor: -1, SubHover: -1}
	})
	w.Focus(ws.FocusPopup)
	w.Refresh()
}

// branchRowWidth measures a branch tree row's painted width: left padding
// (10 + 12 per indent step), the icon, the gap and the label.
func branchRowWidth(w *gpui.Window, text string, pad int) float32 {
	return float32(10+pad*12) + 13 + 5 + measurePanelText(w, text) + 4
}
