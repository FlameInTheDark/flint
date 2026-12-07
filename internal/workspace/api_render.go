package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/apiclient"
	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/ui"
	gc "github.com/FlameInTheDark/go-gpui/color"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/style"
)

// ---------- collections panel ----------

func shortURL(u string) string {
	u = strings.TrimPrefix(u, "http://")
	u = strings.TrimPrefix(u, "https://")
	if len(u) > 44 {
		u = u[:44] + "…"
	}
	return u
}

func (ws *Workspace) cycleAPIEnv() {
	c := ws.api.collection
	var names []string
	names = append(names, "Local")
	if c != nil {
		for _, e := range c.Environments {
			if e.Name != "Local" {
				names = append(names, e.Name)
			}
		}
	}
	cur := ws.api.envName
	idx := 0
	for i, n := range names {
		if n == cur {
			idx = i
		}
	}
	ws.api.envName = names[(idx+1)%len(names)]
}

type apiTreeRow struct {
	label    string
	depth    int
	isFolder bool
	path     string // folder dir or request file
	key      string // expanded-map key (name path)
	req      *apiclient.Request
	folder   *apiclient.Folder
	expanded bool
}

func (ws *Workspace) apiTreeRows() []apiTreeRow {
	c := ws.api.collection
	if c == nil {
		return nil
	}
	filter := strings.ToLower(strings.TrimSpace(ws.api.filterInput.String()))
	var rows []apiTreeRow
	var walk func(items []apiclient.Item, depth int, prefix string)
	walk = func(items []apiclient.Item, depth int, prefix string) {
		for _, it := range items {
			if it.Folder != nil {
				f := it.Folder
				key := prefix + f.Name
				exp := ws.api.expanded[key]
				rows = append(rows, apiTreeRow{label: f.Name, depth: depth, isFolder: true, path: f.DirPath, key: key, folder: f, expanded: exp})
				if exp {
					walk(f.Items, depth+1, key+"/")
				}
				continue
			}
			if it.Request != nil {
				if filter != "" && !strings.Contains(strings.ToLower(it.Request.Name+" "+it.Request.URL), filter) && depth > 0 {
					// Keep folders visible only when expanded; requests
					// filter by name/url.
					continue
				}
				rows = append(rows, apiTreeRow{label: it.Request.Name, depth: depth, path: it.Request.FilePath, req: it.Request})
			}
		}
	}
	walk(c.Items, 0, "")
	return rows
}

func apiTreeRowEl(ws *Workspace, row apiTreeRow, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) *elements.Div {
	// Natural content width (like the DB tree): rows never shrink and
	// the tree pans horizontally for long names — but at least the
	// viewport width, so the selection highlight spans the full row
	// like a native tree instead of a content-sized pill.
	advance := ws.CharAdvance
	if advance <= 0 {
		advance = 7.5
	}
	rowW := float32(row.depth*14+16+12) + float32(len([]rune(row.label)))*advance
	if row.isFolder {
		rowW += 21 // folder icon + gap
	} else {
		rowW += 45 // method badge + gap
	}
	if minW := bottomTreeWidth(ws, ws.api.treeWidth) - 16; rowW < minW {
		rowW = minW
	}
	el := elements.NewDiv().ID(elements.ButtonID("apirow-" + row.path)).W(ui.Px(rowW)).
		Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(5)).
		H(ui.Px(26)).Px(ui.DefPx(6)).
		Rounded(ui.AbsPx(4)).CursorPointer().WhitespaceNowrap().OverflowHidden().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) })
	if !row.isFolder && ws.api.selected == row.path {
		el = el.BgColor(*t.SelectionBackground())
	}
	if row.isFolder && ws.api.selectedFolder == row.path {
		el = el.BgColor(t.Surface1)
	}
	// Indent guides: one hairline slot per ancestor depth.
	for d := 0; d < row.depth; d++ {
		el = el.Child(elements.NewDiv().W(ui.Px(14)).FlexShrink(0).Flex().JustifyCenter().
			Child(elements.NewDiv().W(ui.Px(1)).H(ui.Px(26)).BgColor(t.Surface1)))
	}
	if row.isFolder {
		el = el.Child(elements.NewDiv().Flex().ItemsCenter().JustifyCenter().W(ui.Px(16)).FlexShrink(0).
			Child(ui.ChevronIcon(t.Dim, row.expanded))).
			Child(ui.FolderIcon(t.Yellow, row.expanded)).
			Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(elements.NewText(row.label).WithTextColor(t.Text)))
	} else {
		el = el.Child(elements.NewDiv().W(ui.Px(16)).FlexShrink(0))
		m := strings.ToUpper(row.req.Method)
		if m == "" {
			m = "GET"
		}
		mc := methodColor(m, t)
		el = el.Child(elements.NewDiv().Flex().ItemsCenter().JustifyCenter().W(ui.Px(40)).H(ui.Px(16)).FlexShrink(0).
			Rounded(ui.AbsPx(3)).BgColor(mc.Alpha(0.16)).
			Child(elements.NewDiv().FlexShrink(0).TextSize(ui.AbsPx(10)).Child(ui.MonoText(m, mc)))).
			Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(elements.NewText(row.label).WithTextColor(t.Text)))
	}
	el = el.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
		update(func(s *Workspace) {
			if row.isFolder {
				s.api.expanded[row.key] = !s.api.expanded[row.key]
				s.api.selectedFolder = row.path
			} else {
				s.api.selected = row.path
				s.api.selectedFolder = filepath.Dir(row.path)
				s.openAPIFile(row.path)
			}
		})
		win.Refresh()
		if !row.isFolder {
			win.Focus(ws.FocusEditor)
		}
	})
	el = el.OnRightDown(func(ev platform.MouseDownEvent, win *gpui.Window) {
		openContext(apiRowContext(ws, row, update, win), ev.Position)
		win.Refresh()
	})
	return el
}

func padMethod(m string) string {
	for len(m) < 6 {
		m += " "
	}
	return m
}

func apiRowContext(ws *Workspace, row apiTreeRow, update updateFn, w *gpui.Window) []ui.MenuItem {
	act := func(f func(*Workspace)) func() { return func() { update(f) } }
	if row.isFolder {
		dir := row.path
		return []ui.MenuItem{
			{Label: "New Request…", Action: act(func(s *Workspace) { s.promptNewAPIRequest(dir, update, w) })},
			{Label: "New Folder…", Action: act(func(s *Workspace) { s.promptNewAPIFolder(dir, update, w) })},
			{Label: "Run Folder Requests", Action: act(func(s *Workspace) {
				reqs := apiclient.CollectRequests(row.folder.Items)
				s.api.running = fmt.Sprintf("Running %d requests…", len(reqs))
				go s.runAPIRequests(reqs, update, w)
			})},
		}
	}
	path := row.path
	req := row.req
	return []ui.MenuItem{
		{Label: "Open", Action: act(func(s *Workspace) { s.openAPIFile(path) })},
		{Label: "Send", Action: act(func(s *Workspace) {
			s.openAPIFile(path)
			if b := s.Buf(); b != nil {
				s.sendAPITab(b, update, w)
			}
		})},
		{Label: "Copy as cURL", Action: act(func(s *Workspace) {
			if out, err := apiclient.ToCurl(req, s.apiScopes(s.apiTabFor(s.Buf()))); err == nil {
				s.copyText(out)
			}
		})},
		{Separator: true},
		{Label: "Rename…", Action: act(func(s *Workspace) { s.promptRenameAPIRequest(path, update, w) })},
		{Label: "Delete", Action: act(func(s *Workspace) {
			s.Confirm(fmt.Sprintf("Delete request %q?", req.Name), func(ws *Workspace) error {
				// Close its tab if open.
				for i, b := range ws.Buffers {
					if sameFilePath(b.Path, path) {
						ws.Active = i
						ws.CloseEditor()
						break
					}
				}
				if err := os.Remove(path); err != nil {
					return err
				}
				ws.reloadAPICollection()
				return nil
			})
		})},
	}
}

func (ws *Workspace) runAPIRequests(reqs []*apiclient.Request, update updateFn, w *gpui.Window) {
	// Runs on the caller goroutine (context menu launches it there);
	// completion marshals through apiScopes/progress in runAPICollection style.
	local := map[string]string{}
	for k, v := range ws.api.localVars {
		local[k] = v
	}
	scopes := ws.apiScopes(nil)
	passed, failed := 0, 0
	var collScripts apiclient.Scripts
	if ws.api.collection != nil {
		collScripts = ws.api.collection.Scripts
	}
	apiclient.RunRequests(context.Background(), reqs, nil, scopes, local, collScripts, func(p apiclient.RunProgress) {
		passed = p.Passed
		failed = p.Failed
	})
	dispatch := ws.dispatch
	apply := func() {
		update(func(s *Workspace) {
			for k, v := range local {
				s.api.localVars[k] = v
			}
			s.saveAPILocal()
			s.api.running = ""
			s.api.status = fmt.Sprintf("Run complete: %d passed, %d failed", passed, failed)
		})
		if w != nil {
			w.Refresh()
		}
	}
	if dispatch != nil {
		dispatch(apply)
	} else {
		apply()
	}
}

// --- collection pick/prompts ---

func (ws *Workspace) pickAPICollection(update updateFn, w *gpui.Window) {
	if ws.promptPaths != nil {
		dirs, ok := ws.promptPaths(platform.FileDialogOptions{Directories: true, Prompt: "Open API Collection"})
		if !ok || len(dirs) == 0 {
			return
		}
		ws.applyMutation(func(s *Workspace) {
			if err := s.loadAPICollection(dirs[0]); err != nil {
				s.SetPromptError(err.Error())
			} else {
				s.api.status = "Collection: " + s.api.collection.Name
			}
			s.selectLeftToolKind("api")
		})
		return
	}
	ws.OpenPrompt("Open API Collection (folder path)", "", "Open", func(ws *Workspace, text string) error {
		return ws.loadAPICollection(text)
	})
}

func (ws *Workspace) selectLeftToolKind(kind string) {
	// Back-compat shim: Database/API explorers open as editor tabs now.
	switch kind {
	case "database":
		ws.openDBExplorerTab()
	case "api":
		ws.openAPIExplorerTab()
	}
}

func (ws *Workspace) promptNewAPICollection(update updateFn, w *gpui.Window) {
	ws.OpenPrompt("New Collection name", "My API", "Create", func(ws *Workspace, text string) error {
		name := strings.TrimSpace(text)
		if name == "" {
			return fmt.Errorf("name is required")
		}
		base := ws.Root
		if base == "" {
			base, _ = os.Getwd()
		}
		root := filepath.Join(base, ".flint", "api", slugForPath(name))
		if err := os.MkdirAll(root, 0o755); err != nil {
			return err
		}
		if err := ws.loadAPICollection(root); err != nil {
			return err
		}
		ws.api.status = "Collection: " + name
		return nil
	})
}

func slugForPath(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case r == ' ' || r == '-' || r == '_':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "collection"
	}
	return out
}

func (ws *Workspace) ensureDefaultAPICollection() string {
	if ws.api.collection != nil {
		return ws.api.collectionRoot
	}
	base := ws.Root
	if base == "" {
		base, _ = os.Getwd()
	}
	root := filepath.Join(base, ".flint", "api", "Default")
	if err := os.MkdirAll(root, 0o755); err == nil {
		_ = ws.loadAPICollection(root)
	}
	return root
}

// createAPIRequest writes a fresh .api request in dir, reloads the
// collection and opens its tab. Caller runs inside an update.
func (ws *Workspace) createAPIRequest(dir, name string) (*apiclient.Request, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", fmt.Errorf("name is required")
	}
	if dir == "" {
		dir = ws.ensureDefaultAPICollection()
	}
	req := &apiclient.Request{Name: name, Method: "GET", URL: "{{baseUrl}}/", Auth: &apiclient.Auth{}}
	path := apiclient.UniqueRequestPath(dir, name)
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		return nil, "", err
	}
	ws.reloadAPICollection()
	ws.openAPIFile(path)
	return req, path, nil
}

