package workspace

import (
	"fmt"
	"strings"

	"github.com/FlameInTheDark/flint/internal/apiclient"
	"github.com/FlameInTheDark/flint/internal/ui"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/style"
)

// apiRequestByPath finds a loaded request by its .api/.bru file path.
func (ws *Workspace) apiRequestByPath(path string) *apiclient.Request {
	c := ws.api.collection
	if c == nil {
		return nil
	}
	var found *apiclient.Request
	var walk func(items []apiclient.Item)
	walk = func(items []apiclient.Item) {
		for _, it := range items {
			if found != nil {
				return
			}
			if it.Request != nil && sameFilePath(it.Request.FilePath, path) {
				found = it.Request
			} else if it.Folder != nil {
				walk(it.Folder.Items)
			}
		}
	}
	walk(c.Items)
	return found
}

func renderAPIExplorerTab(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) *elements.Div {
	ws.ensureAPIState()
	ws.ensureAPIAutoCollection()
	openBtn := dbIconBtn("api-open-collection", "folder", "Open collection folder", t, func(win *gpui.Window) {
		ws.pickAPICollection(update, win)
	})
	newBtn := dbIconBtn("api-new-collection", "plus", "New collection", t, func(win *gpui.Window) {
		ws.promptNewAPICollection(update, win)
	})

	panel := elements.NewDiv().Flex().FlexCol().FlexBasis(ui.Px(0)).FlexGrow(1).MinH_0().MinW_0().
		BgColor(t.EditorBg)
	panel = panel.Child(dbPanelHeader(t, "API Client", openBtn, newBtn))

	// Environment row (full width — wide enough down here).
	envName := "Local"
	if env := ws.selectedAPIEnv(); env != nil {
		envName = env.Name
	} else if ws.api.envName != "" {
		envName = ws.api.envName
	}
	envRow := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(32)).Gap(ui.DefPx(6)).Px(ui.DefPx(8)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1).
		Child(ui.ToolbarIcon("globe", t.Sky)).
		Child(elements.NewText("Environment:").WithTextColor(t.Dim)).
		Child(elements.NewDiv().ID(elements.ButtonID("api-env-cycle")).Flex().ItemsCenter().Gap(ui.DefPx(4)).H(ui.Px(22)).Px(ui.DefPx(8)).
			Rounded(ui.AbsPx(4)).BgColor(t.Surface1).CursorPointer().TooltipBuilder(ui.Tooltip("Switch environment")).
			Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
			Child(elements.NewText(envName).WithTextColor(t.Text)).
			Child(ui.ChevronIcon(t.Dim, true)).
			OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
				update(func(s *Workspace) { s.cycleAPIEnv() })
				win.Refresh()
			})).
		Child(elements.NewDiv().FlexGrow(1)).
		Child(dbIconBtn("api-env-edit", "settings", "Edit environment variables", t, func(win *gpui.Window) {
			update(func(s *Workspace) { s.openEnvEditor() })
			win.Refresh()
		}))
	panel = panel.Child(envRow)

	body := elements.NewDiv().Flex().FlexRow().Flex1().MinH_0().MinW_0()
	treeW := bottomTreeWidth(ws, ws.api.treeWidth)
	treeSection := elements.NewDiv().Flex().FlexCol().FlexShrink(0).MinH_0().Relative().
		W(ui.Px(treeW)).BorderR_1().BorderColor(t.Surface1).BgColor(t.EditorBg)
	treeSection = treeSection.Child(renderAPITree(ws, t, update, w, openContext))
	treeSection = treeSection.Child(bottomTreeGrip("api-bottom-tree-resize", t, &ws.gripDrag, ws.paneLeft(), func(s *Workspace, width float32) {
		s.api.treeWidth = width
	}, update))
	body = body.Child(treeSection)
	detailScroll := elements.NewDiv().ID(elements.ButtonID("api-detail-scroll")).Flex().FlexCol().
		FlexBasis(ui.Px(0)).FlexGrow(1).MinH_0().MinW_0().OverflowYScroll().OverflowXScroll()
	body = body.Child(detailScroll.Child(renderAPIDetail(ws, t, update, w)))
	panel = panel.Child(body)

	if ws.api.status != "" {
		panel = panel.Child(elements.NewDiv().FlexShrink(0).Px(ui.DefPx(8)).Py(ui.DefPx(4)).
			BorderT_1().BorderColor(t.Surface1).
			Child(elements.NewText(ws.api.status).WithTextColor(t.Dim)))
	}
	if ws.api.running != "" {
		panel = panel.Child(elements.NewDiv().FlexShrink(0).Px(ui.DefPx(8)).Py(ui.DefPx(4)).
			Child(elements.NewText(ws.api.running).WithTextColor(t.Accent)))
	}
	return panel
}

