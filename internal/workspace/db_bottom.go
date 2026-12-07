package workspace

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/FlameInTheDark/flint/internal/database"
	"github.com/FlameInTheDark/flint/internal/ui"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/style"
)

// Bottom-tree resize grip shared by the Database/API bottom panels:
// rides the tree section's inner edge; dragging sets the section width
// (baseX is the section's window-x origin at render time).
func bottomTreeGrip(id string, t ui.Theme, drag *gripDragTracker, baseX float32, set func(*Workspace, float32), update updateFn) gpui.Element {
	return elements.NewDiv().ID(elements.ButtonID(id)).Absolute().Right(ui.Px(0)).Top(ui.Px(0)).Bottom(ui.Px(0)).W(ui.Px(5)).CursorColResize().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Accent.Alpha(0.45)) }).
		OnMouseDown(func(ev platform.MouseDownEvent, w *gpui.Window) {
			if ev.Button != platform.ButtonLeft {
				return
			}
			if hb, ok := w.ListenerHitbox(); ok {
				w.CapturePointer(hb.ID)
				w.StopPropagation()
			}
			drag.press()
		}).
		OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
			if !drag.owns(ev.Dragging()) {
				return
			}
			width := ev.Position.X.AsF32() - baseX
			update(func(s *Workspace) { set(s, width) })
			w.Refresh()
			w.StopPropagation()
		}).
		OnMouseUp(func(_ platform.MouseUpEvent, w *gpui.Window) { drag.release(); w.ReleasePointer(); w.Refresh() })
}

func bottomTreeWidth(ws *Workspace, stored float32) float32 {
	if stored <= 0 {
		return 320
	}
	winW := float32(ws.WindowSize.Width.AsF32())
	if winW <= 0 {
		winW = 960
	}
	return clampF(stored, 200, max(220, winW*0.6))
}

// ---------- Database bottom panel ----------

// dbRightPanelWidth is the rendered width of the Database right panel.
func dbRightPanelWidth(ws *Workspace) float32 {
	w := ws.db.panelWidth
	if w <= 0 {
		w = 380
	}
	winW := float32(ws.WindowSize.Width.AsF32())
	if winW <= 0 {
		winW = 960
	}
	return clampF(w, 260, max(300, winW*0.55))
}

// rightPanelWidth is the width paneWidth must reserve for the panel.
func (ws *Workspace) rightPanelWidth() float32 {
	if !ws.db.panelOpen {
		return 0
	}
	return dbRightPanelWidth(ws)
}