func (ws *Workspace) promptNewAPIRequest(dir string, update updateFn, w *gpui.Window) {
	if dir == "" {
		dir = ws.api.selectedFolder
	}
	if dir == "" {
		dir = ws.ensureDefaultAPICollection()
	}
	ws.OpenPrompt("New Request name", "", "Create", func(ws *Workspace, text string) error {
		_, _, err := ws.createAPIRequest(dir, text)
		return err
	})
}

func (ws *Workspace) promptNewAPIFolder(dir string, update updateFn, w *gpui.Window) {
	if dir == "" {
		dir = ws.ensureDefaultAPICollection()
	}
	ws.OpenPrompt("New Folder name", "", "Create", func(ws *Workspace, text string) error {
		name := strings.TrimSpace(text)
		if name == "" {
			return fmt.Errorf("name is required")
		}
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			return err
		}
		ws.reloadAPICollection()
		return nil
	})
}

func (ws *Workspace) promptRenameAPIRequest(path string, update updateFn, w *gpui.Window) {
	base := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".api"), ".bru")
	ws.OpenPrompt("Rename request", base, "Rename", func(ws *Workspace, text string) error {
		name := strings.TrimSpace(text)
		if name == "" {
			return fmt.Errorf("name is required")
		}
		newPath := apiclient.UniqueRequestPath(filepath.Dir(path), name)
		if err := os.Rename(path, newPath); err != nil {
			return err
		}
		// Rewrite meta name inside the file.
		if data, err := os.ReadFile(newPath); err == nil {
			if req, perr := apiclient.ParseBruRequest(string(data)); perr == nil {
				req.Name = name
				_ = apiclient.SaveRequestFile(req, newPath)
			}
		}
		for _, b := range ws.Buffers {
			if sameFilePath(b.Path, path) {
				b.Path = newPath
				b.Name = name
				if st := ws.apiTabFor(b); st != nil {
					st.req.Name = name
					st.req.FilePath = newPath
				}
			}
		}
		ws.reloadAPICollection()
		return nil
	})
}

func apiImportMenu(ws *Workspace, update updateFn, w *gpui.Window) []ui.MenuItem {
	return []ui.MenuItem{
		{Label: "Import Postman Collection…", Action: func() { ws.importAPIFile("postman", update, w) }},
		{Label: "Import OpenAPI Document…", Action: func() { ws.importAPIFile("openapi", update, w) }},
		{Label: "Import cURL…", Action: func() {
			ws.OpenPrompt("Paste cURL command", "curl https://example.com", "Import", func(ws *Workspace, text string) error {
				return ws.importCurlText(text, update, w)
			})
		}},
	}
}

func (ws *Workspace) importAPIFile(kind string, update updateFn, w *gpui.Window) {
	if ws.promptPaths == nil {
		ws.SetPromptError("Native file dialog unavailable on this platform")
		return
	}
	paths, ok := ws.promptPaths(platform.FileDialogOptions{Files: true, Prompt: "Import " + kind})
	if !ok || len(paths) == 0 {
		return
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		ws.SetPromptError(err.Error())
		return
	}
	var c *apiclient.Collection
	switch kind {
	case "postman":
		c, err = apiclient.ImportPostman(data)
	case "openapi":
		c, err = apiclient.ImportOpenAPI(data)
	}
	if err != nil {
		ws.SetPromptError(err.Error())
		return
	}
	ws.applyMutation(func(s *Workspace) {
		base := s.Root
		if base == "" {
			base, _ = os.Getwd()
		}
		dest := filepath.Join(base, ".flint", "api", slugForPath(c.Name))
		if serr := saveCollectionToDisk(c, dest); serr != nil {
			s.SetPromptError(serr.Error())
			return
		}
		if lerr := s.loadAPICollection(dest); lerr != nil {
			s.SetPromptError(lerr.Error())
			return
		}
		s.api.status = "Imported " + c.Name
	})
}

func (ws *Workspace) importCurlText(text string, update updateFn, w *gpui.Window) error {
	req, err := apiclient.ParseCurl(text)
	if err != nil {
		return err
	}
	dir := ws.ensureDefaultAPICollection()
	path := apiclient.UniqueRequestPath(dir, req.Name)
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		return err
	}
	ws.reloadAPICollection()
	ws.openAPIFile(path)
	return nil
}

// ---------- request tab ----------

func renderAPIRequestTab(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window, winW, winH float32, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) gpui.Element {

	sendLabel := "Send"
	if st.running {
		sendLabel = "Sending…"
	}
	var cancelBtn gpui.Element
	if st.running {
		cancelBtn = ui.Button("api-cancel-"+buf.Name, "Cancel", t, false, func(win *gpui.Window) {
			update(func(s *Workspace) {
				if cur := s.apiTabFor(buf); cur != nil && cur.cancel != nil {
					cur.cancel()
				}
			})
		})
	}
	toolbar := elements.NewDiv().Flex().FlexWrap().ItemsCenter().FlexShrink(0).MinH(ui.Px(38)).Gap(ui.DefPx(6)).Px(ui.DefPx(8)).Py(ui.DefPx(4)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1).
		Child(methodSelectButton(ws, buf, st, t, update, w, openContext)).
		Child(elements.NewDiv().Flex1().FlexBasis(ui.Px(180)).MinW_0().Child(ui.RenderInput(ui.InputConfig{
			ID: "api-url-" + buf.Name, State: &st.urlInput, Theme: t, Placeholder: "https://api.example.com/path?x=1", Focus: st.urlFocus,
			Update: func(f func(*ui.InputState)) {
				update(func(s *Workspace) {
					f(&st.urlInput)
					st.markDirty(buf)
				})
			},
			OnEnter: func(win *gpui.Window) { update(func(s *Workspace) { s.sendAPITab(buf, update, win) }) },
		}))).
		Child(ui.Button("api-send-"+buf.Name, sendLabel, t, true, func(win *gpui.Window) {
			update(func(s *Workspace) { s.sendAPITab(buf, update, win) })
			win.Refresh()
		}))
	if cancelBtn != nil {
		toolbar = toolbar.Child(cancelBtn)
	}
	toolbar = toolbar.Child(ui.Button("api-save-"+buf.Name, "Save", t, false, func(win *gpui.Window) {
		update(func(s *Workspace) { s.saveAPITab(buf) })
		win.Refresh()
	}))
	// Environment chip: shows the active env; click cycles it (the
	// scope build at send time reads the current selection).
	envLabel := "Local"
	if env := ws.selectedAPIEnv(); env != nil {
		envLabel = env.Name
	} else if ws.api.envName != "" {
		envLabel = ws.api.envName
	}
	envChip := elements.NewDiv().ID(elements.ButtonID("api-env-chip-" + buf.Name)).
		Flex().ItemsCenter().Gap(ui.DefPx(4)).FlexShrink(0).H(ui.Px(26)).Px(ui.DefPx(8)).
		Rounded(ui.AbsPx(4)).BgColor(t.Surface1).CursorPointer().
		TooltipBuilder(ui.Tooltip("Active environment — click to switch")).
		Child(ui.ToolbarIcon("globe", t.Sky)).
		Child(elements.NewText(envLabel).WithTextColor(t.Text)).
		OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) { s.cycleAPIEnv() })
			win.Refresh()
		})
	toolbar = toolbar.Child(envChip)
	// Response layout toggle: side-by-side ↔ response below.
	// Effective layout: an explicit choice always wins; with none
	// made yet, narrow panes default to stacked (response below)
	// where both halves stay usable at full width.
	paneW := winW - ws.paneLeft() - ws.rightPanelWidth()
	stackedNow := st.respLayout == "stacked" || (st.respLayout == "" && paneW > 0 && paneW < 620)
	layoutIcon, layoutTip := "rows-2", "Response below"
	if stackedNow {
		layoutIcon, layoutTip = "columns-2", "Response on the right"
	}
	toolbar = toolbar.Child(dbToolbarIcon("api-layout-"+buf.Name, layoutIcon, layoutTip, t, stackedNow, func(win *gpui.Window) {
		update(func(s *Workspace) {
			if cur := s.apiTabFor(buf); cur != nil {
				if stackedNow {
					cur.respLayout = "side"
				} else {
					cur.respLayout = "stacked"
				}
			}
		})
		win.Refresh()
	}))
	// Overflow menu: tab-level request actions.
	overflowBtn := elements.NewDiv().ID(elements.ButtonID("api-overflow-" + buf.Name)).
		Flex().ItemsCenter().JustifyCenter().FlexShrink(0).W(ui.Px(28)).H(ui.Px(26)).
		Rounded(ui.AbsPx(4)).CursorPointer().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
		Child(elements.NewText("•••").WithTextColor(t.Text)).
		OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
			openContext(apiTabOverflowMenu(ws, buf, update, win), ev.Down.Position)
			win.Refresh()
		})
	toolbar = toolbar.Child(overflowBtn)

	// Sub-tab bar.
	subs := []struct{ id, label string }{
		{"params", fmt.Sprintf("Params (%d)", countEnabledParams(st))},
		{"headers", fmt.Sprintf("Headers (%d)", countEnabledKVs(st.headerRows))},
		{"body", "Body"},
		{"auth", "Auth"},
		{"scripts", "Scripts & Tests"},
		{"settings", "Settings"},
	}
	subBar := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(30)).Gap(ui.DefPx(2)).Px(ui.DefPx(8)).
		OverflowXScroll().BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1)
	for _, s := range subs {
		active := st.subTab == s.id
		labelCol := t.Dim
		if active {
			labelCol = t.Text
		}
		btn := elements.NewDiv().ID(elements.ButtonID("api-sub-" + s.id)).Flex().FlexShrink(0).ItemsCenter().H(ui.Px(24)).Px(ui.DefPx(10)).
			Rounded(ui.AbsPx(4)).CursorPointer().WhitespaceNowrap().TextSize(ui.AbsPx(12)).
			Child(elements.NewText(s.label).WithTextColor(labelCol))
		if active {
			btn = btn.BgColor(t.Surface2)
		} else {
			btn = btn.Hover(func(sr *style.StyleRefinement) { sr.BgColor(t.Surface1) })
		}
		id := s.id
		btn = btn.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) {
				st.syncToRequest()
				st.subTab = id
			})
			win.Refresh()
		})
		subBar = subBar.Child(btn)
	}

	col := elements.NewDiv().Flex().FlexCol().FlexBasis(ui.Px(0)).FlexGrow(1).MinH_0().OverflowHidden().BgColor(t.EditorBg)
	col = col.Child(toolbar).Child(subBar)

	var content gpui.Element
	switch st.subTab {
	case "headers":
		content = renderKVEditor(ws, buf, st, t, update, w, "headers")
	case "body":
		content = renderAPIBodyEditor(ws, buf, st, t, update, w, openContext)
	case "auth":
		content = renderAPIAuthEditor(ws, buf, st, t, update, w)
	case "scripts":
		content = renderAPIScriptsTestsEditor(ws, buf, st, t, update, w)
	case "settings":
		content = renderAPISettingsEditor(ws, buf, st, t, update, w)
	default: // params
		content = renderKVEditor(ws, buf, st, t, update, w, "params")
	}
	col = col.Child(content)

	// Split: request editor + response pane, side by side (default)
	// or stacked with the response below. The grip between them
	// drags the split; sizes persist per tab and layout.
	stacked := st.respLayout == "stacked" || (st.respLayout == "" && paneW > 0 && paneW < 620)
	split := float32(0)
	if stacked {
		split = st.respSplitStacked
	} else {
		split = st.respSplitSide
	}
	var respEl gpui.Element
	if st.resp != nil || st.respErr != "" || st.running {
		respEl = renderAPIResponse(ws, buf, st, t, update, w, stacked, split)
	} else {
		respEl = renderAPIResponsePlaceholder(ws, buf, st, t, update, w, stacked, split)
	}
	reqWrap := elements.NewDiv().Flex().FlexCol().MinW_0().MinH_0().OverflowHidden().Child(col)
	if split > 0 {
		reqWrap = reqWrap.FlexBasis(ui.Px(0)).FlexGrow(1)
	} else {
		reqWrap = reqWrap.FlexBasis(ui.Px(0)).FlexGrow(3)
	}
	root := elements.NewDiv().Flex().FlexBasis(ui.Px(0)).FlexGrow(1).MinH_0().MinW_0().OverflowHidden().BgColor(t.EditorBg)
	if stacked {
		root = root.FlexCol()
	} else {
		root = root.FlexRow()
	}
	root = root.Child(reqWrap).Child(apiSplitGrip(ws, buf, st, t, stacked, winW, winH)).Child(respEl)
	return root
}