// apiEmptyCollectionState is the centered no-collection empty state:
// an icon well, two lines of copy, and stacked call-to-action rows
// (Open / New / Import) sized to their labels — no clipped links.
func apiEmptyCollectionState(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) gpui.Element {
	cta := func(id, icon, label string, accent bool, onClick func(gpui.ClickEvent, *gpui.Window)) gpui.Element {
		bg := t.Surface1
		fg := t.Text
		if accent {
			bg = t.Accent
		}
		b := elements.NewDiv().ID(elements.ButtonID(id)).Flex().ItemsCenter().Gap(ui.DefPx(8)).
			H(ui.Px(34)).Px(ui.DefPx(14)).Rounded(ui.AbsPx(5)).BgColor(bg).CursorPointer().FlexShrink(0).WhitespaceNowrap().
			Child(ui.Icon(icon, fg, 16)).
			Child(elements.NewText(label).WithTextColor(fg)).
			OnClick(onClick)
		if !accent {
			b = b.Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) })
		}
		return b
	}
	center := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().ItemsCenter().JustifyCenter().
		Px(ui.DefPx(16)).Py(ui.DefPx(16)).Gap(ui.DefPx(7))
	well := elements.NewDiv().Flex().ItemsCenter().JustifyCenter().W(ui.Px(56)).H(ui.Px(56)).
		Rounded(ui.AbsPx(12)).BgColor(t.Surface1).
		Child(ui.Icon("folder-open", t.Dim, 28))
	center = center.Child(well)
	center = center.Child(elements.NewDiv().FlexShrink(0).Pt(ui.DefPx(6)).TextSize(ui.AbsPx(14)).
		Child(elements.NewText("No collection open.").WithTextColor(t.Text)))
	center = center.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().
		Child(elements.NewText("Collections keep requests as .api").WithTextColor(t.Dim)))
	center = center.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().
		Child(elements.NewText("files in a folder on disk.").WithTextColor(t.Dim)))
	actions := elements.NewDiv().Flex().FlexCol().ItemsCenter().Gap(ui.DefPx(8)).Pt(ui.DefPx(12))
	actions = actions.
		Child(cta("api-empty-open", "folder-open", "Open Collection…", true, func(_ gpui.ClickEvent, win *gpui.Window) {
			ws.pickAPICollection(update, win)
		})).
		Child(cta("api-empty-new", "plus", "New Collection…", false, func(_ gpui.ClickEvent, win *gpui.Window) {
			ws.promptNewAPICollection(update, win)
		})).
		Child(cta("api-empty-import", "upload", "Import Postman / OpenAPI…", false, func(ev gpui.ClickEvent, win *gpui.Window) {
			openContext(apiImportMenu(ws, update, win), ev.Down.Position)
			win.Refresh()
		}))
	center = center.Child(actions)
	return center
}