func renderDBRightPanel(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) *elements.Div {
	ws.ensureDBProfiles()
	newBtn := elements.NewDiv().ID(elements.ButtonID("db-new")).Flex().FlexShrink(0).ItemsCenter().JustifyCenter().
		W(ui.Px(23)).H(ui.Px(23)).Rounded(ui.AbsPx(4)).CursorPointer().TooltipBuilder(ui.Tooltip("New data source")).
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
		Child(ui.ToolbarIcon("plus", t.Dim)).
		OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
			openContext(dbNewDataSourceMenu(ws, update, win), ev.Down.Position)
			win.Refresh()
		})
	refreshBtn := dbIconBtn("db-refresh-profiles", "refresh", "Reload data sources", t, func(win *gpui.Window) {
		update(func(s *Workspace) {
			s.db.loaded = false
			s.ensureDBProfiles()
		})
		win.Refresh()
	})
	closeBtn := dbIconBtn("db-close-panel", "close", "Hide Database panel", t, func(win *gpui.Window) {
		update(func(s *Workspace) { s.db.panelOpen = false })
		win.Refresh()
	})
	panel := elements.NewDiv().Flex().FlexCol().FlexShrink(0).MinH_0().Relative().
		W(ui.Px(dbRightPanelWidth(ws))).BorderL_1().BorderColor(t.Surface1).BgColor(t.EditorBg)
	// Left-edge resize grip: dragging sets the panel width
	// (width = window width - right rail - pointer x).
	grip := elements.NewDiv().ID(elements.ButtonID("db-right-resize")).Absolute().Left(ui.Px(0)).Top(ui.Px(0)).Bottom(ui.Px(0)).W(ui.Px(5)).CursorColResize().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Accent.Alpha(0.45)) }).
		OnMouseDown(func(ev platform.MouseDownEvent, win *gpui.Window) {
			if ev.Button != platform.ButtonLeft {
				return
			}
			if hb, ok := win.ListenerHitbox(); ok {
				win.CapturePointer(hb.ID)
				win.StopPropagation()
			}
			ws.gripDrag.press()
		}).
		OnMouseMove(func(ev platform.MouseMoveEvent, win *gpui.Window) {
			if !ws.gripDrag.owns(ev.Dragging()) {
				return
			}
			winW := float32(ws.WindowSize.Width.AsF32())
			width := winW - ws.rightRailWidth() - ev.Position.X.AsF32()
			update(func(s *Workspace) { s.db.panelWidth = width })
			win.Refresh()
			win.StopPropagation()
		}).
		OnMouseUp(func(_ platform.MouseUpEvent, win *gpui.Window) { ws.gripDrag.release(); win.ReleasePointer(); win.Refresh() })
	panel = panel.Child(grip)
	panel = panel.Child(dbPanelHeader(t, "Database", newBtn, refreshBtn, closeBtn))
	// Tree (top, grows) + detail (below, scrollable) — the IntelliJ
	// structure split, stacked because the panel is tall and narrow.
	treeWrap := elements.NewDiv().Flex().FlexCol().FlexBasis(ui.Px(0)).FlexGrow(1).MinH_0().MinW_0()
	treeWrap = treeWrap.Child(renderDBTree(ws, t, update, w, openContext))
	panel = panel.Child(treeWrap)
	if ws.db.status != "" {
		panel = panel.Child(elements.NewDiv().FlexShrink(0).Px(ui.DefPx(8)).Py(ui.DefPx(4)).
			BorderT_1().BorderColor(t.Surface1).WhitespaceNowrap().OverflowHidden().
			Child(elements.NewText(ws.db.status).WithTextColor(t.Dim)))
	}
	return panel
}

// hScrollBar is an always-visible horizontal scrollbar overlay for a
// TrackScroll list (the kit paints no persistent one, so overflowing
// tree rows showed no grabbable scrollbar): a bottom track with a
// draggable thumb synced to the handle's left offset, mirroring the
// project tree's scrollbars. It returns nil when the content fits.
func hScrollBar(id string, t ui.Theme, handle *elements.ScrollHandle, storedLeft *float32) gpui.Element {
	if handle == nil {
		return nil
	}
	vp := handle.ViewportSize().Width.AsF32()
	content := handle.ContentSize().Width.AsF32()
	maxLeft := handle.MaxLeft().AsF32()
	if vp <= 0 || content <= vp || maxLeft <= 0 {
		return nil
	}
	trackW := vp - 2*ui.TreeScrollbarInset
	if trackW < 40 {
		return nil
	}
	thumbW := vp / content * trackW
	if thumbW < 24 {
		thumbW = 24
	}
	if thumbW > trackW {
		thumbW = trackW
	}
	travel := trackW - thumbW
	left := float32(0)
	if storedLeft != nil {
		left = *storedLeft
	}
	thumbX := float32(0)
	if travel > 0 {
		thumbX = clampF(left/maxLeft, 0, 1) * travel
	}
	seek := func(localX float32) {
		if travel <= 0 {
			return
		}
		ratio := clampF((localX-thumbW/2)/travel, 0, 1)
		v := ratio * maxLeft
		handle.SetLeft(geometry.Px(v))
		if storedLeft != nil {
			*storedLeft = v
		}
	}
	return elements.NewDiv().ID(elements.ButtonID(id)).
		Absolute().Left(ui.Px(ui.TreeScrollbarInset)).Bottom(ui.Px(ui.TreeScrollbarInset)).
		W(ui.Px(trackW)).H(ui.Px(ui.TreeScrollbarW)).
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1.Alpha(0.5)) }).
		OnMouseDownCapture(func(ev platform.MouseDownEvent, w *gpui.Window) {
			if ev.Button != platform.ButtonLeft {
				return
			}
			if hb, ok := w.ListenerHitbox(); ok {
				seek(ev.Position.X.AsF32() - float32(hb.Bounds.Origin.X))
				w.CapturePointer(hb.ID)
			}
			w.StopPropagation()
			w.Refresh()
		}).
		OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
			if !ev.Dragging() {
				return
			}
			if hb, ok := w.ListenerHitbox(); ok {
				seek(ev.Position.X.AsF32() - float32(hb.Bounds.Origin.X))
			}
			w.StopPropagation()
			w.Refresh()
		}).
		OnMouseUp(func(_ platform.MouseUpEvent, w *gpui.Window) {
			w.ReleasePointer()
			w.Refresh()
		}).
		Child(elements.NewDiv().
			Absolute().Left(ui.Px(thumbX)).Top(ui.Px(1.5)).
			W(ui.Px(thumbW)).H(ui.Px(ui.TreeScrollbarW - 3)).
			Rounded(ui.AbsPx(3)).
			BgColor(t.Surface2))
}