// apiSplitGrip is the draggable divider between the request editor
// and the response pane (vertical in side layout, horizontal when
// stacked). Dragging writes the per-layout split size.
func apiSplitGrip(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, stacked bool, winW, winH float32) gpui.Element {
	paneW := winW - ws.paneLeft() - ws.rightPanelWidth()
	if paneW < 320 {
		paneW = 320
	}
	paneH := winH - 170
	if paneH < 200 {
		paneH = 200
	}
	curSize := func() float32 {
		if stacked {
			if st.respSplitStacked > 0 {
				return st.respSplitStacked
			}
			return paneH * 0.42
		}
		if st.respSplitSide > 0 {
			return st.respSplitSide
		}
		return paneW * 0.4
	}
	setSize := func(v float32) {
		if stacked {
			st.respSplitStacked = v
		} else {
			st.respSplitSide = v
		}
	}
	clampSize := func(v float32) float32 {
		if stacked {
			return clampF(v, 140, max(200, paneH*0.8))
		}
		return clampF(v, 220, max(240, paneW-220))
	}
	down := func(ev platform.MouseDownEvent, win *gpui.Window) {
		if ev.Button != platform.ButtonLeft {
			return
		}
		st.splitDrag = true
		if stacked {
			st.splitStartPos = ev.Position.Y.AsF32()
		} else {
			st.splitStartPos = ev.Position.X.AsF32()
		}
		st.splitStartSize = curSize()
		setSize(st.splitStartSize)
		if hb, ok := win.ListenerHitbox(); ok {
			win.CapturePointer(hb.ID)
		}
		win.StopPropagation()
		win.Refresh()
	}
	move := func(ev platform.MouseMoveEvent, win *gpui.Window) {
		// Require the button to still be held: a missed mouse-up
		// must not leave the drag latched into hover-resizing.
		if !ev.Dragging() {
			st.splitDrag = false
			return
		}
		if !st.splitDrag {
			return
		}
		pos := ev.Position.X.AsF32()
		if stacked {
			pos = ev.Position.Y.AsF32()
		}
		setSize(clampSize(st.splitStartSize - (pos - st.splitStartPos)))
		win.Refresh()
	}
	up := func(_ platform.MouseUpEvent, win *gpui.Window) {
		if !st.splitDrag {
			return
		}
		st.splitDrag = false
		win.ReleasePointer()
		win.Refresh()
	}
	if stacked {
		return elements.NewDiv().ID(elements.ButtonID("api-split-grip-" + buf.Name)).FlexShrink(0).H(ui.Px(5)).MinW_0().CursorRowResize().
			Hover(func(s *style.StyleRefinement) { s.BgColor(t.Accent.Alpha(0.45)) }).
			OnMouseDown(down).OnMouseMove(move).OnMouseUp(up)
	}
	return elements.NewDiv().ID(elements.ButtonID("api-split-grip-" + buf.Name)).FlexShrink(0).W(ui.Px(5)).MinH_0().CursorColResize().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Accent.Alpha(0.45)) }).
		OnMouseDown(down).OnMouseMove(move).OnMouseUp(up)
}

func countEnabledParams(st *apiTabState) int {
	n := 0
	for _, r := range st.paramRows {
		if r.enabled {
			n++
		}
	}
	return n
}

func countEnabledKVs(rows []kvRow) int {
	n := 0
	for _, r := range rows {
		if r.enabled {
			n++
		}
	}
	return n
}

func rowSlice(st *apiTabState, kind string) *[]kvRow {
	switch kind {
	case "headers":
		return &st.headerRows
	case "form":
		return &st.formRows
	default:
		return &st.paramRows
	}
}

func renderKVEditor(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window, kind string) gpui.Element {
	rows := rowSlice(st, kind)
	setRow := func(idx int, f func(*kvRow)) {
		update(func(s *Workspace) {
			cur := s.apiTabFor(buf)
			if cur == nil {
				return
			}
			rs := rowSlice(cur, kind)
			if idx >= 0 && idx < len(*rs) {
				f(&(*rs)[idx])
			}
			cur.markDirty(buf)
		})
	}
	col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowYScroll().Px(ui.DefPx(8)).Py(ui.DefPx(6)).Gap(ui.DefPx(4))
	// Header.
	col = col.Child(elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(6)).FlexShrink(0).
		Child(elements.NewDiv().W(ui.Px(24)).Child(elements.NewText("✓").WithTextColor(t.Dim))).
		Child(elements.NewDiv().W(ui.Px(190)).Child(elements.NewText("Key").WithTextColor(t.Dim))).
		Child(elements.NewDiv().Flex1().FlexBasis(ui.Px(220)).MinW_0().Child(elements.NewText("Value").WithTextColor(t.Dim))))
	for i := range *rows {
		i := i
		r := (*rows)[i]
		var typeBtn gpui.Element
		if kind == "params" {
			typ := r.typ
			if typ == "" {
				typ = "query"
			}
			typeBtn = elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("api-paramtype-%s-%d", buf.Name, i))).
				Flex().ItemsCenter().H(ui.Px(22)).Px(ui.DefPx(6)).Rounded(ui.AbsPx(4)).BgColor(t.Surface1).CursorPointer().
				Child(elements.NewText(typ).WithTextColor(t.Sky)).
				OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
					setRow(i, func(kr *kvRow) {
						if kr.typ == "path" {
							kr.typ = "query"
						} else {
							kr.typ = "path"
						}
					})
					win.Refresh()
				})
		}
		toggleMark := "○"
		toggleCol := t.Overlay
		if r.enabled {
			toggleMark = "✓"
			toggleCol = t.Green
		}
		rowEl := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("api-kv-%s-%d", kind, i))).
			Flex().FlexWrap().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(6)).
			Child(elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("api-kv-toggle-%s-%d", kind, i))).
				Flex().ItemsCenter().JustifyCenter().W(ui.Px(24)).H(ui.Px(24)).CursorPointer().
				Child(elements.NewText(toggleMark).WithTextColor(toggleCol)).
				OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
					setRow(i, func(kr *kvRow) { kr.enabled = !kr.enabled })
					win.Refresh()
				})).
			Child(elements.NewDiv().W(ui.Px(190)).FlexShrink(0).Child(ui.RenderInput(ui.InputConfig{
				ID: fmt.Sprintf("api-kv-key-%s-%d", kind, i), State: &r.key, Theme: t, Focus: r.keyF,
				Update: func(f func(*ui.InputState)) { setRow(i, func(kr *kvRow) { f(&kr.key) }) },
			}))).
			Child(elements.NewDiv().Flex1().FlexBasis(ui.Px(220)).MinW_0().Child(ui.RenderInput(ui.InputConfig{
				ID: fmt.Sprintf("api-kv-val-%s-%d", kind, i), State: &r.val, Theme: t, Focus: r.valF,
				Update: func(f func(*ui.InputState)) { setRow(i, func(kr *kvRow) { f(&kr.val) }) },
			})))
		if typeBtn != nil {
			rowEl = rowEl.Child(typeBtn)
		}
		rowEl = rowEl.Child(dbIconBtn(fmt.Sprintf("api-kv-del-%s-%d", kind, i), "delete", "Remove row", t, func(win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.apiTabFor(buf)
				if cur == nil {
					return
				}
				rs := rowSlice(cur, kind)
				if i >= 0 && i < len(*rs) {
					*rs = append((*rs)[:i], (*rs)[i+1:]...)
				}
				cur.markDirty(buf)
			})
			win.Refresh()
		}))
		col = col.Child(rowEl)
	}
	addBtn := elements.NewDiv().ID(elements.ButtonID("api-kv-add-" + kind)).Flex().ItemsCenter().Gap(ui.DefPx(4)).
		H(ui.Px(26)).Px(ui.DefPx(8)).Rounded(ui.AbsPx(4)).CursorPointer().
		Child(ui.ToolbarIcon("plus", t.Accent)).
		Child(elements.NewText("Add row").WithTextColor(t.Accent)).
		OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.apiTabFor(buf)
				if cur == nil {
					return
				}
				rs := rowSlice(cur, kind)
				typ := "query"
				if kind != "params" {
					typ = ""
				}
				*rs = append(*rs, newKVRow(typ))
				cur.markDirty(buf)
			})
			win.Refresh()
		})
	col = col.Child(addBtn)
	return col
}

func renderAPIBodyEditor(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) gpui.Element {
	kinds := []struct {
		id, label string
	}{
		{"", "None"}, {"raw", "Raw"}, {"form", "Form URL"}, {"multipart", "Multipart"}, {"graphql", "GraphQL"}, {"file", "File"},
	}
	bar := elements.NewDiv().Flex().FlexWrap().ItemsCenter().FlexShrink(0).MinH(ui.Px(34)).Gap(ui.DefPx(4)).Px(ui.DefPx(8)).Py(ui.DefPx(3)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1)
	for _, k := range kinds {
		k := k
		active := st.bodyKind == k.id
		btn := elements.NewDiv().ID(elements.ButtonID("api-body-" + labelID(k.id))).Flex().FlexShrink(0).ItemsCenter().H(ui.Px(24)).Px(ui.DefPx(10)).
			Rounded(ui.AbsPx(4)).CursorPointer().WhitespaceNowrap().Child(elements.NewText(k.label).WithTextColor(t.Text))
		if active {
			btn = btn.BgColor(t.Surface2)
		} else {
			btn = btn.Hover(func(sr *style.StyleRefinement) { sr.BgColor(t.Surface1) })
		}
		btn = btn.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.apiTabFor(buf)
				if cur != nil {
					cur.bodyKind = k.id
					cur.markDirty(buf)
				}
			})
			win.Refresh()
		})
		bar = bar.Child(btn)
	}
	col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().MinW_0()
	col = col.Child(bar)
	switch st.bodyKind {
	case "raw":
		col = col.Child(renderRawContentTypeRow(ws, buf, st, t, update, w, openContext))
		if st.bodyErr != "" {
			col = col.Child(elements.NewDiv().FlexShrink(0).Px(ui.DefPx(8)).Py(ui.DefPx(2)).WhitespaceNowrap().OverflowHidden().
				Child(elements.NewText(st.bodyErr).WithTextColor(t.Red)))
		}
		col = col.Child(elements.NewDiv().Flex1().MinH_0().MinW_0().OverflowHidden().
			Child(renderBodyPane(ws, buf, st.bodyEd, t, update, w, max(140, ws.paneHeight()-190))))
	case "graphql":
		col = col.Child(elements.NewDiv().FlexShrink(0).Px(ui.DefPx(8)).Pt(ui.DefPx(6)).Child(elements.NewText("Query").WithTextColor(t.Dim)))
		col = col.Child(elements.NewDiv().FlexBasis(ui.Px(0)).FlexGrow(3).MinH_0().MinW_0().OverflowHidden().Px(ui.DefPx(8)).
			Child(renderBodyPane(ws, buf, st.gqlEd, t, update, w, max(120, ws.paneHeight()-230))))
		col = col.Child(elements.NewDiv().FlexShrink(0).Px(ui.DefPx(8)).Child(elements.NewText("Variables (JSON)").WithTextColor(t.Dim)))
		col = col.Child(elements.NewDiv().FlexBasis(ui.Px(0)).FlexGrow(2).MinH_0().MinW_0().OverflowHidden().Px(ui.DefPx(8)).Pb(ui.DefPx(6)).
			Child(renderBodyPane(ws, buf, st.gqlVarsEd, t, update, w, max(100, ws.paneHeight()*2/5))))
	case "form":
		col = col.Child(renderKVEditor(ws, buf, st, t, update, w, "form"))
	case "multipart":
		col = col.Child(renderMultipartEditor(ws, buf, st, t, update, w))
	case "file":
		row := elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(6)).Px(ui.DefPx(8)).Py(ui.DefPx(8)).
			Child(elements.NewDiv().FlexShrink(0).Child(elements.NewText("File:").WithTextColor(t.Dim))).
			Child(elements.NewDiv().Flex1().MinW_0().Child(ui.RenderInput(ui.InputConfig{
				ID: "api-bodyfile-" + buf.Name, State: &st.fileInput, Theme: t, Placeholder: "C:\\path\\to\\file.bin", Focus: st.fileFocus,
				Update: func(f func(*ui.InputState)) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil {
							f(&cur.fileInput)
							cur.markDirty(buf)
						}
					})
				},
			})))
		col = col.Child(row)
	default:
		col = col.Child(elements.NewDiv().Px(ui.DefPx(8)).Py(ui.DefPx(8)).
			Child(elements.NewText("No body.").WithTextColor(t.Dim)))
	}
	return col
}