func renderAPITree(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().Relative()
	if ws.api.collection == nil {
		// Centered empty state: no tree actions make sense until a
		// collection exists, so the whole section is one clear fork.
		col = col.Child(apiEmptyCollectionState(ws, t, update, w, openContext))
		return col
	}
	// Creation toolbar: one primary action (always visible, creating in
	// the selected folder) plus icon-only secondary actions — folder,
	// import, run — with tooltips carrying the labels.
	newReq := elements.NewDiv().ID(elements.ButtonID("api-new-request")).Flex().ItemsCenter().JustifyCenter().Gap(ui.DefPx(6)).
		H(ui.Px(32)).Flex1().MinW_0().Rounded(ui.AbsPx(5)).BgColor(t.Accent).CursorPointer().TooltipBuilder(ui.Tooltip("New Request")).
		Child(ui.ToolbarIcon("plus", t.Text)).
		Child(elements.NewText("New Request").WithTextColor(t.Text)).
		OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) { s.promptNewAPIRequest(s.api.selectedFolder, update, win) })
			win.Refresh()
		})
	toolbar := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(6)).Px(ui.DefPx(8)).Pt(ui.DefPx(8))
	toolbar = toolbar.Child(newReq).
		Child(apiIconBtn("api-new-folder", "folder-plus", "New Folder", t, func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) { s.promptNewAPIFolder(s.api.selectedFolder, update, win) })
			win.Refresh()
		})).
		Child(apiIconBtn("api-import-btn", "upload", "Import…", t, func(ev gpui.ClickEvent, win *gpui.Window) {
			openContext(apiImportMenu(ws, update, win), ev.Down.Position)
			win.Refresh()
		})).
		Child(apiIconBtn("api-run-btn", "run", "Run All Requests", t, func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) { s.runAPICollection(update, win) })
			win.Refresh()
		}))
	col = col.Child(toolbar)
	col = col.Child(elements.NewDiv().Flex().ItemsCenter().H(ui.Px(30)).FlexShrink(0).Px(ui.DefPx(8)).Gap(ui.DefPx(6)).
		Child(ui.ToolbarIcon("search", t.Dim)).
		Child(ui.RenderInput(ui.InputConfig{
			ID: "api-filter", State: &ws.api.filterInput, Theme: t, Placeholder: "Filter requests",
			Focus: ws.api.filterFocus,
			Update: func(f func(*ui.InputState)) {
				update(func(s *Workspace) { f(&s.api.filterInput) })
			},
		})))
	rows := ws.apiTreeRows()
	c := ws.api.collection
	reqCount := len(apiclient.CollectRequests(c.Items))
	countLabel := fmt.Sprintf("%d requests", reqCount)
	if reqCount == 1 {
		countLabel = "1 request"
	}
	rootHead := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(6)).H(ui.Px(28)).Px(ui.DefPx(8)).
		Child(ui.FolderIcon(t.Yellow, true)).
		Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(elements.NewText(c.Name).WithTextColor(t.Text))).
		Child(elements.NewDiv().FlexGrow(1)).
		Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().TextSize(ui.AbsPx(11)).Child(elements.NewText(countLabel).WithTextColor(t.Dim)))
	col = col.Child(rootHead)
	persistScroll(ws.api.treeScroll, &ws.api.treeTop)
	persistScrollLeft(ws.api.treeScroll, &ws.api.treeLeft)
	list := elements.NewDiv().ID(elements.ButtonID("api-tree")).Flex().FlexCol().Flex1().MinH_0().
		OverflowYScroll().OverflowXScroll().TrackScroll(ws.api.treeScroll).
		Px(ui.DefPx(4)).Py(ui.DefPx(4)).
		OnScroll(func(ev platform.ScrollEvent, win *gpui.Window) {
			delta := ev.Delta.PixelDelta(geometry.Px(20))
			dy, dx := delta.Y.AsF32(), delta.X.AsF32()
			if ev.Modifiers.Shift && dx == 0 {
				dx, dy = dy, 0 // shift+wheel pans horizontally
			}
			if dx != 0 {
				ws.api.treeLeft = max(0, ws.api.treeLeft-dx)
				ws.api.treeScroll.ScrollLeftBy(-dx)
			}
			if dy == 0 {
				return
			}
			ws.api.treeTop = max(0, ws.api.treeTop-dy)
			ws.api.treeScroll.ScrollTopBy(-dy)
			win.Refresh()
		})
	if len(rows) == 0 {
		list = list.Child(elements.NewDiv().Px(ui.DefPx(8)).
			Child(elements.NewText("Empty collection — add a request with + on a folder.").WithTextColor(t.Dim)))
	}
	for _, row := range rows {
		list = list.Child(apiTreeRowEl(ws, row, t, update, w, openContext))
	}
	col = col.Child(list)
	if bar := hScrollBar("api-tree-hscroll", t, ws.api.treeScroll, &ws.api.treeLeft); bar != nil {
		col = col.Child(bar)
	}
	return col
}

// apiSmallBtn is a compact icon+label button for the API explorer
// and detail panes (the old full-width text buttons read as clutter).
func apiSmallBtn(id, icon, label string, t ui.Theme, accent bool, fn func(*gpui.Window)) gpui.Element {
	bg := t.Surface1
	fg := t.Text
	if accent {
		bg = t.Accent
	}
	b := elements.NewDiv().ID(elements.ButtonID(id)).Flex().ItemsCenter().JustifyCenter().Gap(ui.DefPx(6)).
		H(ui.Px(26)).Px(ui.DefPx(10)).Rounded(ui.AbsPx(4)).BgColor(bg).CursorPointer().FlexShrink(0).WhitespaceNowrap().
		Child(ui.ToolbarIcon(icon, fg)).
		Child(elements.NewText(label).WithTextColor(fg)).
		OnClick(func(_ gpui.ClickEvent, win *gpui.Window) { fn(win) })
	if !accent {
		b = b.Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) })
	}
	return b
}