// vScrollBar is the vertical counterpart of hScrollBar: an
// always-visible right-edge track with a draggable thumb, shown
// only when the content overflows vertically.
func vScrollBar(id string, t ui.Theme, handle *elements.ScrollHandle, storedTop *float32) gpui.Element {
	if handle == nil {
		return nil
	}
	vp := handle.ViewportSize().Height.AsF32()
	content := handle.ContentSize().Height.AsF32()
	maxTop := handle.MaxTop().AsF32()
	if vp <= 0 || content <= vp || maxTop <= 0 {
		return nil
	}
	trackH := vp - 2*ui.TreeScrollbarInset
	if trackH < 40 {
		return nil
	}
	thumbH := vp / content * trackH
	if thumbH < 24 {
		thumbH = 24
	}
	if thumbH > trackH {
		thumbH = trackH
	}
	travel := trackH - thumbH
	top := float32(0)
	if storedTop != nil {
		top = *storedTop
	}
	thumbY := float32(0)
	if travel > 0 {
		thumbY = clampF(top/maxTop, 0, 1) * travel
	}
	seek := func(localY float32) {
		if travel <= 0 {
			return
		}
		ratio := clampF((localY-thumbH/2)/travel, 0, 1)
		v := ratio * maxTop
		handle.SetTop(geometry.Px(v))
		if storedTop != nil {
			*storedTop = v
		}
	}
	return elements.NewDiv().ID(elements.ButtonID(id)).
		Absolute().Right(ui.Px(ui.TreeScrollbarInset)).Top(ui.Px(ui.TreeScrollbarInset)).
		W(ui.Px(ui.TreeScrollbarW)).H(ui.Px(trackH)).
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1.Alpha(0.5)) }).
		OnMouseDownCapture(func(ev platform.MouseDownEvent, w *gpui.Window) {
			if ev.Button != platform.ButtonLeft {
				return
			}
			if hb, ok := w.ListenerHitbox(); ok {
				seek(ev.Position.Y.AsF32() - float32(hb.Bounds.Origin.Y))
				w.CapturePointer(hb.ID)
			}
			w.StopPropagation()
			w.Refresh()
		}).
		OnMouseMove(func(ev platform.MouseMoveEvent, w *gpui.Window) {
			if !ev.Dragging() {
				return
			}
			if hb, ok := w.ListenerHitbox(); ok {
				seek(ev.Position.Y.AsF32() - float32(hb.Bounds.Origin.Y))
			}
			w.StopPropagation()
			w.Refresh()
		}).
		OnMouseUp(func(_ platform.MouseUpEvent, w *gpui.Window) {
			w.ReleasePointer()
			w.Refresh()
		}).
		Child(elements.NewDiv().
			Absolute().Left(ui.Px(1.5)).Top(ui.Px(thumbY)).
			W(ui.Px(ui.TreeScrollbarW - 3)).H(ui.Px(thumbH)).
			Rounded(ui.AbsPx(3)).
			BgColor(t.Surface2))
}