// renderRawContentTypeRow is the Content-Type selector row for Raw
// bodies: type dropdown (JSON/XML/HTML/Text/Custom), Format and
// Detect actions, and a precedence note when a Content-Type header
// is set explicitly in the Headers tab.
func renderRawContentTypeRow(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) gpui.Element {
	ctBtn := dbSelectButtonW("api-body-ct-"+buf.Name, contentTypeLabel(st.bodyContentType), t, 200, func(pos geometry.Point[geometry.Pixels]) {
		var items []ui.MenuItem
		for _, o := range rawContentTypes {
			o := o
			items = append(items, ui.MenuItem{Label: o.label, HasCheck: true, Checked: o.mime == st.bodyContentType, Action: func() {
				update(func(s *Workspace) {
					if cur := s.apiTabFor(buf); cur != nil {
						cur.bodyContentType = o.mime
						cur.bodyErr = ""
						if cur.bodyEd != nil && cur.bodyEd.buf != nil {
							cur.bodyEd.buf.LangOverride = o.lang
						}
						cur.markDirty(buf)
					}
				})
				if w != nil {
					w.Refresh()
				}
			}})
		}
		items = append(items, ui.MenuItem{Separator: true})
		items = append(items, ui.MenuItem{Label: "Custom…", Action: func() {
			update(func(s *Workspace) {
				cur := s.apiTabFor(buf)
				if cur == nil {
					return
				}
				s.OpenPrompt("Custom Content-Type", cur.bodyContentType, "OK", func(ws *Workspace, text string) error {
					v := strings.TrimSpace(text)
					if v != "" {
						if cc := ws.apiTabFor(buf); cc != nil {
							cc.bodyContentType = v
							cc.bodyErr = ""
							if cc.bodyEd != nil && cc.bodyEd.buf != nil {
								cc.bodyEd.buf.LangOverride = langForContentType(v)
							}
							cc.markDirty(buf)
						}
					}
					return nil
				})
			})
		}})
		openContext(items, pos)
	})
	row := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(36)).Gap(ui.DefPx(6)).Px(ui.DefPx(8)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1).OverflowXScroll()
	row = row.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(elements.NewText("Content-Type:").WithTextColor(t.Dim))).
		Child(ctBtn).
		Child(ui.Button("api-body-format-"+buf.Name, "Format", t, false, func(win *gpui.Window) {
			update(func(s *Workspace) {
				if cur := s.apiTabFor(buf); cur != nil {
					cur.formatBody()
					cur.markDirty(buf)
				}
			})
			win.Refresh()
		})).
		Child(ui.Button("api-body-detect-"+buf.Name, "Detect", t, false, func(win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.apiTabFor(buf)
				if cur == nil {
					return
				}
				cur.bodyContentType = inferContentType(cur.bodyEd.text())
				cur.bodyErr = ""
				if cur.bodyEd != nil && cur.bodyEd.buf != nil {
					cur.bodyEd.buf.LangOverride = langForContentType(cur.bodyContentType)
				}
				cur.markDirty(buf)
			})
			win.Refresh()
		}))
	for _, h := range st.headerRows {
		if h.enabled && strings.EqualFold(strings.TrimSpace(h.key.String()), "Content-Type") {
			row = row.Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().
				Child(elements.NewText("Content-Type header overrides this").WithTextColor(t.Overlay)))
			break
		}
	}
	return row
}

// formatBody pretty-prints the raw body buffer per the selected
// content type; errors land in bodyErr and leave the text untouched.
func (st *apiTabState) formatBody() {
	if st.bodyEd == nil || st.bodyEd.buf == nil {
		return
	}
	formatted, err := formatBodyText(st.bodyEd.text(), st.bodyContentType)
	if err != nil {
		st.bodyErr = err.Error()
		return
	}
	st.bodyErr = ""
	st.bodyEd.buf.SelectAll()
	st.bodyEd.buf.Insert(formatted)
}

func formatBodyText(s, mime string) (string, error) {
	switch langForContentType(mime) {
	case "json":
		if strings.TrimSpace(s) == "" {
			return s, nil
		}
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(s), "", "  "); err != nil {
			return "", fmt.Errorf("Invalid JSON: %v", err)
		}
		return buf.String(), nil
	case "xml", "html":
		return formatXML(s), nil
	}
	return s, nil
}

// renderBodyPane renders one embedded body editor buffer with the
// shared editor pane (highlighting, gutter, undo, smart pairs).
func renderBodyPane(ws *Workspace, tabBuf *editor.Buffer, pes *bodyEditorState, t ui.Theme, update updateFn, w *gpui.Window, viewportH float32) gpui.Element {
	if pes == nil || pes.buf == nil {
		return elements.NewDiv()
	}
	_, caretW := ws.codeShaper.CaretMetrics(pes.buf, t)
	lineH := ws.LineHeight
	if lineH <= 0 {
		lineH = 18
	}
	scrollIntoView := func() {
		line, _ := pes.buf.OffsetToLC(pes.buf.Cursor)
		visible := int(viewportH / lineH)
		if visible < 1 {
			visible = 1
		}
		if float32(line) < pes.scrollF {
			pes.scrollF = float32(line)
		} else if float32(line) >= pes.scrollF+float32(visible) {
			pes.scrollF = float32(line - visible + 1)
		}
		if pes.scrollF < 0 {
			pes.scrollF = 0
		}
	}
	maxScroll := func() float32 {
		m := float32(pes.buf.LineCount()) - 1
		if m < 0 {
			return 0
		}
		return m
	}
	clampScroll := func(v float32) float32 {
		if v < 0 {
			return 0
		}
		if m := maxScroll(); v > m {
			return m
		}
		return v
	}
	viewportW := max(200, ws.paneWidth()*3/5-16)
	pane := editor.RenderPane(editor.PaneConfig{
		Buf:              pes.buf,
		Theme:            t,
		Metrics:          editor.Metrics{CharAdvance: ws.CharAdvance, LineHeight: ws.LineHeight},
		Shaper:           ws.codeShaper,
		CaretLineWidth:   caretW,
		Scroll:           int(pes.scrollF),
		ScrollF:          pes.scrollF,
		ScrollX:          pes.scrollX,
		ViewportH:        viewportH,
		ViewportW:        viewportW,
		ShowGutter:       ws.ShowLineNumbers,
		ShowMinimap:      false,
		ShowIndentGuides: ws.Cfg.Editor.IndentGuidesEnabled(),
		FontSizePx:       float32(ws.Cfg.Editor.FontSize),
		AutoClosePairs:   ws.Cfg.Editor.AutoCloseEnabled(),
		RainbowBrackets:  ws.Cfg.Editor.RainbowEnabled(),
		Focus:            pes.focus,
		CaretVisible:     ws.CaretVisible,
		OnScrollX: func(dx float32) {
			update(func(s *Workspace) {
				pes.scrollX = max(0, pes.scrollX+dx)
			})
		},
		OnEdit: func(f func(*editor.Buffer)) {
			update(func(s *Workspace) {
				cur := s.apiTabFor(tabBuf)
				if cur == nil {
					return
				}
				s.NoteCaretActivity()
				revision, cursor := pes.buf.Revision, pes.buf.Cursor
				f(pes.buf)
				if s.isAPIScriptBuffer(pes.buf) {
					s.changedLanguage(pes.buf, revision, cursor)
				}
				scrollIntoView()
				cur.markDirty(tabBuf)
			})
		},
		OnKey: func(ev platform.KeyDownEvent) bool {
			k := ev.Keystroke
			if ws.completion != nil && ws.completion.buffer == pes.buf {
				switch k.Key {
				case "up", "down":
					update(func(s *Workspace) {
						if s.completion != nil {
							delta := 1
							if k.Key == "up" {
								delta = -1
							}
							n := len(s.completion.items)
							s.completion.selected = (s.completion.selected + delta + n) % n
						}
					})
					return true
				case "enter", "tab":
					update(func(s *Workspace) {
						if s.completion != nil {
							s.acceptCompletion(s.completion.selected)
						}
					})
					return true
				case "escape":
					update(func(s *Workspace) { s.completion = nil })
					return true
				case "left", "right", "home", "end":
					update(func(s *Workspace) { s.completion = nil })
				}
			}
			if (k.Modifiers.Control || k.Modifiers.Platform) && (k.Key == "space" || k.Key == " ") && ws.isAPIScriptBuffer(pes.buf) {
				update(func(s *Workspace) { s.showAPIScriptCompletions(pes.buf) })
				return true
			}
			if (k.Modifiers.Control || k.Modifiers.Platform) && !k.Modifiers.Alt && k.Key == "enter" {
				update(func(s *Workspace) { s.sendAPITab(tabBuf, update, w) })
				if w != nil {
					w.Refresh()
				}
				return true
			}
			return false
		},
		OnScroll: func(delta int) {
			update(func(s *Workspace) { pes.scrollF = clampScroll(pes.scrollF + float32(delta)) })
		},
		OnScrollTo: func(target int) {
			update(func(s *Workspace) { pes.scrollF = clampScroll(float32(target)) })
		},
		OnWheelScroll: func(deltaF float32) {
			update(func(s *Workspace) { pes.scrollF = clampScroll(pes.scrollF + deltaF) })
		},
		OnSave: func() { update(func(s *Workspace) { s.saveAPITab(tabBuf) }) },
	})
	if ws.completion != nil && ws.completion.buffer == pes.buf {
		return elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().Relative().
			Child(pane).
			Child(renderAPIScriptPopup(ws, t, update, w, pes, viewportW, viewportH))
	}
	return pane
}