// apiIconBtn is a square icon-only toolbar button for the API explorer:
// the label lives in the tooltip (the debugger toolbar pattern).
func apiIconBtn(id, icon, tip string, t ui.Theme, fn func(gpui.ClickEvent, *gpui.Window)) gpui.Element {
	return elements.NewDiv().ID(elements.ButtonID(id)).Flex().ItemsCenter().JustifyCenter().
		W(ui.Px(32)).H(ui.Px(32)).FlexShrink(0).Rounded(ui.AbsPx(5)).CursorPointer().
		TooltipBuilder(ui.Tooltip(tip)).
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
		Child(ui.ToolbarIcon(icon, t.Text)).
		OnClick(func(ev gpui.ClickEvent, win *gpui.Window) { fn(ev, win) })
}

func apiDetailTitle(text string, t ui.Theme) gpui.Element {
	return elements.NewDiv().FlexShrink(0).WhitespaceNowrap().OverflowHidden().TextSize(ui.AbsPx(15)).
		Child(elements.NewText(text).WithTextColor(t.Text))
}

func renderAPIDetail(ws *Workspace, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	box := elements.NewDiv().Flex().FlexCol().FlexShrink(0).MinW_0().BgColor(t.EditorBg).Px(ui.DefPx(12)).Py(ui.DefPx(10))
	req := ws.apiRequestByPath(ws.api.selected)
	actBtn := func(id, icon, label string, accent bool, fn func(*Workspace)) gpui.Element {
		return apiSmallBtn(id, icon, label, t, accent, func(win *gpui.Window) {
			update(fn)
			win.Refresh()
		})
	}
	dimLine := func(text string) gpui.Element {
		return elements.NewDiv().FlexShrink(0).WhitespaceNowrap().OverflowHidden().Py(ui.DefPx(1)).
			Child(elements.NewText(text).WithTextColor(t.Dim))
	}
	if req == nil && ws.api.selectedFolder != "" {
		if folder := ws.apiFolderByPath(ws.api.selectedFolder); folder != nil {
			box = box.Child(apiDetailTitle(folder.Name, t))
			box = box.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().OverflowHidden().Py(ui.DefPx(2)).
				Child(ui.MonoText(folder.DirPath, t.Dim)))
			fpath := folder.DirPath
			row := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).FlexWrap().Gap(ui.DefPx(6)).Py(ui.DefPx(6)).
				Child(actBtn("api-folder-new-request", "plus", "New Request Here", true, func(s *Workspace) {
					s.promptNewAPIRequest(fpath, update, w)
				})).
				Child(actBtn("api-folder-run", "run", "Run Folder", false, func(s *Workspace) {
					reqs := apiclient.CollectRequests(folder.Items)
					s.api.running = fmt.Sprintf("Running %d requests…", len(reqs))
					go s.runAPIRequests(reqs, update, w)
				}))
			box = box.Child(row)
		}
	} else if req != nil {
		box = box.Child(apiDetailTitle(req.Name, t))
		method := strings.ToUpper(req.Method)
		if method == "" {
			method = "GET"
		}
		urlRow := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(8)).Py(ui.DefPx(3)).
			Child(elements.NewDiv().W(ui.Px(52)).FlexShrink(0).Child(ui.MonoText(padMethod(method), methodColor(method, t)))).
			Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().
				TooltipBuilder(ui.Tooltip(req.URL)).
				Child(ui.MonoText(req.URL, t.Dim)))
		box = box.Child(urlRow)
		authType := "none"
		if req.Auth != nil && req.Auth.Type != "" {
			authType = string(req.Auth.Type)
		}
		box = box.Child(dimLine(fmt.Sprintf("Params %d · Headers %d · Body %s · Auth %s", len(req.Params), len(req.Headers), stringOr(string(req.Body.Kind), "none"), authType)))
		if req.FilePath != "" {
			box = box.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().OverflowHidden().
				Child(ui.MonoText(req.FilePath, t.Overlay)))
		}
		if first := firstLineOf(req.Docs); first != "" {
			box = box.Child(dimLine(first))
		}
		path := req.FilePath
		row := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).FlexWrap().Gap(ui.DefPx(6)).Py(ui.DefPx(6)).
			Child(actBtn("api-detail-open", "filecode", "Open in Tab", true, func(s *Workspace) { s.openAPIFile(path) })).
			Child(actBtn("api-detail-send", "send", "Send", false, func(s *Workspace) {
				s.openAPIFile(path)
				if b := s.Buf(); b != nil {
					s.sendAPITab(b, update, w)
				}
			})).
			Child(actBtn("api-detail-curl", "copy", "Copy as cURL", false, func(s *Workspace) {
				if out, err := apiclient.ToCurl(req, s.apiScopes(s.apiTabFor(s.Buf()))); err == nil {
					s.copyText(out)
				}
			}))
		box = box.Child(row)
	} else if ws.api.collection == nil {
		box = box.Child(apiDetailTitle("No collection open", t))
		box = box.Child(dimLine("Open or create a collection to"))
		box = box.Child(dimLine("browse and run its requests."))
	} else {
		box = box.Child(apiDetailTitle("No request selected", t))
		box = box.Child(dimLine("Select a request to see its summary."))
		c := ws.api.collection
		box = box.Child(dimLine(fmt.Sprintf("%s · %s", c.Name, c.Root)))
		if env := ws.selectedAPIEnv(); env != nil {
			box = box.Child(dimLine("Environment: " + env.Name))
		}
	}
	// History (always visible in the detail pane): method chip,
	// URL, duration and a status pill per send. Rows with a
	// surviving request file open it on click.
	if len(ws.api.history) > 0 {
		histBox := elements.NewDiv().Flex().FlexCol().FlexShrink(0).BorderT_1().BorderColor(t.Surface1).Mt(ui.Px(8)).Pt(ui.DefPx(8))
		head := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(6)).Pb(ui.DefPx(4)).
			Child(ui.ToolbarIcon("history", t.Dim)).
			Child(elements.NewText("History").WithTextColor(t.Dim)).
			Child(elements.NewText(fmt.Sprintf("· %d", len(ws.api.history))).WithTextColor(t.Overlay))
		histBox = histBox.Child(head)
		shown := ws.api.history
		extra := 0
		if len(shown) > 100 {
			extra = len(shown) - 100
			shown = shown[:100]
		}
		for i, e := range shown {
			m := strings.ToUpper(e.Method)
			if m == "" {
				m = "GET"
			}
			row := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("api-history-%d", i))).Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(8)).
				H(ui.Px(24)).Px(ui.DefPx(6)).Rounded(ui.AbsPx(4)).CursorPointer().WhitespaceNowrap().
				Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
				Child(elements.NewDiv().W(ui.Px(52)).FlexShrink(0).Child(ui.MonoText(padMethod(m), methodColor(m, t)))).
				Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().
					TooltipBuilder(ui.Tooltip(e.URL)).
					Child(ui.MonoText(shortURL(e.URL), t.Text)))
			if e.DurationMs > 0 {
				dur := fmt.Sprintf("%dms", e.DurationMs)
				if e.DurationMs >= 1000 {
					dur = fmt.Sprintf("%.1fs", float64(e.DurationMs)/1000)
				}
				row = row.Child(elements.NewDiv().FlexShrink(0).Child(elements.NewText(dur).WithTextColor(t.Overlay)))
			}
			var pill gpui.Element
			if e.Error != "" {
				pill = elements.NewDiv().FlexShrink(0).Flex().ItemsCenter().H(ui.Px(18)).Px(ui.DefPx(7)).Rounded(ui.AbsPx(9)).BgColor(t.Red).
					Child(elements.NewText("ERR").WithTextColor(t.Text))
			} else {
				pill = elements.NewDiv().FlexShrink(0).Flex().ItemsCenter().H(ui.Px(18)).Px(ui.DefPx(7)).Rounded(ui.AbsPx(9)).BgColor(statusColor(e.StatusCode, t)).
					Child(elements.NewText(fmt.Sprintf("%d", e.StatusCode)).WithTextColor(t.Text))
			}
			row = row.Child(pill)
			if e.Request != nil && e.Request.FilePath != "" {
				path := e.Request.FilePath
				row = row.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
					update(func(s *Workspace) { s.openAPIFile(path) })
					win.Refresh()
					win.Focus(ws.FocusEditor)
				})
			}
			histBox = histBox.Child(row)
		}
		if extra > 0 {
			histBox = histBox.Child(dimLine(fmt.Sprintf("+%d earlier sends", extra)))
		}
		box = box.Child(histBox)
	}
	return box
}

func stringOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// apiFolderByPath finds a loaded folder by its directory path.
func (ws *Workspace) apiFolderByPath(dir string) *apiclient.Folder {
	c := ws.api.collection
	if c == nil {
		return nil
	}
	var found *apiclient.Folder
	var walk func(items []apiclient.Item)
	walk = func(items []apiclient.Item) {
		for _, it := range items {
			if found != nil {
				return
			}
			if it.Folder != nil {
				if it.Folder.DirPath == dir {
					found = it.Folder
					return
				}
				walk(it.Folder.Items)
			}
		}
	}
	walk(c.Items)
	return found
}