func renderDBTree(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().Relative()
	col = col.Child(elements.NewDiv().Flex().ItemsCenter().H(ui.Px(30)).FlexShrink(0).Px(ui.DefPx(8)).Gap(ui.DefPx(6)).
		Child(ui.ToolbarIcon("search", t.Dim)).
		Child(ui.RenderInput(ui.InputConfig{
			ID: "db-filter", State: &ws.db.filterInput, Theme: t, Placeholder: "Filter data sources / tables",
			Focus: ws.db.filterFocus,
			Update: func(f func(*ui.InputState)) {
				update(func(s *Workspace) { f(&s.db.filterInput) })
			},
		})))
	if ws.db.loadErr != "" {
		col = col.Child(elements.NewDiv().Px(ui.DefPx(8)).Py(ui.DefPx(4)).
			Child(elements.NewText("⚠ " + ws.db.loadErr).WithTextColor(t.Red)))
	}
	rows := ws.dbTreeRows()
	persistScroll(ws.db.treeScroll, &ws.db.treeTop)
	persistScrollLeft(ws.db.treeScroll, &ws.db.treeLeft)
	list := elements.NewDiv().ID(elements.ButtonID("db-tree")).Flex().FlexCol().Flex1().MinH_0().
		OverflowYScroll().OverflowXScroll().TrackScroll(ws.db.treeScroll).
		Px(ui.DefPx(4)).Py(ui.DefPx(4)).
		OnScroll(func(ev platform.ScrollEvent, win *gpui.Window) {
			delta := ev.Delta.PixelDelta(geometry.Px(20))
			dy, dx := delta.Y.AsF32(), delta.X.AsF32()
			if ev.Modifiers.Shift && dx == 0 {
				dx, dy = dy, 0 // shift+wheel pans horizontally
			}
			if dx != 0 {
				ws.db.treeLeft = max(0, ws.db.treeLeft-dx)
				ws.db.treeScroll.ScrollLeftBy(-dx)
			}
			if dy == 0 {
				return
			}
			ws.db.treeTop = max(0, ws.db.treeTop-dy)
			ws.db.treeScroll.ScrollTopBy(-dy)
			win.Refresh()
		})
	if len(rows) == 0 {
		empty := elements.NewDiv().Flex().FlexCol().ItemsCenter().Gap(ui.DefPx(8)).Px(ui.DefPx(8)).Py(ui.DefPx(28))
		empty = empty.Child(elements.NewText("No data sources").WithTextColor(t.Dim))
		links := elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(8))
		links = links.Child(dbTextLink("db-empty-new", "New Data Source...", t, func(pos geometry.Point[geometry.Pixels]) {
			openContext(dbNewDataSourceMenu(ws, update, w), pos)
		}))
		links = links.Child(dbTextLink("db-empty-folder", "New Folder...", t, func(pos geometry.Point[geometry.Pixels]) {
			update(func(s *Workspace) { s.promptNewDBFolder(update, w) })
		}))
		list = list.Child(empty.Child(links))
	}
	contentW := float32(0)
	for _, row := range rows {
		if tot := float32(row.depth*14) + dbTreeRowW(ws, row); tot > contentW {
			contentW = tot
		}
	}
	for _, row := range rows {
		list = list.Child(dbTreeRowEl(ws, row, contentW, t, update, w, openContext))
	}
	col = col.Child(list)
	if bar := hScrollBar("db-tree-hscroll", t, ws.db.treeScroll, &ws.db.treeLeft); bar != nil {
		col = col.Child(bar)
	}
	return col
}