func labelID(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func renderMultipartEditor(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowYScroll().Px(ui.DefPx(8)).Py(ui.DefPx(6)).Gap(ui.DefPx(4))
	for i := range st.partRows {
		i := i
		r := st.partRows[i]
		toggleMark := "○"
		toggleCol := t.Overlay
		if r.enabled {
			toggleMark = "✓"
			toggleCol = t.Green
		}
		typeLabel := "text"
		if r.isFile {
			typeLabel = "file"
		}
		rowEl := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("api-part-%d", i))).
			Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(6)).
			Child(elements.NewDiv().Flex().ItemsCenter().JustifyCenter().W(ui.Px(24)).H(ui.Px(24)).CursorPointer().
				Child(elements.NewText(toggleMark).WithTextColor(toggleCol)).
				OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil && i < len(cur.partRows) {
							cur.partRows[i].enabled = !cur.partRows[i].enabled
							cur.markDirty(buf)
						}
					})
					win.Refresh()
				})).
			Child(elements.NewDiv().W(ui.Px(150)).FlexShrink(0).Child(ui.RenderInput(ui.InputConfig{
				ID: fmt.Sprintf("api-part-key-%d", i), State: &r.key, Theme: t, Focus: r.keyF,
				Update: func(f func(*ui.InputState)) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil && i < len(cur.partRows) {
							f(&cur.partRows[i].key)
							cur.markDirty(buf)
						}
					})
				},
			}))).
			Child(elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("api-part-type-%d", i))).Flex().ItemsCenter().H(ui.Px(22)).Px(ui.DefPx(6)).
				Rounded(ui.AbsPx(4)).BgColor(t.Surface1).CursorPointer().
				Child(elements.NewText(typeLabel).WithTextColor(t.Sky)).
				OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil && i < len(cur.partRows) {
							cur.partRows[i].isFile = !cur.partRows[i].isFile
							cur.markDirty(buf)
						}
					})
					win.Refresh()
				}))
		if r.isFile {
			rowEl = rowEl.Child(elements.NewDiv().Flex1().MinW_0().Child(ui.RenderInput(ui.InputConfig{
				ID: fmt.Sprintf("api-part-file-%d", i), State: &r.file, Theme: t, Placeholder: "file path", Focus: r.fileF,
				Update: func(f func(*ui.InputState)) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil && i < len(cur.partRows) {
							f(&cur.partRows[i].file)
							cur.markDirty(buf)
						}
					})
				},
			})))
		} else {
			rowEl = rowEl.Child(elements.NewDiv().Flex1().MinW_0().Child(ui.RenderInput(ui.InputConfig{
				ID: fmt.Sprintf("api-part-val-%d", i), State: &r.val, Theme: t, Focus: r.valF,
				Update: func(f func(*ui.InputState)) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil && i < len(cur.partRows) {
							f(&cur.partRows[i].val)
							cur.markDirty(buf)
						}
					})
				},
			})))
		}
		rowEl = rowEl.Child(dbIconBtn(fmt.Sprintf("api-part-del-%d", i), "delete", "Remove part", t, func(win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.apiTabFor(buf)
				if cur != nil && i >= 0 && i < len(cur.partRows) {
					cur.partRows = append(cur.partRows[:i], cur.partRows[i+1:]...)
					cur.markDirty(buf)
				}
			})
			win.Refresh()
		}))
		col = col.Child(rowEl)
	}
	addBtn := elements.NewDiv().ID(elements.ButtonID("api-part-add")).Flex().ItemsCenter().Gap(ui.DefPx(4)).
		H(ui.Px(26)).Px(ui.DefPx(8)).Rounded(ui.AbsPx(4)).CursorPointer().
		Child(ui.ToolbarIcon("plus", t.Accent)).
		Child(elements.NewText("Add part").WithTextColor(t.Accent)).
		OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.apiTabFor(buf)
				if cur != nil {
					cur.partRows = append(cur.partRows, partRow{
						enabled: true,
						keyF:    gpui.NewFocusHandle(), valF: gpui.NewFocusHandle(), fileF: gpui.NewFocusHandle(),
					})
					cur.markDirty(buf)
				}
			})
			win.Refresh()
		})
	col = col.Child(addBtn)
	return col
}

func authInputFor(st *apiTabState, name string) *ui.InputState {
	in, ok := st.authInputs[name]
	if !ok || in == nil {
		in = &ui.InputState{}
		st.authInputs[name] = in
		st.authFocus[name] = gpui.NewFocusHandle()
	}
	return in
}

func renderAPIAuthEditor(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	kinds := []struct{ id, label string }{
		{"", "No Auth"}, {"basic", "Basic"}, {"bearer", "Bearer"}, {"apikey", "API Key"}, {"oauth2", "OAuth2"},
	}
	bar := elements.NewDiv().Flex().FlexWrap().ItemsCenter().FlexShrink(0).MinH(ui.Px(34)).Gap(ui.DefPx(4)).Px(ui.DefPx(8)).Py(ui.DefPx(3)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1)
	for _, k := range kinds {
		k := k
		active := st.authKind == k.id
		btn := elements.NewDiv().ID(elements.ButtonID("api-auth-" + labelID(k.id))).Flex().FlexShrink(0).ItemsCenter().H(ui.Px(24)).Px(ui.DefPx(10)).
			Rounded(ui.AbsPx(4)).CursorPointer().WhitespaceNowrap().Child(elements.NewText(k.label).WithTextColor(t.Text))
		if active {
			btn = btn.BgColor(t.Surface2)
		}
		btn = btn.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.apiTabFor(buf)
				if cur != nil {
					cur.authKind = k.id
					cur.markDirty(buf)
				}
			})
			win.Refresh()
		})
		bar = bar.Child(btn)
	}
	col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0()
	col = col.Child(bar)
	field := func(label, name, ph string) gpui.Element {
		in := authInputFor(st, name)
		return elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(10)).H(ui.Px(34)).Px(ui.DefPx(8)).
			Child(elements.NewDiv().W(ui.Px(130)).FlexShrink(0).Child(elements.NewText(label).WithTextColor(t.Dim))).
			Child(elements.NewDiv().W(ui.Px(380)).Child(ui.RenderInput(ui.InputConfig{
				ID: "api-auth-" + name + "-" + buf.Name, State: in, Theme: t, Placeholder: ph, Focus: st.authFocus[name],
				Update: func(f func(*ui.InputState)) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil {
							f(authInputFor(cur, name))
							cur.markDirty(buf)
						}
					})
				},
			})))
	}
	switch st.authKind {
	case "basic":
		col = col.Child(field("Username", "username", "user"))
		col = col.Child(field("Password", "password", "{{password}}"))
	case "bearer":
		col = col.Child(field("Token", "token", "{{token}}"))
	case "apikey":
		col = col.Child(field("Key", "key", "X-Api-Key"))
		col = col.Child(field("Value", "value", "{{apiKey}}"))
		col = col.Child(field("In", "in", "header (or query)"))
	case "oauth2":
		col = col.Child(field("Grant type", "grant_type", "client_credentials"))
		col = col.Child(field("Token URL", "token_url", "https://…/oauth/token"))
		col = col.Child(field("Client ID", "client_id", ""))
		col = col.Child(field("Client Secret", "client_secret", ""))
		col = col.Child(field("Scope", "scope", ""))
		col = col.Child(field("Access token (static)", "token", "overrides fetch when set"))
	default:
		col = col.Child(elements.NewDiv().Px(ui.DefPx(8)).Py(ui.DefPx(8)).
			Child(elements.NewText("No authentication. Folder/collection auth applies when set.").WithTextColor(t.Dim)))
	}
	return col
}

func scriptHint(t ui.Theme, s string) gpui.Element {
	return elements.NewDiv().FlexShrink(0).Px(ui.DefPx(8)).Py(ui.DefPx(4)).Child(elements.NewText(s).WithTextColor(t.Dim))
}

func renderAPIScriptsTestsEditor(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowHidden()
	// Sub-tabs across the top: each script field gets the full editor
	// height in its own highlighted editor pane.
	tabs := []struct{ id, label string }{
		{"pre", "Pre-request"},
		{"post", "Post-response"},
		{"tests", "Tests"},
		{"assertions", "Assertions"},
	}
	bar := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(30)).Gap(ui.DefPx(2)).Px(ui.DefPx(8)).
		OverflowXScroll().BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1)
	for _, s := range tabs {
		active := st.scriptTab == s.id
		labelCol := t.Dim
		if active {
			labelCol = t.Text
		}
		btn := elements.NewDiv().ID(elements.ButtonID("api-script-tab-" + s.id)).Flex().FlexShrink(0).ItemsCenter().H(ui.Px(24)).Px(ui.DefPx(10)).
			Rounded(ui.AbsPx(4)).CursorPointer().WhitespaceNowrap().TextSize(ui.AbsPx(12)).
			Child(elements.NewText(s.label).WithTextColor(labelCol))
		if active {
			btn = btn.BgColor(t.Surface2)
		} else {
			btn = btn.Hover(func(sr *style.StyleRefinement) { sr.BgColor(t.Surface1) })
		}
		id := s.id
		btn = btn.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) {
				st.syncToRequest()
				st.scriptTab = id
			})
			win.Refresh()
		})
		bar = bar.Child(btn)
	}
	col = col.Child(bar)
	switch st.scriptTab {
	case "post":
		col = col.Child(scriptHint(t, "Runs after the response. vars.set(k, v) saves post-response vars; sendRequest() can call other endpoints."))
		col = col.Child(renderBodyPane(ws, buf, st.scriptPostEd, t, update, w, ws.paneHeight()))
	case "tests":
		col = col.Child(scriptHint(t, "Runs after post-response. test(\"name\", () => expect(response.status()).to.equal(200))"))
		col = col.Child(renderBodyPane(ws, buf, st.testsEd, t, update, w, ws.paneHeight()))
	case "assertions":
		scroll := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowYScroll().Px(ui.DefPx(8)).Py(ui.DefPx(6))
		scroll = scroll.Child(renderAPIAssertionsEditor(ws, buf, st, t, update, w))
		col = col.Child(scroll)
	default: // pre
		col = col.Child(scriptHint(t, "Runs before sending. vars.set(k, v) feeds {{k}} expansion; request.setHeader/setUrl/setBody mutate the outgoing request."))
		col = col.Child(renderBodyPane(ws, buf, st.scriptPreEd, t, update, w, ws.paneHeight()))
	}
	return col
}

func renderAPIAssertionsEditor(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().FlexShrink(0).Gap(ui.DefPx(4))
	col = col.Child(elements.NewText("Declarative assertions (run on Send)").WithTextColor(t.Dim))
	kinds := []string{apiclient.AssertStatus, apiclient.AssertHeader, apiclient.AssertHeaderValue, apiclient.AssertBodyContains, apiclient.AssertJSONPath, apiclient.AssertResponseTime}
	for i := range st.assertRows {
		i := i
		r := st.assertRows[i]
		kindBtn := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("api-assert-kind-%d", i))).
			Flex().ItemsCenter().W(ui.Px(150)).H(ui.Px(24)).Px(ui.DefPx(6)).Rounded(ui.AbsPx(4)).BgColor(t.Surface1).CursorPointer().
			Child(elements.NewText(r.kind).WithTextColor(t.Sky)).
			OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
				update(func(s *Workspace) {
					cur := s.apiTabFor(buf)
					if cur != nil && i < len(cur.assertRows) {
						idx := 0
						for j, k := range kinds {
							if k == cur.assertRows[i].kind {
								idx = j
							}
						}
						cur.assertRows[i].kind = kinds[(idx+1)%len(kinds)]
						cur.markDirty(buf)
					}
				})
				win.Refresh()
			})
		row := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(6)).
			Child(kindBtn)
		if r.kind == apiclient.AssertHeader || r.kind == apiclient.AssertHeaderValue {
			row = row.Child(elements.NewDiv().W(ui.Px(150)).Child(ui.RenderInput(ui.InputConfig{
				ID: fmt.Sprintf("api-assert-header-%d", i), State: &r.header, Theme: t, Placeholder: "Header name", Focus: r.headerF,
				Update: func(f func(*ui.InputState)) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil && i < len(cur.assertRows) {
							f(&cur.assertRows[i].header)
							cur.markDirty(buf)
						}
					})
				},
			})))
		}
		if r.kind == apiclient.AssertJSONPath {
			row = row.Child(elements.NewDiv().W(ui.Px(180)).Child(ui.RenderInput(ui.InputConfig{
				ID: fmt.Sprintf("api-assert-path-%d", i), State: &r.path, Theme: t, Placeholder: "$.data.id", Focus: r.pathF,
				Update: func(f func(*ui.InputState)) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil && i < len(cur.assertRows) {
							f(&cur.assertRows[i].path)
							cur.markDirty(buf)
						}
					})
				},
			})))
		}
		row = row.Child(elements.NewDiv().W(ui.Px(90)).Child(ui.RenderInput(ui.InputConfig{
			ID: fmt.Sprintf("api-assert-op-%d", i), State: assertOpInput(r), Theme: t, Placeholder: "eq", Focus: r.valF,
			Update: func(f func(*ui.InputState)) {
				update(func(s *Workspace) {
					cur := s.apiTabFor(buf)
					if cur != nil && i < len(cur.assertRows) {
						// op lives in a hidden input sharing valF slot reuse:
						// store operator text in the row's op via a temp input —
						// we keep it in val when kind needs no value? Simpler:
						// the operator field edits r.opInput (created lazily).
						f(assertOpInputPtr(&cur.assertRows[i]))
						cur.assertRows[i].op = cur.assertRows[i].opInput.String()
						cur.markDirty(buf)
					}
				})
			},
		}))).
			Child(elements.NewDiv().Flex1().MinW_0().Child(ui.RenderInput(ui.InputConfig{
				ID: fmt.Sprintf("api-assert-val-%d", i), State: &r.val, Theme: t, Placeholder: "expected value", Focus: r.valF,
				Update: func(f func(*ui.InputState)) {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil && i < len(cur.assertRows) {
							f(&cur.assertRows[i].val)
							cur.markDirty(buf)
						}
					})
				},
			}))).
			Child(dbIconBtn(fmt.Sprintf("api-assert-del-%d", i), "delete", "Remove assertion", t, func(win *gpui.Window) {
				update(func(s *Workspace) {
					cur := s.apiTabFor(buf)
					if cur != nil && i >= 0 && i < len(cur.assertRows) {
						cur.assertRows = append(cur.assertRows[:i], cur.assertRows[i+1:]...)
						cur.markDirty(buf)
					}
				})
				win.Refresh()
			}))
		col = col.Child(row)
	}
	addBtn := elements.NewDiv().ID(elements.ButtonID("api-assert-add")).Flex().ItemsCenter().Gap(ui.DefPx(4)).
		H(ui.Px(26)).Px(ui.DefPx(8)).Rounded(ui.AbsPx(4)).CursorPointer().
		Child(ui.ToolbarIcon("plus", t.Accent)).
		Child(elements.NewText("Add assertion").WithTextColor(t.Accent)).
		OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.apiTabFor(buf)
				if cur != nil {
					cur.assertRows = append(cur.assertRows, assertRow{
						kind: apiclient.AssertStatus, op: "eq",
						headerF: gpui.NewFocusHandle(), valF: gpui.NewFocusHandle(), pathF: gpui.NewFocusHandle(),
					})
					cur.markDirty(buf)
				}
			})
			win.Refresh()
		})
	col = col.Child(addBtn)
	return col
}

// assertOpInput returns a stable InputState for the operator field. The
// operator is stored in opInput (lazily created) and mirrored to r.op on
// sync; renderAPIAuthEditor-style lazy creation keeps old rows working.
func assertOpInput(r assertRow) *ui.InputState { return assertOpInputPtr(&r) }

func assertOpInputPtr(r *assertRow) *ui.InputState {
	if r.opInput == nil {
		r.opInput = &ui.InputState{}
		if r.op != "" {
			r.opInput.Set(r.op)
		}
	}
	return r.opInput
}

func renderAPISettingsEditor(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().Px(ui.DefPx(8)).Py(ui.DefPx(6)).Gap(ui.DefPx(2))
	col = col.Child(row(t, "Timeout (ms)", "0 = 30 seconds",
		elements.NewDiv().W(ui.Px(140)).Child(ui.RenderInput(ui.InputConfig{
			ID: "api-timeout-" + buf.Name, State: &st.timeoutInput, Theme: t, Placeholder: "30000", Focus: st.timeoutFocus,
			Update: func(f func(*ui.InputState)) {
				update(func(s *Workspace) {
					cur := s.apiTabFor(buf)
					if cur != nil {
						f(&cur.timeoutInput)
						cur.markDirty(buf)
					}
				})
			},
		}))))
	col = col.Child(row(t, "Follow redirects", "Follow 3xx responses (max 20)",
		toggle(t, "api-follow-"+buf.Name, st.followRedirects, update, func(s *Workspace, on bool) {
			if cur := s.apiTabFor(buf); cur != nil {
				cur.followRedirects = on
				cur.markDirty(buf)
			}
		})))
	col = col.Child(row(t, "Encode URL", "Reserved for the encoder pass (currently informational)",
		toggle(t, "api-encode-"+buf.Name, st.encodeURL, update, func(s *Workspace, on bool) {
			if cur := s.apiTabFor(buf); cur != nil {
				cur.encodeURL = on
				cur.markDirty(buf)
			}
		})))
	col = col.Child(row(t, "Don't verify TLS", "Accept self-signed certificates for this request",
		toggle(t, "api-insecure-"+buf.Name, st.insecureVerify, update, func(s *Workspace, on bool) {
			if cur := s.apiTabFor(buf); cur != nil {
				cur.insecureVerify = on
				cur.markDirty(buf)
			}
		})))
	return col
}

// ---------- response pane ----------

// renderRespPane renders the response viewer buffer through the
// shared editor pane (selection, Ctrl+C copy of just the
// selection, line numbers, syntax highlighting) without the
// request editor's dirty tracking: edits stay local to the
// viewer buffer and reset on the next response.
func renderRespPane(ws *Workspace, tabBuf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window, viewportW float32) gpui.Element {
	pes := st.respEd
	if pes == nil || pes.buf == nil {
		return elements.NewDiv()
	}
	_, caretW := ws.codeShaper.CaretMetrics(pes.buf, t)
	clampScroll := func(v float32) float32 {
		m := float32(pes.buf.LineCount()) - 1
		if m < 0 {
			m = 0
		}
		if v < 0 {
			return 0
		}
		if v > m {
			return m
		}
		return v
	}
	return editor.RenderPane(editor.PaneConfig{
		Buf:              pes.buf,
		Theme:            t,
		Metrics:          editor.Metrics{CharAdvance: ws.CharAdvance, LineHeight: ws.LineHeight},
		Shaper:           ws.codeShaper,
		CaretLineWidth:   caretW,
		Scroll:           int(pes.scrollF),
		ScrollF:          pes.scrollF,
		ScrollX:          pes.scrollX,
		ViewportH:        ws.paneHeight(),
		ViewportW:        max(200, viewportW),
		ShowGutter:       true,
		ShowMinimap:      false,
		ShowIndentGuides: ws.Cfg.Editor.IndentGuidesEnabled(),
		FontSizePx:       float32(ws.Cfg.Editor.FontSize),
		AutoClosePairs:   false,
		RainbowBrackets:  false,
		Focus:            pes.focus,
		ReadOnly:         true,
		CaretVisible:     ws.CaretVisible,
		OnScrollX: func(dx float32) {
			update(func(s *Workspace) { pes.scrollX = max(0, pes.scrollX+dx) })
		},
		OnEdit: func(f func(*editor.Buffer)) {
			update(func(s *Workspace) {
				s.NoteCaretActivity()
				f(pes.buf)
			})
		},
		OnScroll: func(delta int) {
			update(func(s *Workspace) { pes.scrollF = clampScroll(pes.scrollF + float32(delta)) })
		},
		OnScrollTo: func(target int) {
			update(func(s *Workspace) { pes.scrollF = clampScroll(float32(target)) })
		},
	})
}