func dbTextLink(id, label string, t ui.Theme, open func(pos geometry.Point[geometry.Pixels])) *elements.Div {
	return elements.NewDiv().ID(elements.ButtonID(id)).Flex().ItemsCenter().H(ui.Px(24)).Px(ui.DefPx(8)).
		Rounded(ui.AbsPx(4)).CursorPointer().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
		Child(elements.NewText(label).WithTextColor(t.Text)).
		OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
			open(ev.Down.Position)
			win.Refresh()
		})
}

// promptNewDBFolder asks for a folder (profile group) name and creates
// it (empty folders persist so the tree shows them).
func (ws *Workspace) promptNewDBFolder(update updateFn, w *gpui.Window) {
	ws.OpenPrompt("New Folder", "", "Create", func(ws *Workspace, text string) error {
		name := strings.TrimSpace(text)
		if name == "" {
			return fmt.Errorf("name is required")
		}
		for _, f := range ws.db.folders {
			if f == name {
				ws.db.expanded["g:"+name] = true
				return nil
			}
		}
		ws.db.folders = append(ws.db.folders, name)
		ws.db.expanded["g:"+name] = true
		ws.saveDBFolders()
		return nil
	})
}

// dbNewDataSourceMenu is the "+" menu of the Database panel, shaped
// after IntelliJ's: consoles, then every engine, then file/URL/
// clipboard import and folder creation.
// dbEngineMenuIcon maps an engine id to a menu glyph + brand tint.
func dbEngineMenuIcon(id string) (string, string) {
	switch id {
	case "postgres":
		return "database", "#5B8DB8"
	case "mysql":
		return "database", "#E48C2A"
	case "sqlite":
		return "database", "#7C8DA6"
	case "mssql":
		return "database", "#C5504B"
	case "clickhouse":
		return "zap", "#FFCC00"
	case "duckdb":
		return "database", "#FFD43B"
	case "mongo":
		return "database", "#4FAE62"
	case "redis":
		return "zap", "#E8564A"
	case "cassandra":
		return "database", "#5B8DB8"
	case "elastic", "opensearch":
		return "search", "#E8B90B"
	default:
		return "database", ""
	}
}