func renderAPIResponse(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window, stacked bool, split float32) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().MinW_0().MinH_0().OverflowHidden().BgColor(t.EditorBg)
	if stacked {
		col = col.BorderT_1().BorderColor(t.Surface2)
		if split > 0 {
			col = col.H(ui.Px(split)).FlexShrink(0)
		} else {
			col = col.FlexBasis(ui.Px(0)).FlexGrow(2)
		}
	} else {
		col = col.BorderL_1().BorderColor(t.Surface2)
		if split > 0 {
			col = col.W(ui.Px(split)).FlexShrink(0)
		} else {
			col = col.FlexBasis(ui.Px(0)).FlexGrow(2)
		}
	}
	// Status block: row 1 = badge/meta + actions, row 2 (when present) =
	// dim URL/TLS line, row 3 = sub-tabs. Each row is single-line with
	// shrink-proof buttons so narrow panes clip instead of crushing
	// text into stacked letters.
	statusBlock := elements.NewDiv().Flex().FlexCol().FlexShrink(0).BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1)
	statusRow := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(32)).Gap(ui.DefPx(8)).Px(ui.DefPx(8))
	if st.running {
		statusRow = statusRow.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(elements.NewText("Sending…").WithTextColor(t.Accent)))
	} else if st.respErr != "" {
		statusRow = statusRow.Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().Child(elements.NewText("Error: " + st.respErr).WithTextColor(t.Red)))
	} else if st.resp != nil {
		// Hoppscotch-style status line: dim labels, colored values.
		statusText := st.resp.Status
		if code := fmt.Sprintf("%d", st.resp.StatusCode); strings.HasPrefix(statusText, code+" ") {
			statusText = code + " • " + strings.TrimPrefix(statusText, code+" ")
		} else if statusText != "" {
			statusText = fmt.Sprintf("%d • %s", st.resp.StatusCode, statusText)
		} else {
			statusText = fmt.Sprintf("%d", st.resp.StatusCode)
		}
		statSeg := func(label, value string, vc gc.Hsla) gpui.Element {
			return elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(4)).WhitespaceNowrap().
				Child(elements.NewText(label).WithTextColor(t.Dim)).
				Child(elements.NewText(value).WithTextColor(vc))
		}
		// Status stays fully visible; Time/Size form one ellipsizing
		// meta segment so narrow panes clip gracefully, and the
		// action buttons stay shrink-proof at the right edge.
		metaText := "Time: " + st.resp.Elapsed.Round(time.Millisecond).String() + " · Size: " + respSizeText(len(st.resp.Body), st.resp.BodyCapped)
		statusRow = statusRow.Child(statSeg("Status:", statusText, statusColor(st.resp.StatusCode, t))).
			Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().TextEllipsis().
				TooltipBuilder(ui.Tooltip(metaText)).
				Child(elements.NewText(metaText).WithTextColor(t.Dim)))
	}
	if st.resp != nil {
		statusRow = statusRow.Child(elements.NewDiv().FlexShrink(0).Child(ui.Button("api-resp-format-"+buf.Name, map[bool]string{true: "Raw", false: "Pretty"}[st.respPretty], t, false, func(win *gpui.Window) {
			update(func(s *Workspace) { st.respPretty = !st.respPretty })
			win.Refresh()
		}))).
			Child(elements.NewDiv().FlexShrink(0).Child(ui.Button("api-resp-copy-"+buf.Name, "Copy body", t, false, func(win *gpui.Window) {
				ws.copyText(string(st.resp.Body))
			})))
	}
	statusBlock = statusBlock.Child(statusRow)
	if st.resp != nil && st.resp.FinalURL != "" {
		statusBlock = statusBlock.Child(elements.NewDiv().FlexShrink(0).H(ui.Px(20)).Px(ui.DefPx(8)).OverflowHidden().WhitespaceNowrap().TextEllipsis().
			TooltipBuilder(ui.Tooltip(st.resp.FinalURL)).
			Child(elements.NewText(st.resp.FinalURL).WithTextColor(t.Dim)))
	}
	if st.resp != nil && st.resp.TLS != "" {
		statusBlock = statusBlock.Child(elements.NewDiv().FlexShrink(0).H(ui.Px(20)).Px(ui.DefPx(8)).OverflowHidden().WhitespaceNowrap().TextEllipsis().
			TooltipBuilder(ui.Tooltip(st.resp.TLS)).
			Child(elements.NewText(st.resp.TLS).WithTextColor(t.Dim)))
	}
	// Response sub-tabs (own row, shrink-proof).
	subRow := elements.NewDiv().Flex().FlexWrap().ItemsCenter().FlexShrink(0).MinH(ui.Px(28)).Gap(ui.DefPx(2)).Px(ui.DefPx(8)).Py(ui.DefPx(3))
	for _, s := range []string{"body", "headers", "cookies", "tests", "console"} {
		s := s
		active := st.respSub == s
		label := strings.Title(s)
		switch s {
		case "headers":
			if st.resp != nil && len(st.resp.Headers) > 0 {
				label = fmt.Sprintf("Headers (%d)", len(st.resp.Headers))
			}
		case "cookies":
			if st.resp != nil && len(st.resp.Cookies) > 0 {
				label = fmt.Sprintf("Cookies (%d)", len(st.resp.Cookies))
			}
		case "tests":
			if len(st.assertions) > 0 {
				label = fmt.Sprintf("Tests (%d)", len(st.assertions))
			}
		}
		labelCol := t.Dim
		borderCol := t.Surface
		if active {
			labelCol = t.Text
			borderCol = t.Accent
		}
		btn := elements.NewDiv().ID(elements.ButtonID("api-resp-" + s)).Flex().FlexShrink(0).ItemsCenter().H(ui.Px(24)).Px(ui.DefPx(8)).
			BorderB_1().BorderColor(borderCol).
			CursorPointer().WhitespaceNowrap().Child(elements.NewText(label).WithTextColor(labelCol))
		if !active {
			btn = btn.Hover(func(sr *style.StyleRefinement) { sr.BgColor(t.Surface1) })
		}
		btn = btn.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s2 *Workspace) { st.respSub = s })
			win.Refresh()
		})
		subRow = subRow.Child(btn)
	}
	statusBlock = statusBlock.Child(subRow)
	col = col.Child(statusBlock)

	if st.respSub == "tests" {
		if st.respScroll == nil {
			st.respScroll = elements.NewScrollHandle()
		}
		persistScroll(st.respScroll, &st.respTop)
		persistScrollLeft(st.respScroll, &st.respLeft)
		body := elements.NewDiv().ID(elements.ButtonID("api-resp-body")).Flex().FlexCol().Flex1().MinH_0().
			OverflowYScroll().OverflowXScroll().TrackScroll(st.respScroll).Px(ui.DefPx(8)).Py(ui.DefPx(6)).
			OnScroll(func(ev platform.ScrollEvent, win *gpui.Window) {
				delta := ev.Delta.PixelDelta(geometry.Px(20))
				dx, dy := delta.X.AsF32(), delta.Y.AsF32()
				if ev.Modifiers.Shift && dx == 0 {
					dx, dy = dy, 0 // shift+wheel pans horizontally
				}
				if dx != 0 {
					st.respLeft = max(0, st.respLeft-dx)
					st.respScroll.ScrollLeftBy(-dx)
				}
				if dy != 0 {
					st.respTop = max(0, st.respTop-dy)
					st.respScroll.ScrollTopBy(-dy)
				}
				if dx != 0 || dy != 0 {
					win.StopPropagation()
					win.Refresh()
				}
			})
		switch {
		case st.running:
			body = body.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(elements.NewText("Waiting for response…").WithTextColor(t.Dim)))
		case st.respErr != "" && st.resp == nil:
			body = body.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(elements.NewText(st.respErr).WithTextColor(t.Red)))
		default:
			if len(st.assertions) == 0 {
				body = body.Child(elements.NewText("No declarative assertions. Add some in the Tests tab.").WithTextColor(t.Dim))
			}
			for _, a := range st.assertions {
				mark := "○"
				col := t.Dim
				if a.Passed != nil && *a.Passed {
					mark = "✓"
					col = t.Green
				} else if a.Passed != nil {
					mark = "✗"
					col = t.Red
				}
				label := fmt.Sprintf("%s %s %s %s", mark, a.Kind, a.Operator, a.Value)
				if a.Header != "" {
					label += " [" + a.Header + "]"
				}
				if a.Path != "" {
					label += " " + a.Path
				}
				if a.Detail != "" {
					label += " — " + a.Detail
				}
				body = body.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().OverflowHidden().Child(elements.NewText(label).WithTextColor(col)))
			}
		}
		wrap := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().MinW_0().Relative().Child(body)
		if bar := vScrollBar("api-resp-vscroll", t, st.respScroll, &st.respTop); bar != nil {
			wrap = wrap.Child(bar)
		}
		if bar := hScrollBar("api-resp-hscroll", t, st.respScroll, &st.respLeft); bar != nil {
			wrap = wrap.Child(bar)
		}
		col = col.Child(wrap)
		return col
	}
	// Body / Headers / Cookies / Console render in a real editor
	// pane so the text is selectable (drag + Ctrl+C copies only
	// the selection) with line numbers and syntax highlighting.
	respText := ""
	respLang := "text"
	switch {
	case st.running:
		respText = "Waiting for response…"
	case st.respErr != "" && st.resp == nil:
		respText = st.respErr
	case st.respSub == "headers" && st.resp != nil:
		var sb strings.Builder
		for _, h := range st.resp.Headers {
			sb.WriteString(h.Key + ": " + h.Value + "\n")
		}
		respText = sb.String()
	case st.respSub == "cookies" && st.resp != nil:
		if len(st.resp.Cookies) == 0 {
			respText = "No cookies."
		} else {
			var sb strings.Builder
			for _, c := range st.resp.Cookies {
				sb.WriteString(c.Name + "=" + c.Value + "\n")
			}
			respText = sb.String()
		}
	case st.respSub == "console":
		respText = strings.Join(st.consoleLog, "\n")
	default:
		if st.resp != nil {
			respText = formatResponseBody(st.resp, st.respPretty)
			respLang = responseLang(st.resp)
		}
	}
	if st.respEd == nil {
		st.respEd = newBodyEditorState("response", respText, respLang)
		st.respText = respText
	} else if st.respText != respText {
		st.respText = respText
		st.respEd.buf.LangOverride = respLang
		st.respEd.buf.SelectAll()
		st.respEd.buf.Insert(respText)
		st.respEd.buf.Cursor = 0
		// Insert collapses the selection to the end of the inserted
		// text; moving only Cursor would leave Anchor at the end and
		// visually select the whole response. Collapse both ends.
		st.respEd.buf.Anchor = 0
		st.respEd.scrollF = 0
		st.respEd.scrollX = 0
	}
	vpW := ws.paneWidth() * 2 / 5
	if stacked {
		vpW = ws.paneWidth()
	} else if split > 0 {
		vpW = split
	}
	wrap := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().MinW_0().Relative().Child(renderRespPane(ws, buf, st, t, update, w, vpW))
	col = col.Child(wrap)
	return col
}

// respSizeText formats a response body size the Hoppscotch way.
func respSizeText(n int, capped bool) string {
	s := ""
	switch {
	case n < 1024:
		s = fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		s = fmt.Sprintf("%.2f KB", float64(n)/1024)
	default:
		s = fmt.Sprintf("%.2f MB", float64(n)/(1024*1024))
	}
	if capped {
		s += " (capped)"
	}
	return s
}

// statusColor returns the badge background for an HTTP status class.
func statusColor(code int, t ui.Theme) gc.Hsla {
	switch {
	case code >= 200 && code < 300:
		return t.Green.Opacity(0.30)
	case code >= 300 && code < 400:
		return t.Sky.Opacity(0.30)
	case code >= 400 && code < 500:
		return t.Yellow.Opacity(0.30)
	case code >= 500:
		return t.Red.Opacity(0.35)
	}
	return t.Surface2
}

func codeLine(s, lang string, t ui.Theme, w *gpui.Window) gpui.Element {
	// Definite measured width: the line lays out at its natural width
	// (never wraps — wrapped rows in a fixed-height list paint over
	// their neighbours), and the pane scrolls horizontally instead.
	width := measureTextWidth(w, s, true) + 16
	if lang != "" {
		runs := editor.Highlight(s, lang, editor.PaletteOfTheme(t))
		return elements.NewDiv().FlexShrink(0).W(ui.Px(width)).WhitespaceNowrap().OverflowHidden().Child(elements.NewText(s).WithRuns(runs))
	}
	return elements.NewDiv().FlexShrink(0).W(ui.Px(width)).WhitespaceNowrap().OverflowHidden().Child(ui.MonoText(s, t.Text))
}

func responseLang(resp *apiclient.Response) string {
	ct := ""
	for _, h := range resp.Headers {
		if strings.EqualFold(h.Key, "Content-Type") {
			ct = strings.ToLower(h.Value)
		}
	}
	switch {
	case strings.Contains(ct, "json"):
		return "json"
	case strings.Contains(ct, "xml") || strings.Contains(ct, "html"):
		return "xml"
	case strings.Contains(ct, "html"):
		return "html"
	}
	body := strings.TrimSpace(string(resp.Body))
	if strings.HasPrefix(body, "{") || strings.HasPrefix(body, "[") {
		return "json"
	}
	if strings.HasPrefix(body, "<") {
		return "xml"
	}
	return ""
}

func formatResponseBody(resp *apiclient.Response, pretty bool) string {
	s := string(resp.Body)
	if !pretty {
		return s
	}
	lang := responseLang(resp)
	switch lang {
	case "json":
		var out strings.Builder
		if err := jsonIndent(&out, resp.Body); err == nil {
			return out.String()
		}
	case "xml":
		return formatXML(s)
	}
	return s
}

func jsonIndent(out *strings.Builder, data []byte) error {
	var buf bytes.Buffer
	if err := json.Indent(&buf, data, "", "  "); err != nil {
		return err
	}
	out.Write(buf.Bytes())
	return nil
}

// formatXML naively indents XML by splitting on >< boundaries and
// tracking element depth (good enough for response display).
func formatXML(s string) string {
	s = strings.ReplaceAll(s, "><", ">\n<")
	lines := strings.Split(s, "\n")
	var out []string
	depth := 0
	for _, ln := range lines {
		line := strings.TrimSpace(ln)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "</") {
			depth = max(0, depth-1)
		}
		out = append(out, strings.Repeat("  ", depth)+line)
		if strings.HasPrefix(line, "<") && !strings.HasPrefix(line, "</") &&
			!strings.HasSuffix(line, "/>") && !isSelfClosingLine(line) {
			depth++
		}
	}
	return strings.Join(out, "\n")
}

func isSelfClosingLine(line string) bool {
	// <tag>text</tag> on one line: open+close balance, keep depth.
	return strings.Contains(line, "</")
}

// ---------- environment editor ----------

type envEditState struct {
	isLocal bool
	envName string
	rows    []envRow
	err     string
}

type envRow struct {
	key, val   ui.InputState
	keyF, valF gpui.FocusHandle
	secret     bool
}

func (ws *Workspace) openEnvEditor() {
	ws.ensureAPIState()
	st := &envEditState{isLocal: ws.selectedAPIEnv() == nil}
	add := func(k, v string, secret bool) {
		r := envRow{secret: secret, keyF: gpui.NewFocusHandle(), valF: gpui.NewFocusHandle()}
		r.key.Set(k)
		r.val.Set(v)
		st.rows = append(st.rows, r)
	}
	if st.isLocal {
		for k, v := range ws.api.localVars {
			add(k, v, false)
		}
		for n := range ws.api.localSecrets {
			add(n, "", true)
		}
	} else if env := ws.selectedAPIEnv(); env != nil {
		st.envName = env.Name
		for _, name := range env.SortedNames() {
			v := env.Vars[name]
			val := v.Value
			if v.Secret {
				val = "" // stored in vault; shown masked-by-blank
			}
			add(name, val, v.Secret)
		}
	}
	sortEnvRows(st.rows)
	ws.apiEnvEdit = st
}

func sortEnvRows(rows []envRow) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].key.String() < rows[j].key.String() })
}

func renderEnvEditorModal(ws *Workspace, st *envEditState, t ui.Theme, update updateFn, winW, winH float32, w *gpui.Window) []gpui.Element {
	title := "Environment Variables"
	if !st.isLocal {
		title = "Environment: " + st.envName
	} else {
		title = "Local Environment (not saved to files)"
	}
	body := func() gpui.Element {
		col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowHidden().Px(ui.DefPx(16)).Py(ui.DefPx(10)).Gap(ui.DefPx(4))
		col = col.Child(elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(6)).FlexShrink(0).
			Child(elements.NewDiv().W(ui.Px(200)).Child(elements.NewText("Name").WithTextColor(t.Dim))).
			Child(elements.NewDiv().Flex1().Child(elements.NewText("Value").WithTextColor(t.Dim))).
			Child(elements.NewDiv().W(ui.Px(90)).Child(elements.NewText("Secret").WithTextColor(t.Dim))))
		scroll := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowYScroll().Gap(ui.DefPx(4))
		for i := range st.rows {
			i := i
			r := &st.rows[i]
			secLabel := "plain"
			if r.secret {
				secLabel = "secret"
			}
			secBtn := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("env-secret-%d", i))).
				Flex().ItemsCenter().JustifyCenter().W(ui.Px(90)).H(ui.Px(24)).Rounded(ui.AbsPx(4)).CursorPointer().
				BgColor(t.Surface1).
				Child(elements.NewText(secLabel).WithTextColor(t.Text)).
				OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
					update(func(s *Workspace) {
						if cur := s.apiEnvEdit; cur != nil && i < len(cur.rows) {
							cur.rows[i].secret = !cur.rows[i].secret
						}
					})
					win.Refresh()
				})
			scroll = scroll.Child(elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(6)).
				Child(elements.NewDiv().W(ui.Px(200)).Child(ui.RenderInput(ui.InputConfig{
					ID: fmt.Sprintf("env-key-%d", i), State: &r.key, Theme: t, Focus: r.keyF,
					Update: func(f func(*ui.InputState)) { update(func(s *Workspace) { f(&r.key) }) },
				}))).
				Child(elements.NewDiv().Flex1().MinW_0().Child(ui.RenderInput(ui.InputConfig{
					ID: fmt.Sprintf("env-val-%d", i), State: &r.val, Theme: t, Placeholder: map[bool]string{true: "(vault)", false: ""}[r.secret], Focus: r.valF,
					Update: func(f func(*ui.InputState)) { update(func(s *Workspace) { f(&r.val) }) },
				}))).
				Child(secBtn).
				Child(dbIconBtn(fmt.Sprintf("env-del-%d", i), "delete", "Remove variable", t, func(win *gpui.Window) {
					update(func(s *Workspace) {
						cur := s.apiEnvEdit
						if cur != nil && i >= 0 && i < len(cur.rows) {
							cur.rows = append(cur.rows[:i], cur.rows[i+1:]...)
						}
					})
					win.Refresh()
				})))
		}
		col = col.Child(scroll)
		col = col.Child(elements.NewDiv().ID(elements.ButtonID("env-add")).Flex().ItemsCenter().Gap(ui.DefPx(4)).
			H(ui.Px(26)).Px(ui.DefPx(8)).Rounded(ui.AbsPx(4)).CursorPointer().
			Child(ui.ToolbarIcon("plus", t.Accent)).
			Child(elements.NewText("Add variable").WithTextColor(t.Accent)).
			OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
				update(func(s *Workspace) {
					cur := s.apiEnvEdit
					if cur != nil {
						cur.rows = append(cur.rows, envRow{keyF: gpui.NewFocusHandle(), valF: gpui.NewFocusHandle()})
					}
				})
				win.Refresh()
			}))
		if st.err != "" {
			col = col.Child(elements.NewText(st.err).WithTextColor(t.Red))
		}
		footer := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(8)).BorderT_1().BorderColor(t.Surface1).Py(ui.DefPx(10)).
			Child(elements.NewDiv().FlexGrow(1)).
			Child(ui.Button("env-cancel", "Cancel", t, false, func(win *gpui.Window) {
				update(func(s *Workspace) { s.apiEnvEdit = nil })
				win.Refresh()
			})).
			Child(ui.Button("env-save", "Save", t, true, func(win *gpui.Window) {
				saveEnvEditor(ws, st, update, win)
			}))
		return col.Child(footer)
	}
	return ui.RenderModal(ui.ModalConfig{
		Theme: t, Title: title, Width: 640, Height: 440,
		WindowSize: geometry.SizePixels(winW, winH),
		Focus:      ws.FocusModal,
		Body:       body,
		OnClose: func(win *gpui.Window) {
			update(func(s *Workspace) { s.apiEnvEdit = nil })
			win.Refresh()
		},
	})
}

func saveEnvEditor(ws *Workspace, st *envEditState, update updateFn, w *gpui.Window) {
	// Validate names.
	seen := map[string]bool{}
	for _, r := range st.rows {
		name := strings.TrimSpace(r.key.String())
		if name == "" && r.val.String() == "" {
			continue
		}
		if name == "" {
			st.err = "Variable name is empty"
			return
		}
		if seen[name] {
			st.err = "Duplicate variable " + name
			return
		}
		seen[name] = true
	}
	update(func(s *Workspace) {
		if st.isLocal {
			s.api.localVars = map[string]string{}
			s.api.localSecrets = map[string]bool{}
			for _, r := range st.rows {
				name := strings.TrimSpace(r.key.String())
				if name == "" {
					continue
				}
				if r.secret {
					s.api.localSecrets[name] = true
					if v := r.val.String(); v != "" {
						_ = s.dbVault().Set(apiclient.EnvironmentSecretKey(s.api.collectionName(), "Local", name), v)
					}
				} else {
					s.api.localVars[name] = r.val.String()
				}
			}
			s.saveAPILocal()
		} else {
			env := &apiclient.Environment{Name: st.envName, Vars: map[string]apiclient.Var{}}
			for _, r := range st.rows {
				name := strings.TrimSpace(r.key.String())
				if name == "" {
					continue
				}
				env.Vars[name] = apiclient.Var{Value: r.val.String(), Secret: r.secret}
			}
			dir := filepath.Join(s.api.collectionRoot, "environments")
			_ = apiclient.SaveEnvironment(dir, s.api.collectionName(), env, s.dbVault())
			s.reloadAPICollection()
		}
		s.apiEnvEdit = nil
	})
	if w != nil {
		w.Refresh()
	}
}

var _ = strconv.Itoa

// methodSelectButton replaces the kit Combobox for the HTTP method: its
// anchored dropdown paints under later siblings inside a tab, so the
// method menu opens through Flint's root popup layer instead.
func methodSelectButton(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) *elements.Div {
	method := strings.ToUpper(st.method)
	if method == "" {
		method = "GET"
	}
	return elements.NewDiv().ID(elements.ButtonID("api-method-" + buf.Name)).
		Flex().ItemsCenter().Gap(ui.DefPx(4)).FlexShrink(0).
		W(ui.Px(104)).H(ui.Px(26)).Px(ui.DefPx(8)).
		BgColor(t.EditorBg).Border_1().BorderColor(t.Surface2).Rounded(ui.AbsPx(4)).
		CursorPointer().WhitespaceNowrap().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
		Child(ui.MonoText(padMethod(method), methodColor(method, t))).
		Child(ui.ChevronIcon(t.Dim, false)).
		OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
			var items []ui.MenuItem
			for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"} {
				m := m
				items = append(items, ui.MenuItem{Label: m, HasCheck: true, Checked: m == method, Action: func() {
					update(func(s *Workspace) {
						cur := s.apiTabFor(buf)
						if cur != nil {
							cur.method = m
							cur.markDirty(buf)
						}
					})
					win.Refresh()
				}})
			}
			openContext(items, ev.Down.Position)
			win.Refresh()
		})
}

func methodColor(m string, t ui.Theme) gc.Hsla {
	switch strings.ToUpper(m) {
	case "GET":
		return t.Green
	case "POST":
		return t.Yellow
	case "PUT", "PATCH":
		return t.Peach
	case "DELETE":
		return t.Red
	}
	return t.Dim
}

func apiTabOverflowMenu(ws *Workspace, buf *editor.Buffer, update updateFn, w *gpui.Window) []ui.MenuItem {
	act := func(f func(*Workspace)) func() { return func() { update(f) } }
	path := buf.Path
	return []ui.MenuItem{
		{Label: "Rename…", Action: act(func(s *Workspace) { s.promptRenameAPIRequest(path, update, w) })},
		{Label: "Duplicate", Action: act(func(s *Workspace) {
			cur := s.apiTabFor(buf)
			if cur == nil {
				return
			}
			cur.syncToRequest()
			newPath := apiclient.UniqueRequestPath(filepath.Dir(path), cur.req.Name+" copy")
			syncReq := *cur.req
			syncReq.Name = cur.req.Name + " copy"
			if err := apiclient.SaveRequestFile(&syncReq, newPath); err == nil {
				s.reloadAPICollection()
				s.openAPIFile(newPath)
			} else {
				s.SetPromptError(err.Error())
			}
		})},
		{Label: "Delete Request…", Action: act(func(s *Workspace) {
			name := buf.Name
			s.Confirm(fmt.Sprintf("Delete request %q?", name), func(ws *Workspace) error {
				for i, b := range ws.Buffers {
					if sameFilePath(b.Path, path) {
						ws.Active = i
						ws.CloseEditor()
						break
					}
				}
				if err := os.Remove(path); err != nil {
					return err
				}
				ws.reloadAPICollection()
				return nil
			})
		})},
		{Separator: true},
		{Label: "Copy as cURL", Action: act(func(s *Workspace) {
			cur := s.apiTabFor(buf)
			if cur == nil {
				return
			}
			cur.syncToRequest()
			if out, err := apiclient.ToCurl(cur.req, s.apiScopes(cur)); err == nil {
				s.copyText(out)
			}
		})},
		{Label: "Copy URL", Action: act(func(s *Workspace) {
			if cur := s.apiTabFor(buf); cur != nil {
				s.copyText(cur.urlInput.String())
			}
		})},
	}
}

func renderAPIResponsePlaceholder(ws *Workspace, buf *editor.Buffer, st *apiTabState, t ui.Theme, update updateFn, w *gpui.Window, stacked bool, split float32) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().MinW_0().MinH_0().OverflowHidden().
		ItemsCenter().JustifyCenter().Gap(ui.DefPx(10)).BgColor(t.EditorBg)
	if stacked {
		col = col.BorderT_1().BorderColor(t.Surface2)
		if split > 0 {
			col = col.H(ui.Px(split)).FlexShrink(0)
		} else {
			col = col.FlexBasis(ui.Px(0)).FlexGrow(2)
		}
	} else {
		col = col.BorderL_1().BorderColor(t.Surface2)
		if split > 0 {
			col = col.W(ui.Px(split)).FlexShrink(0)
		} else {
			col = col.FlexBasis(ui.Px(0)).FlexGrow(2)
		}
	}
	col = col.Child(elements.NewDiv().MaxW(ui.Px(260)).Child(elements.NewText("Send the request to see the response here.").WithTextColor(t.Dim)))
	col = col.Child(ui.Button("api-placeholder-send-"+buf.Name, "Send Request", t, true, func(win *gpui.Window) {
		update(func(s *Workspace) { s.sendAPITab(buf, update, win) })
		win.Refresh()
	}))
	return col
}