func dbNewDataSourceMenu(ws *Workspace, update updateFn, w *gpui.Window) []ui.MenuItem {
	act := func(f func(*Workspace)) func() { return func() { update(f) } }
	openConsoleFor := func(s *Workspace) {
		s.ensureDBProfiles()
		var target *database.Profile
		if s.db.hasSel && s.db.sel.profileID != "" {
			if p, ok := s.dbProfile(s.db.sel.profileID); ok {
				pp := p
				target = &pp
			}
		}
		if target == nil {
			for i := range s.db.profiles {
				if s.dbSession(s.db.profiles[i].ID) != nil {
					target = &s.db.profiles[i]
					break
				}
			}
		}
		if target == nil && len(s.db.profiles) > 0 {
			target = &s.db.profiles[0]
		}
		if target == nil {
			s.dbConnect = newDBConnectState(s, nil)
			return
		}
		if s.dbSession(target.ID) == nil {
			s.connectDBProfileAsync(*target, update, w)
			s.db.status = "Connecting… open the console once connected"
			return
		}
		s.openDBConsole(*target, s.dbDefaultSchema(*target))
	}
	var engineItems []ui.MenuItem
	for _, def := range database.Engines() {
		def := def
		icon, color := dbEngineMenuIcon(def.ID)
		engineItems = append(engineItems, ui.MenuItem{Label: def.Name, Icon: icon, IconColor: color, Action: act(func(s *Workspace) {
			st := newDBConnectState(s, nil)
			st.applyEngine(def.ID)
			s.dbConnect = st
		})})
	}
	items := []ui.MenuItem{
		{Label: "Query Console", Icon: "terminal", Action: act(openConsoleFor)},
		{Label: "Query Workspace", Icon: "table", Action: act(openConsoleFor)},
		{Separator: true},
		{Label: "Data Source", Icon: "database", Sub: engineItems},
		{Separator: true},
	}
	items = append(items,
		ui.MenuItem{Label: "Data Source from File…", Icon: "folder", Action: func() {
			if ws.promptPath != nil {
				if path, ok := ws.promptPath(platform.FileDialogOptions{Files: true, Prompt: "Select database file"}); ok && path != "" {
					ws.applyMutation(func(s *Workspace) {
						st := newDBConnectState(s, nil)
						st.applyEngine("sqlite")
						if in := st.values["path"]; in != nil {
							in.Set(path)
						}
						s.dbConnect = st
					})
				}
				return
			}
			update(func(s *Workspace) {
				s.OpenPrompt("Database file path", "", "Open", func(ws *Workspace, text string) error {
					st := newDBConnectState(ws, nil)
					st.applyEngine("sqlite")
					if in := st.values["path"]; in != nil {
						in.Set(strings.TrimSpace(text))
					}
					ws.dbConnect = st
					return nil
				})
			})
		}},
		ui.MenuItem{Label: "Data Source from URL…", Icon: "link", Action: act(func(s *Workspace) {
			s.OpenPrompt("Connection URL", "", "Open", func(ws *Workspace, text string) error {
				st := newDBConnectState(ws, nil)
				if err := st.fillFromURL(strings.TrimSpace(text)); err != nil {
					return err
				}
				ws.dbConnect = st
				return nil
			})
		})},
		ui.MenuItem{Label: "Import from Clipboard", Icon: "clipboard", Action: func() {
			if w == nil || w.PlatformWindow() == nil {
				return
			}
			item, ok := w.PlatformWindow().ReadClipboard()
			if !ok || strings.TrimSpace(item.Text) == "" {
				return
			}
			text := item.Text
			ws.applyMutation(func(s *Workspace) {
				if err := s.importConnectionFromText(text); err != nil {
					s.SetPromptError(err.Error())
				}
			})
		}},
		ui.MenuItem{Label: "Folder…", Icon: "folder-plus", Action: act(func(s *Workspace) { s.promptNewDBFolder(update, w) })},
	)
	return items
}

// importConnectionFromText imports a data source from clipboard text:
// a connection URL (opens the dialog pre-filled) or exported profile
// JSON ({profiles:[...]} or a single profile object).
func (ws *Workspace) importConnectionFromText(text string) error {
	trimmed := strings.TrimSpace(text)
	if strings.Contains(trimmed, "://") {
		st := newDBConnectState(ws, nil)
		if err := st.fillFromURL(trimmed); err != nil {
			return err
		}
		ws.dbConnect = st
		return nil
	}
	var imported []database.Profile
	var file struct {
		Profiles []database.Profile `json:"profiles"`
	}
	if err := json.Unmarshal([]byte(trimmed), &file); err == nil && len(file.Profiles) > 0 {
		imported = file.Profiles
	} else {
		var single database.Profile
		if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
			return fmt.Errorf("clipboard does not contain a URL or profile JSON")
		}
		imported = []database.Profile{single}
	}
	ws.ensureDBProfiles()
	for _, p := range imported {
		if p.Engine == "" {
			continue
		}
		if _, exists := ws.dbProfile(p.ID); p.ID == "" || exists {
			p.ID = newDBProfileID()
		}
		ws.db.profiles = append(ws.db.profiles, p.Redacted())
	}
	if err := ws.saveDBProfiles(); err != nil {
		return err
	}
	ws.db.status = fmt.Sprintf("Imported %d data source(s)", len(imported))
	return nil
}
