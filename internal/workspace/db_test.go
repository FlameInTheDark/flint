package workspace

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/FlameInTheDark/flint/internal/apiclient"
	"github.com/FlameInTheDark/flint/internal/database"
	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/ui"
	"github.com/FlameInTheDark/go-gpui-kit/component"
	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/keymap"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"
)

// TestDBConnectFormPerEngine verifies the engine-driven connection
// form builds the right Profile per engine (SQLite = file path only,
// Postgres = host/port/user with required validation).
func TestDBConnectFormPerEngine(t *testing.T) {
	ws := &Workspace{}

	// SQLite: file path only, no host/port/user.
	st := newDBConnectState(ws, nil)
	st.applyEngine("sqlite")
	if st.fieldText("host") != "" {
		// no host field exists; fieldText returns "" for missing keys
	}
	st.values["path"].Set("C:/data/app.db")
	st.bools["cache"] = false
	p, _, _, err := st.profileFromDialog()
	if err != nil {
		t.Fatal(err)
	}
	if p.Database != "C:/data/app.db" || p.Host != "" || p.User != "" || p.Port != 0 {
		t.Fatalf("sqlite profile = %+v", p)
	}
	if p.Engine != "sqlite" {
		t.Fatalf("engine = %q", p.Engine)
	}
	// Required path validation.
	st.values["path"].Set("")
	if _, _, _, err := st.profileFromDialog(); err == nil {
		t.Fatal("empty sqlite path must be rejected")
	}

	// Postgres: required host/user, default port seeded per engine.
	st.applyEngine("postgres")
	if got := st.fieldText("port"); got != "5432" {
		t.Fatalf("postgres port default = %q, want 5432", got)
	}
	if _, _, _, err := st.profileFromDialog(); err == nil {
		t.Fatal("empty postgres host must be rejected (required)")
	}
	st.values["host"].Set("db.internal")
	st.values["user"].Set("dev")
	st.values["database"].Set("app")
	p, password, _, err := st.profileFromDialog()
	if err != nil {
		t.Fatal(err)
	}
	if p.Host != "db.internal" || p.Port != 5432 || p.Database != "app" || p.User != "dev" {
		t.Fatalf("postgres profile = %+v", p)
	}
	_ = password

	// Switching engines carries host/user over by target.
	st.applyEngine("mysql")
	if st.fieldText("host") != "db.internal" || st.fieldText("port") != "3306" {
		t.Fatalf("engine switch carry-over wrong: host=%q port=%q", st.fieldText("host"), st.fieldText("port"))
	}

	// Elasticsearch: base URL + API key secret param.
	st.applyEngine("elasticsearch")
	st.values["url"].Set("https://es.internal:9200")
	st.pwInputs["apikey"].SetText("kid:secret")
	p, _, secretParams, err := st.profileFromDialog()
	if err != nil {
		t.Fatal(err)
	}
	if p.Host != "https://es.internal:9200" || secretParams["api_key"] != "kid:secret" {
		t.Fatalf("elastic profile = %+v secrets=%v", p, secretParams)
	}
}

// TestExplorerTabsToggle covers the right-rail explorer tabs: toggle
// opens, activates, and closes them; createAPIRequest writes the .bru
// file and opens its request tab.
func TestExplorerTabsToggle(t *testing.T) {
	ws := New("explorers")
	ws.Root = t.TempDir()

	ws.toggleDBExplorerTab(nil, nil)
	if !ws.db.panelOpen {
		t.Fatal("db right panel did not open")
	}
	ws.toggleDBExplorerTab(nil, nil) // toggle -> hide
	if ws.db.panelOpen {
		t.Fatal("db right panel did not close")
	}
	ws.toggleDBExplorerTab(nil, nil)
	if !ws.db.panelOpen {
		t.Fatal("db explorer not reopened")
	}

	ws.toggleAPIExplorerTab(nil, nil)
	if b := ws.Buf(); b == nil || b.Kind != editor.KindAPIExplorer {
		t.Fatalf("api explorer buf = %+v", b)
	}
	// The DB right panel is independent of the API tab: toggling it
	// hides/shows the panel without disturbing the active tab.
	ws.toggleDBExplorerTab(nil, nil)
	if ws.db.panelOpen {
		t.Fatal("db right panel did not hide while API tab active")
	}
	if b := ws.Buf(); b == nil || b.Kind != editor.KindAPIExplorer {
		t.Fatalf("api explorer disturbed by db toggle: %+v", b)
	}
	ws.toggleDBExplorerTab(nil, nil)
	if !ws.db.panelOpen {
		t.Fatal("db right panel did not reopen from API tab")
	}

	dir := filepath.Join(ws.Root, "api")
	req, path, err := ws.createAPIRequest(dir, "My Request")
	if err != nil {
		t.Fatal(err)
	}
	if req.Name != "My Request" || !strings.HasSuffix(path, ".api") {
		t.Fatalf("created = %+v %s", req, path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("request file not written: %v", err)
	}
	if b := ws.Buf(); b == nil || b.Kind != editor.KindAPIRequest || b.Name != "My Request" {
		t.Fatalf("request tab = %+v", b)
	}
}

// TestSQLConsoleTyping is the regression test for "can't type in the
// SQL console": dispatch real key events at the rendered console pane
// (no programmatic Insert) and require the text to land.
func TestSQLConsoleTyping(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	dbPath := filepath.Join(root, "app.db")
	hp := headless.New(geometry.SizePixels(1100, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "console typing"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("console typing")
		ws.Root = root
		p := database.Profile{ID: "lite1", Name: "Local SQLite", Engine: "sqlite", Database: dbPath}
		ws.db.profiles = []database.Profile{p}
		ws.db.loaded = true
		ws.db.loadedRoot = root
		ws.ensureDBProfiles()
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	p, _ := handle.View.Read(application.App).dbProfile("lite1")
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	update(func(s *Workspace) {
		s.connectDBProfileAsync(p, nil, w)
		s.openDBConsole(p, "main")
	})
	defer update(func(s *Workspace) { s.disconnectDBProfile(p.ID) })
	w.Draw()
	wsNow := handle.View.Read(application.App)
	buf := wsNow.Buf()
	if buf == nil || buf.Kind != editor.KindSQLConsole {
		t.Fatalf("console not active: %+v", buf)
	}
	hw := hp.LastWindow()
	typeText(hw, "SELECT 1")
	w.Draw()
	got := wsNow.Buf().Text()
	if !strings.Contains(got, "SELECT 1") {
		t.Fatalf("typing did not land in console; buffer = %q focusEditorValid=%v", got, wsNow.FocusEditor.IsValid())
	}
	update(func(s *Workspace) { s.disconnectDBProfile(p.ID) })
}

// TestBuildKitTableWidthsAndTruncation guards the grid rendering fix:
// columns size to content (emails/timestamps must not wrap inside
// 24px rows), overlong values truncate with an ellipsis instead of
// overflowing, and user-resized widths persist via the saved map.
func TestBuildKitTableWidthsAndTruncation(t *testing.T) {
	res := &database.Result{
		Columns: []database.Column{{Name: "email"}, {Name: "bio"}},
		Rows: [][]database.Value{
			{"alice@example.com", strings.Repeat("x", 200)},
			{"bob@example.com", "short"},
		},
	}
	tbl, _ := buildKitTable(res, ui.DefaultTheme(), 8, nil, nil, true)
	if w := tbl.ColumnWidth(1); w < 17*8 {
		t.Fatalf("email column width = %v, want >= %d (fits alice@example.com)", w, 17*8)
	}
	if w := tbl.ColumnWidth(2); w != 460 {
		t.Fatalf("bio column width = %v, want clamp 460", w)
	}
	_, rows := tbl.Dump()
	if len(rows) != 2 || len(rows[0]) != 3 {
		t.Fatalf("dump shape = %v", rows)
	}
	bio := rows[0][2]
	if !strings.HasSuffix(bio, "…") || len([]rune(bio)) > 60 {
		t.Fatalf("overlong cell not truncated with ellipsis: %q (%d runes)", bio, len([]rune(bio)))
	}
	if rows[0][1] != "alice@example.com" {
		t.Fatalf("email cell mangled: %q", rows[0][1])
	}
	// Saved (user-resized) widths win over content sizing.
	tbl2, _ := buildKitTable(res, ui.DefaultTheme(), 8, map[string]float32{"email": 300}, nil, true)
	if w := tbl2.ColumnWidth(1); w != 300 {
		t.Fatalf("saved width not applied: %v", w)
	}
}

// TestAPIRawBodyEditor covers the highlighted raw-body editor:
// buffer-backed editing, content-type switching (language follows),
// Format (pretty-print + error surfacing), and .bru round-trip.
func TestAPIRawBodyEditor(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	collDir := filepath.Join(root, "api")
	req := &apiclient.Request{
		Name: "Raw", Method: "POST", URL: "{{baseUrl}}/x",
		Auth: &apiclient.Auth{},
		Body: apiclient.Body{Kind: apiclient.BodyRaw, ContentType: "application/json", Content: `{"a":1}`},
	}
	path := apiclient.UniqueRequestPath(collDir, "Raw")
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		t.Fatal(err)
	}
	ws := New("api-raw-test")
	ws.Root = root
	if err := ws.loadAPICollection(collDir); err != nil {
		t.Fatal(err)
	}
	ws.openAPIFile(path)
	buf := ws.Buf()
	st := ws.apiTabFor(buf)
	if st == nil || st.bodyEd == nil || st.bodyEd.buf == nil {
		t.Fatal("raw body editor buffer missing")
	}
	if got := st.bodyEd.buf.Text(); !strings.Contains(got, `"a":1`) {
		t.Fatalf("body buffer = %q", got)
	}
	if st.bodyContentType != "application/json" || st.bodyEd.buf.LanguageOf() != "json" {
		t.Fatalf("ct/lang = %q/%q", st.bodyContentType, st.bodyEd.buf.LanguageOf())
	}
	// Format pretty-prints JSON.
	st.bodyEd.buf.SelectAll()
	st.bodyEd.buf.Insert(`{"b":2}`)
	st.formatBody()
	if st.bodyErr != "" {
		t.Fatalf("format error: %s", st.bodyErr)
	}
	if got := st.bodyEd.buf.Text(); !strings.Contains(got, "\n  \"b\": 2") {
		t.Fatalf("formatted body = %q", got)
	}
	// Invalid JSON surfaces an error and leaves text untouched.
	st.bodyEd.buf.SelectAll()
	st.bodyEd.buf.Insert(`{"bad`)
	st.formatBody()
	if st.bodyErr == "" {
		t.Fatal("invalid JSON must surface a format error")
	}
	if got := st.bodyEd.buf.Text(); got != `{"bad` {
		t.Fatalf("text changed on failed format: %q", got)
	}
	// Switch content type to XML and save: .bru must carry body:xml.
	st.bodyContentType = "application/xml"
	st.bodyEd.buf.LangOverride = langForContentType(st.bodyContentType)
	st.bodyEd.buf.SelectAll()
	st.bodyEd.buf.Insert("<root><a>1</a></root>")
	st.markDirty(buf)
	ws.saveAPITab(buf)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "body:xml") || !strings.Contains(string(data), "<root>") {
		t.Fatalf("saved .bru:\n%s", data)
	}
	if st.bodyEd.buf.LanguageOf() != "xml" {
		t.Fatalf("xml language not applied: %q", st.bodyEd.buf.LanguageOf())
	}
}

// TestAPIBodyPaneFocus is the regression test for "typing in the raw
// body lands in the URL field": click into the body editor pane and
// require both focus and typed text to be in the body.
func TestAPIBodyPaneFocus(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	collDir := filepath.Join(root, "api")
	req := &apiclient.Request{
		Name: "Raw", Method: "POST", URL: "https://example.com/x",
		Auth: &apiclient.Auth{},
		Body: apiclient.Body{Kind: apiclient.BodyRaw, ContentType: "application/json", Content: "{}"},
	}
	path := apiclient.UniqueRequestPath(collDir, "Raw")
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		t.Fatal(err)
	}
	hp := headless.New(geometry.SizePixels(1100, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "body focus"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("body focus")
		ws.Root = root
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	update(func(s *Workspace) {
		_ = s.loadAPICollection(collDir)
		s.openAPIFile(path)
		if st := s.apiTabFor(s.Buf()); st != nil {
			st.subTab = "body"
			st.bodyKind = "raw"
		}
	})
	w.Draw()
	wsNow := handle.View.Read(application.App)
	st := wsNow.apiTabFor(wsNow.Buf())
	if st == nil || st.bodyEd == nil {
		t.Fatal("no body editor state")
	}
	// Find the rendered editor pane hitbox and click into it.
	var paneHB *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "editor-pane") {
			paneHB = &w.RenderedHitboxes()[i]
			break
		}
	}
	if paneHB == nil {
		t.Fatal("editor pane hitbox not found")
	}
	hw := hp.LastWindow()
	click(hw, geometry.PointPixels(paneHB.Bounds.Origin.X.AsF32()+60, paneHB.Bounds.Origin.Y.AsF32()+30))
	w.Draw()
	if focused := w.Focused(); focused != st.bodyEd.focus {
		t.Fatalf("body pane did not take focus on click (focused=%v want bodyEd focus)", focused.IsValid())
	}
	urlBefore := st.urlInput.String()
	typeText(hw, "XYZ")
	w.Draw()
	if got := st.bodyEd.buf.Text(); !strings.Contains(got, "XYZ") {
		t.Fatalf("typed text did not land in body (body=%q url=%q)", got, st.urlInput.String())
	}
	if st.urlInput.String() != urlBefore {
		t.Fatalf("typed text leaked into URL field: %q -> %q", urlBefore, st.urlInput.String())
	}
}

// TestDatabaseSQLiteFlow drives the whole DB stack through workspace
// state (no window): connect → console execute → data tab load →
// cell edit → submit → verify on disk.
func TestDatabaseSQLiteFlow(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	dbPath := filepath.Join(root, "app.db")
	ws := New("db-test")
	ws.Root = root
	p := database.Profile{ID: "lite1", Name: "Local SQLite", Engine: "sqlite", Database: dbPath}
	ws.db.profiles = []database.Profile{p}
	ws.db.loaded = true
	ws.db.loadedRoot = root
	ws.ensureDBProfiles()

	// Connect (dispatch nil → synchronous path).
	ws.connectDBProfileAsync(p, nil, nil)
	if ws.dbSession(p.ID) == nil {
		t.Fatalf("not connected: %s", ws.db.status)
	}
	defer ws.disconnectDBProfile(p.ID) // release the file lock for TempDir cleanup
	if len(ws.db.schemas[p.ID]) == 0 {
		t.Fatal("schemas not loaded at connect")
	}

	// Console: create + insert + select in one execution.
	ws.openDBConsole(p, "main")
	buf := ws.Buf()
	if buf == nil || buf.Kind != editor.KindSQLConsole {
		t.Fatalf("console buffer = %+v", buf)
	}
	buf.SelectAll()
	buf.Insert("CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL);\nINSERT INTO users VALUES (1, 'ada'), (2, 'grace');\nSELECT id, name FROM users ORDER BY id;")
	ws.executeConsole(buf, nil, nil)
	st := ws.dbTabFor(buf)
	if st == nil || st.running {
		t.Fatalf("console state = %+v", st)
	}
	if len(st.results) != 3 {
		t.Fatalf("results = %d (%v)", len(st.results), st.messages)
	}
	last := st.results[2].result
	if last == nil || len(last.Rows) != 2 || database.FormatValue(last.Rows[1][1]) != "grace" {
		t.Fatalf("select result = %+v", last)
	}
	if len(ws.db.history[p.ID]) == 0 {
		t.Fatal("history not recorded")
	}

	// Data tab: load page, edit a cell, submit, verify.
	ws.loadDBSchemaAsync(p.ID, "main", nil, nil)
	ws.openDBObject(p, "main", "users", "table")
	dbuf := ws.Buf()
	dst := ws.dbTabFor(dbuf)
	if dst == nil {
		t.Fatal("data tab state missing")
	}
	ws.loadDBData(dbuf, nil, nil)
	if dst.loadErr != "" {
		t.Fatalf("load: %s", dst.loadErr)
	}
	if len(dst.rows) != 2 || dst.total != 2 {
		t.Fatalf("rows=%d total=%d", len(dst.rows), dst.total)
	}
	if len(dst.columns) != 2 || !dst.columns[0].PK {
		t.Fatalf("columns = %+v", dst.columns)
	}
	dst.dirtyCells[[2]int{0, 1}] = "ada lovelace"
	ws.submitDBEdits(dbuf, nil, nil)
	// submitDBEdits reloads asynchronously only with dispatch; with nil
	// dispatch it reloads synchronously via loadDBData.
	if dst.loadErr != "" {
		t.Fatalf("reload after submit: %s", dst.loadErr)
	}
	found := false
	for _, r := range dst.rows {
		if len(r) > 1 && database.FormatValue(r[1]) == "ada lovelace" {
			found = true
		}
	}
	if !found {
		t.Fatalf("edit not persisted, rows=%v", dst.rows)
	}
}

// TestColumnAlignNumericTypes locks in numeric right-alignment for
// every integer/uint/float kind drivers may return (int32 for INT4,
// uint64 for ClickHouse UInt64, ...), not just int64/float64.
func TestColumnAlignNumericTypes(t *testing.T) {
	cases := []struct {
		name string
		col  database.Column
		val  database.Value
		want string
	}{
		{"int32 value", database.Column{Name: "id"}, int32(1), "right"},
		{"int16 value", database.Column{Name: "id"}, int16(1), "right"},
		{"uint64 value", database.Column{Name: "n"}, uint64(1), "right"},
		{"float32 value", database.Column{Name: "x"}, float32(1.5), "right"},
		{"int64 value", database.Column{Name: "id"}, int64(1), "right"},
		{"text value", database.Column{Name: "name"}, "alice", ""},
		{"int4 type", database.Column{Name: "id", Type: "INT4"}, "alice", "right"},
	}
	for _, tc := range cases {
		if got := columnAlign(tc.col, [][]database.Value{{tc.val}}, 0); got != tc.want {
			t.Errorf("%s: columnAlign = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestDBGridLongHeaderTruncatesAndUpdatesLive pins two grid fixes:
// a column title longer than its (narrowed) column ellipsizes instead
// of vanishing, and body cell text re-truncates live during a grip
// drag (no mouse-up rebuild needed).
func TestDBGridLongHeaderTruncatesAndUpdatesLive(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	theme := New("gridtest").Theme()
	saved := map[string]float32{"a_very_long_column_name_here": 90}
	res := &database.Result{
		Columns: []database.Column{{Name: "a_very_long_column_name_here"}},
		Rows:    [][]database.Value{{"some quite long cell value to truncate"}},
	}
	table, cols := buildKitTable(res, theme, 7.5, saved, nil, false)
	table.Height(120).Width(400)
	drag := &dbGripDrag{col: -1}
	header := dbGridHeaderRow(cols, table, drag, "wtest", theme, func(idx int, nw float32) {
		nc := append([]component.TableColumn(nil), cols...)
		nc[idx].Width = nw
		cols = nc
		table.Columns(nc)
		saved[nc[idx].ID] = nw
		saved[nc[idx].Header] = nw
	}, nil)
	hp := headless.New(geometry.SizePixels(500, 220))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[struct{}](application, platform.WindowOptions{Title: "grid"}, func(w *gpui.Window, c *app.Context[struct{}]) struct{} { return struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return elements.NewDiv().Flex().FlexCol().Child(header).Child(table)
	})
	w.Draw()
	hw := hp.LastWindow()
	brightIn := func(x0, x1, y0, y1 int) int {
		img := hw.Image()
		n := 0
		for y := y0; y < y1 && y < img.Height; y++ {
			for x := x0; x < x1 && x < img.Width; x++ {
				i := (y*img.Width + x) * 4
				r, g, b, a := img.Pixels[i], img.Pixels[i+1], img.Pixels[i+2], img.Pixels[i+3]
				if a > 200 && r+g+b > 240 {
					n++
				}
			}
		}
		return n
	}
	// Long header at 90px: gutter (32) + row-number column (48) put the
	// cell at x=80..170. The title must ellipsize, not disappear.
	if ink := brightIn(80, 170, 0, 32); ink < 25 {
		t.Fatalf("long header ink in narrow cell = %d, want ellipsized title visible", ink)
	}
	var rowBox *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "table-row") {
			rowBox = &w.RenderedHitboxes()[i]
			break
		}
	}
	if rowBox == nil {
		t.Fatal("table body row not rendered")
	}
	bx0 := int(rowBox.Bounds.Origin.X.AsF32()) + 80
	by0 := int(rowBox.Bounds.Origin.Y.AsF32())
	bodyBefore := brightIn(bx0, bx0+170, by0, by0+26)
	// Widen live via the grip (no mouse-up yet): more cell text shows.
	var grip *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "db-grip-wtest-1") {
			grip = &w.RenderedHitboxes()[i]
			break
		}
	}
	if grip == nil {
		t.Fatal("column grip not rendered")
	}
	gc := geometry.PointPixels(grip.Bounds.Origin.X.AsF32()+grip.Bounds.Size.Width.AsF32()/2, grip.Bounds.Origin.Y.AsF32()+grip.Bounds.Size.Height.AsF32()/2)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: gc})
	hw.DispatchInput(platform.MouseMoveEvent{Position: geometry.PointPixels(gc.X.AsF32()+80, gc.Y.AsF32()), PressedButton: btnPtr(platform.ButtonLeft)})
	w.Draw()
	bodyAfter := brightIn(bx0, bx0+170, by0, by0+26)
	if bodyAfter <= bodyBefore {
		t.Fatalf("live widen did not reveal more cell text: before=%d after=%d", bodyBefore, bodyAfter)
	}
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(gc.X.AsF32()+80, gc.Y.AsF32())})
}

// TestDBTreeKeysCategoryRow is the regression test for "key #1 (id)"
// floating outside the hierarchy: the leaf key row must be preceded
// by its "keys" category row at one level up.
// kvFakeSession is a canned key-value session for KV viewer tests.
type kvFakeSession struct {
	detail  *database.KeyDetail
	queries []string
	execs   []string
	scanRes *database.Result
}

func (f *kvFakeSession) Engine() *database.EngineDef {
	return &database.EngineDef{ID: "redis", Category: database.CategoryKeyValue}
}
func (f *kvFakeSession) Ping(ctx context.Context) error { return nil }
func (f *kvFakeSession) Query(ctx context.Context, text string, maxRows int) (*database.Result, error) {
	f.queries = append(f.queries, text)
	if f.scanRes != nil && strings.HasPrefix(text, "SCAN") {
		return f.scanRes, nil
	}
	return &database.Result{IsQuery: true}, nil
}
func (f *kvFakeSession) Exec(ctx context.Context, text string) (*database.Result, error) {
	f.execs = append(f.execs, text)
	return &database.Result{}, nil
}
func (f *kvFakeSession) Schemas(ctx context.Context) ([]string, error) { return []string{"0"}, nil }
func (f *kvFakeSession) Schema(ctx context.Context, schema string) (*database.SchemaInfo, error) {
	return &database.SchemaInfo{Name: schema}, nil
}
func (f *kvFakeSession) TableDDL(ctx context.Context, schema, table string) (string, error) {
	return "", nil
}
func (f *kvFakeSession) Close() error { return nil }
func (f *kvFakeSession) KeyDetail(ctx context.Context, schema, key string) (*database.KeyDetail, error) {
	if f.detail != nil {
		cp := *f.detail
		return &cp, nil
	}
	return &database.KeyDetail{Type: "none", TTL: -2, Size: -1, Count: -1}, nil
}

func TestDBTreeKVKeyspaceGroups(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	ws := New("db-kv-tree-test")
	ws.Root = root
	p := database.Profile{ID: "redis1", Name: "Local Redis", Engine: "redis"}
	ws.db.profiles = []database.Profile{p}
	ws.db.loaded = true
	ws.db.loadedRoot = root
	ws.ensureDBProfiles()
	ws.db.sessions[p.ID] = &kvFakeSession{}
	ws.db.schemas = map[string][]string{p.ID: {"0"}}
	ws.db.schemaCache = map[string]*database.SchemaInfo{p.ID + "|0": {
		Name: "0",
		Tables: []database.TableInfo{
			{Schema: "0", Name: "queue", Kind: "list", TTL: -1},
			{Schema: "0", Name: "user", Kind: "string", TTL: 60},
			{Schema: "0", Name: "user:1:profile", Kind: "string", TTL: 120},
			{Schema: "0", Name: "user:1:settings", Kind: "string", TTL: -1},
			{Schema: "0", Name: "user:2:profile", Kind: "hash", TTL: -1},
		},
	}}
	if ws.db.expanded == nil {
		ws.db.expanded = map[string]bool{}
	}
	ws.db.expanded[p.ID] = true
	ws.db.expanded["s:"+p.ID+"|0"] = true

	find := func(rows []dbTreeRow, kind, label string) *dbTreeRow {
		for i := range rows {
			if rows[i].kind == kind && rows[i].label == label {
				return &rows[i]
			}
		}
		return nil
	}
	findName := func(rows []dbTreeRow, name string) *dbTreeRow {
		for i := range rows {
			if rows[i].kind == "table" && rows[i].name == name {
				return &rows[i]
			}
		}
		return nil
	}

	rows := ws.dbTreeRows()
	for _, r := range rows {
		if r.kind == "category" && r.label == "tables" {
			t.Fatalf("KV schema must not use the generic tables category: %+v", rows)
		}
		if r.kind == "column" {
			t.Fatalf("KV tree must not emit SQL column rows: %+v", r)
		}
	}
	// A key that is also a prefix ("user") renders as an expandable key
	// row, not a plain folder.
	userKey := findName(rows, "user")
	if userKey == nil || userKey.sub != "string · 1m" || !userKey.hasKids {
		t.Fatalf("user key-as-prefix row = %+v, want expandable key row sub='string · 1m'", userKey)
	}
	queue := findName(rows, "queue")
	if queue == nil {
		t.Fatalf("top-level key queue missing: %+v", rows)
	}
	if queue.depth != userKey.depth {
		t.Fatalf("queue depth %d != user depth %d", queue.depth, userKey.depth)
	}
	if findName(rows, "user:1:profile") != nil {
		t.Fatal("collapsed prefix leaked leaf rows")
	}

	ws.db.expanded["t:"+p.ID+"|0|user"] = true
	rows = ws.dbTreeRows()
	one := find(rows, "category", "1")
	if one == nil || one.sub != "2" {
		t.Fatalf("user:1 folder = %+v, want category sub=2", one)
	}
	two := find(rows, "category", "2")
	if two == nil || two.sub != "1" {
		t.Fatalf("user:2 folder = %+v, want category sub=1", two)
	}

	ws.db.expanded["kvf:"+p.ID+"|0|user:1"] = true
	rows = ws.dbTreeRows()
	prof := findName(rows, "user:1:profile")
	if prof == nil {
		t.Fatalf("user:1:profile leaf missing: %+v", rows)
	}
	if prof.label != "profile" || prof.sub != "string · 2m" {
		t.Fatalf("profile leaf = label %q sub %q, want profile / string · 2m", prof.label, prof.sub)
	}
	if findName(rows, "user:1:settings") == nil {
		t.Fatal("user:1:settings leaf missing")
	}
}

func TestKeyDetailResultShapes(t *testing.T) {
	colsOf := func(r *database.Result) string {
		var names []string
		for _, c := range r.Columns {
			names = append(names, c.Name)
		}
		return strings.Join(names, ",")
	}
	cases := []struct {
		name string
		d    *database.KeyDetail
		cols string
		rows int
	}{
		{"string", &database.KeyDetail{Type: "string", Str: "hello"}, "value", 1},
		{"hash", &database.KeyDetail{Type: "hash", Pairs: [][2]string{{"a", "1"}, {"b", "2"}}}, "field,value", 2},
		{"list", &database.KeyDetail{Type: "list", Elems: []string{"x", "y"}}, "#,value", 2},
		{"set", &database.KeyDetail{Type: "set", Elems: []string{"m1"}}, "value", 1},
		{"zset", &database.KeyDetail{Type: "zset", Pairs: [][2]string{{"m", "1.5"}}}, "member,score", 1},
		{"stream", &database.KeyDetail{Type: "stream", Stream: []database.StreamEntry{{ID: "1700-0", Fields: [][2]string{{"f", "v"}, {"g", "w"}}}}}, "id,field,value", 2},
		{"none", &database.KeyDetail{Type: "none"}, "value", 1},
	}
	for _, tc := range cases {
		r := keyDetailResult(tc.d)
		if got := colsOf(r); got != tc.cols {
			t.Errorf("%s cols = %q, want %q", tc.name, got, tc.cols)
		}
		if len(r.Rows) != tc.rows {
			t.Errorf("%s rows = %d, want %d (%v)", tc.name, len(r.Rows), tc.rows, r.Rows)
		}
	}
	list := keyDetailResult(&database.KeyDetail{Type: "list", Elems: []string{"x", "y"}})
	if list.Rows[1][0] != int64(1) || list.Rows[1][1] != "y" {
		t.Errorf("list row 1 = %v, want [1 y]", list.Rows[1])
	}
}

func TestDBRedisKeyTabRender(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	fake := &kvFakeSession{detail: &database.KeyDetail{
		Type: "hash", TTL: 120, Size: 2048, Count: 2,
		Pairs: [][2]string{{"name", "ada"}, {"role", "admin"}},
	}}
	hp := headless.New(geometry.SizePixels(1100, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "redis key"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("redis key")
		ws.Root = root
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	p := database.Profile{ID: "redis1", Name: "Local Redis", Engine: "redis"}
	update(func(s *Workspace) {
		s.db.profiles = []database.Profile{p}
		s.db.loaded = true
		s.db.loadedRoot = root
		s.ensureDBProfiles()
		if s.db.sessions == nil {
			s.db.sessions = map[string]database.Session{}
		}
		s.db.sessions[p.ID] = fake
		s.db.panelOpen = true
		s.db.schemas = map[string][]string{p.ID: {"0"}}
		s.db.schemaCache = map[string]*database.SchemaInfo{p.ID + "|0": {
			Name: "0",
			Tables: []database.TableInfo{
				{Schema: "0", Name: "session:abc", Kind: "string", TTL: 300},
				{Schema: "0", Name: "user:1", Kind: "hash", TTL: 120},
				{Schema: "0", Name: "user:2:profile", Kind: "string", TTL: -1},
			},
		}}
		s.db.expanded[p.ID] = true
		s.db.expanded["s:"+p.ID+"|0"] = true
		s.db.expanded["kvf:"+p.ID+"|0|user"] = true
		s.openDBObject(p, "0", "user:1", "table")
	})
	for i := 0; i < 5; i++ {
		w.Draw()
	}
	if hw := hp.LastWindow(); hw != nil {
		if png, err := hw.PNG(); err == nil {
			_ = os.MkdirAll("/tmp/render", 0o755)
			_ = os.WriteFile("/tmp/render/redis_key_tab.png", png, 0o644)
		}
	}
	wsNow := handle.View.Read(application.App)
	st := wsNow.dbTabFor(wsNow.Buf())
	if st == nil || st.mode != "key" {
		t.Fatalf("key tab state = %+v", st)
	}
	if st.keyType != "hash" || st.keyTTL != 120 || st.keyCount != 2 || len(st.rows) != 2 {
		t.Fatalf("detail = type %q ttl %d count %d rows %d", st.keyType, st.keyTTL, st.keyCount, len(st.rows))
	}
	foundFilter, foundRefresh := false, false
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "db-key-filter") {
			foundFilter = true
		}
		if strings.Contains(hb.Key, "db-key-refresh") {
			foundRefresh = true
		}
	}
	if !foundRefresh || !foundFilter {
		t.Fatalf("key tab chrome missing: refresh=%v filter=%v", foundRefresh, foundFilter)
	}
}

func TestDBRedisStringEditorRender(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	fake := &kvFakeSession{detail: &database.KeyDetail{
		Type: "string", TTL: -1, Size: 40, Count: 40,
		Str: "{\"name\": \"ada\", \"tags\": [\"go\", \"redis\"]}",
	}}
	hp := headless.New(geometry.SizePixels(1100, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "redis string editor"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("redis string editor")
		ws.Root = root
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	p := database.Profile{ID: "redis1", Name: "Local Redis", Engine: "redis"}
	var buf *editor.Buffer
	update(func(s *Workspace) {
		s.db.profiles = []database.Profile{p}
		s.db.loaded = true
		s.db.loadedRoot = root
		s.ensureDBProfiles()
		if s.db.sessions == nil {
			s.db.sessions = map[string]database.Session{}
		}
		s.db.sessions[p.ID] = fake
		s.openDBObject(p, "0", "profile", "table")
		buf = s.Buf()
	})
	for i := 0; i < 5; i++ {
		w.Draw()
	}
	wsNow := handle.View.Read(application.App)
	st := wsNow.dbTabFor(buf)
	if st == nil || st.keyEd == nil {
		t.Fatalf("string editor state = %+v", st)
	}
	if st.keyEd.buf.LangOverride != "json" {
		t.Fatalf("auto format lang = %q, want json", st.keyEd.buf.LangOverride)
	}
	foundSave, foundJSON := false, false
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "db-key-save-") {
			foundSave = true
		}
		if strings.Contains(hb.Key, "db-key-format-json-") {
			foundJSON = true
		}
	}
	if !foundSave || !foundJSON {
		t.Fatalf("string editor chrome missing: save=%v jsonFormat=%v", foundSave, foundJSON)
	}
	if hw := hp.LastWindow(); hw != nil {
		if png, err := hw.PNG(); err == nil {
			_ = os.MkdirAll("/tmp/render", 0o755)
			_ = os.WriteFile("/tmp/render/redis_string_editor.png", png, 0o644)
		}
	}

	// Edit in the code editor and save through the UI path.
	st.keyEd.buf.SelectAll()
	st.keyEd.buf.Insert("{\"name\": \"grace\"}")
	wsNow.saveKVStringValue(buf, update, w)
	for i := 0; i < 50 && len(fake.execs) == 0; i++ {
		w.Draw()
	}
	if len(fake.execs) != 1 || !strings.Contains(fake.execs[0], "SET profile") || !strings.Contains(fake.execs[0], "grace") {
		t.Fatalf("execs = %q, want one SET with the edited value", fake.execs)
	}
}

func TestRedisConsoleLineByLine(t *testing.T) {
	lines := splitRedisConsoleLines("PING\n# comment\n\nSET a 1\nSET k \"a\nb\"\nGET a\n")
	want := []string{"PING", "SET a 1", "SET k \"a\nb\"", "GET a"}
	if len(lines) != len(want) {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, lines[i], want[i])
		}
	}

	sess := &kvFakeSession{}
	views, msgs := runRedisConsole(context.Background(), sess, "PING\n# c\nGET a\n", 100)
	if len(sess.queries) != 2 || sess.queries[0] != "PING" || sess.queries[1] != "GET a" {
		t.Fatalf("queries = %q, want [PING GET a]", sess.queries)
	}
	if len(views) != 2 || len(msgs) != 2 {
		t.Fatalf("views=%d msgs=%d, want 2/2", len(views), len(msgs))
	}
}

func kvOpenTestWorkspace(t *testing.T, fake *kvFakeSession, detail *database.KeyDetail, key string) (*Workspace, *editor.Buffer, *dbTabState) {
	t.Helper()
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	ws := New("db-kv-edit-test")
	ws.Root = root
	p := database.Profile{ID: "redis1", Name: "Local Redis", Engine: "redis"}
	ws.db.profiles = []database.Profile{p}
	ws.db.loaded = true
	ws.db.loadedRoot = root
	ws.ensureDBProfiles()
	if fake != nil {
		fake.detail = detail
		ws.db.sessions[p.ID] = fake
	}
	upd := func(f func(*Workspace)) { f(ws) }
	ws.openDBObject(p, "0", key, "table")
	buf := ws.Buf()
	st := ws.dbTabFor(buf)
	if st == nil {
		t.Fatal("no db tab state")
	}
	ws.loadDBData(buf, upd, nil)
	return ws, buf, st
}

func TestKVStringEditSaveAndValidate(t *testing.T) {
	fake := &kvFakeSession{}
	ws, buf, st := kvOpenTestWorkspace(t, fake, &database.KeyDetail{
		Type: "string", TTL: -1, Size: 16, Count: 16, Str: "{\"name\":\"ada\"}",
	}, "profile")
	if st.keyType != "string" || st.keyTTL != -1 {
		t.Fatalf("detail = type %q ttl %d, want string/-1 (no-expiry sentinel)", st.keyType, st.keyTTL)
	}
	if st.keyEd == nil {
		t.Fatal("string editor not created")
	}
	upd := func(f func(*Workspace)) { f(ws) }
	st.keyEd.buf.SelectAll()
	st.keyEd.buf.Insert("{\"name\":\"grace\"}")
	ws.saveKVStringValue(buf, upd, nil)
	if len(fake.execs) != 1 || !strings.Contains(fake.execs[0], "SET profile") || !strings.Contains(fake.execs[0], "grace") {
		t.Fatalf("execs = %q, want one SET with the new value", fake.execs)
	}
	// Invalid JSON with an explicit JSON format must not execute.
	st.keyFormat = "json"
	st.keyEd.buf.SelectAll()
	st.keyEd.buf.Insert("{bad")
	ws.saveKVStringValue(buf, upd, nil)
	if len(fake.execs) != 1 {
		t.Fatalf("invalid JSON executed: %q", fake.execs)
	}
	if st.keyErr == "" {
		t.Fatal("invalid JSON produced no error message")
	}
}

func TestKVHashFieldEditSave(t *testing.T) {
	fake := &kvFakeSession{}
	ws, buf, st := kvOpenTestWorkspace(t, fake, &database.KeyDetail{
		Type: "hash", TTL: -1, Count: 1,
		Pairs: [][2]string{{"role", "admin"}},
	}, "user:1")
	upd := func(f func(*Workspace)) { f(ws) }
	openKVEdit(upd, buf, &kvEditCtx{kind: "hash", field: "role", orig: "admin", label: "field \"role\""}, "admin")
	if st.keyEdit == nil || st.keyEditEd == nil {
		t.Fatal("element editor not opened")
	}
	st.keyEditEd.buf.SelectAll()
	st.keyEditEd.buf.Insert("owner")
	ws.saveKVElementEdit(buf, upd, nil)
	if len(fake.execs) != 1 || fake.execs[0] != "HSET user:1 role owner" {
		t.Fatalf("execs = %q, want [HSET user:1 role owner]", fake.execs)
	}
}

func TestKVDeleteKeyAndGroup(t *testing.T) {
	fake := &kvFakeSession{
		scanRes: &database.Result{IsQuery: true, Rows: [][]database.Value{{"0"}, {"user:1"}, {"user:2"}}},
	}
	detail := &database.KeyDetail{Type: "string", TTL: -1, Str: "x"}
	ws, buf, _ := kvOpenTestWorkspace(t, fake, detail, "user:1")
	upd := func(f func(*Workspace)) { f(ws) }
	p, _ := ws.dbProfile("redis1")

	ws.deleteKVGroup(p, "0", "user", upd, nil)
	if len(fake.execs) != 1 || fake.execs[0] != "DEL user user:1 user:2" {
		t.Fatalf("group execs = %q, want [DEL user user:1 user:2]", fake.execs)
	}
	if ws.dbTabFor(buf) != nil {
		t.Fatal("deleted key's tab still open")
	}

	fake.execs = nil
	ws.deleteKVKeys(p, "0", []string{"session:abc"}, upd, nil)
	if len(fake.execs) != 1 || fake.execs[0] != "DEL session:abc" {
		t.Fatalf("single execs = %q, want [DEL session:abc]", fake.execs)
	}
}

func TestDBTreeKeysCategoryRow(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	dbPath := filepath.Join(root, "app.db")
	ws := New("db-tree-test")
	ws.Root = root
	p := database.Profile{ID: "lite1", Name: "Local SQLite", Engine: "sqlite", Database: dbPath}
	ws.db.profiles = []database.Profile{p}
	ws.db.loaded = true
	ws.db.loadedRoot = root
	ws.ensureDBProfiles()
	ws.connectDBProfileAsync(p, nil, nil)
	if ws.dbSession(p.ID) == nil {
		t.Fatalf("not connected: %s", ws.db.status)
	}
	defer ws.disconnectDBProfile(p.ID)

	ws.openDBConsole(p, "main")
	buf := ws.Buf()
	buf.SelectAll()
	buf.Insert("CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL);")
	ws.executeConsole(buf, nil, nil)
	ws.loadDBSchemaAsync(p.ID, "main", nil, nil)
	if ws.db.expanded == nil {
		ws.db.expanded = map[string]bool{}
	}
	tkey := "t:" + p.ID + "|main|users"
	ws.db.expanded[p.ID] = true
	ws.db.expanded["s:"+p.ID+"|main"] = true
	ws.db.expanded["c:"+p.ID+"|main|tables"] = true
	ws.db.expanded[tkey] = true
	ws.db.expanded[tkey+"|keys"] = true

	rows := ws.dbTreeRows()
	keyIx := -1
	for i, r := range rows {
		if r.kind == "key" {
			keyIx = i
			break
		}
	}
	if keyIx < 0 {
		t.Fatalf("no key leaf row in tree: %+v", rows)
	}
	if keyIx == 0 {
		t.Fatal("key leaf is the first row (no category above it)")
	}
	cat := rows[keyIx-1]
	if cat.kind != "category" || cat.label != "keys" {
		t.Fatalf("row before key leaf = %+v, want the keys category", cat)
	}
	if rows[keyIx].depth != cat.depth+1 {
		t.Fatalf("key depth %d, category depth %d", rows[keyIx].depth, cat.depth)
	}
	if rows[keyIx].sub != "(id)" {
		t.Fatalf("key sub = %q, want (id)", rows[keyIx].sub)
	}
	// Invariant: every key leaf sits directly under its category.
	for i, r := range rows {
		if r.kind == "key" && (i == 0 || rows[i-1].kind != "category" || rows[i-1].label != "keys") {
			t.Fatalf("orphan key row at %d: %+v", i, r)
		}
	}
}

// TestDBInsertRowSave drives the insert-row modal's save path: build
// the state from the loaded columns, fill one field, save, verify the
// row lands in the database and the modal state clears.
func TestDBInsertRowSave(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	dbPath := filepath.Join(root, "app.db")
	ws := New("db-insert-test")
	ws.Root = root
	p := database.Profile{ID: "lite1", Name: "Local SQLite", Engine: "sqlite", Database: dbPath}
	ws.db.profiles = []database.Profile{p}
	ws.db.loaded = true
	ws.db.loadedRoot = root
	ws.ensureDBProfiles()
	ws.connectDBProfileAsync(p, nil, nil)
	if ws.dbSession(p.ID) == nil {
		t.Fatalf("not connected: %s", ws.db.status)
	}
	defer ws.disconnectDBProfile(p.ID)

	ws.openDBConsole(p, "main")
	buf := ws.Buf()
	buf.SelectAll()
	buf.Insert("CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL);\nINSERT INTO users (name) VALUES ('ada');")
	ws.executeConsole(buf, nil, nil)

	ws.loadDBSchemaAsync(p.ID, "main", nil, nil)
	ws.openDBObject(p, "main", "users", "table")
	dbuf := ws.Buf()
	dst := ws.dbTabFor(dbuf)
	if dst == nil {
		t.Fatal("data tab state missing")
	}
	ws.loadDBData(dbuf, nil, nil)
	if len(dst.columns) != 2 {
		t.Fatalf("columns = %+v", dst.columns)
	}

	ins := ws.newDBInsertState(dbuf)
	if ins == nil {
		t.Fatal("newDBInsertState returned nil with columns loaded")
	}
	if len(ins.fields) != len(dst.columns) {
		t.Fatalf("insert fields %d, columns %d", len(ins.fields), len(dst.columns))
	}
	for i := range ins.fields {
		if ins.fields[i].col.Name == "name" {
			ins.fields[i].input.Set("grace hopper")
		}
	}
	ws.dbInsert = ins
	update := func(f func(*Workspace)) { f(ws) }
	ws.saveDBInsert(ins, update, nil)
	if ws.dbInsert != nil {
		t.Fatalf("insert modal not cleared (status=%q)", ws.db.status)
	}
	if dst.loadErr != "" {
		t.Fatalf("reload after insert: %s", dst.loadErr)
	}
	found := false
	for _, r := range dst.rows {
		if len(r) > 1 && database.FormatValue(r[1]) == "grace hopper" {
			found = true
		}
	}
	if !found {
		t.Fatalf("inserted row not found after reload, rows=%v status=%q", dst.rows, ws.db.status)
	}
}

// TestAPITabSendAndSave drives an API tab against httptest: open .bru →
// send → assertions/history → edit → save file.
func TestAPITabSendAndSave(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		w.Header().Set("X-Test", "yes")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	root := t.TempDir()
	collDir := filepath.Join(root, "api")
	req := &apiclient.Request{
		Name: "Ping", Method: "GET", URL: "{{baseUrl}}/ping",
		Auth: &apiclient.Auth{Type: apiclient.AuthBearer, Token: "tok123"},
		Assertions: []apiclient.Assertion{
			{Kind: apiclient.AssertStatus, Value: "200"},
			{Kind: apiclient.AssertHeader, Header: "X-Test"},
		},
	}
	path := apiclient.UniqueRequestPath(collDir, "Ping")
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		t.Fatal(err)
	}
	// Environment file pointing at the test server.
	env := &apiclient.Environment{Name: "Local", Vars: map[string]apiclient.Var{"baseUrl": {Value: srv.URL}}}
	if err := apiclient.SaveEnvironment(filepath.Join(collDir, "environments"), "api", env, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(collDir, "environments", "Local.api")); err != nil {
		t.Fatal(err)
	}

	ws := New("api-test")
	ws.Root = root
	if err := ws.loadAPICollection(collDir); err != nil {
		t.Fatal(err)
	}
	ws.api.envName = "Local"
	ws.openAPIFile(path)
	buf := ws.Buf()
	if buf == nil || buf.Kind != editor.KindAPIRequest {
		t.Fatalf("api buffer = %+v", buf)
	}
	st := ws.apiTabFor(buf)
	if st == nil {
		t.Fatal("api tab state missing")
	}
	ws.sendAPITab(buf, nil, nil)
	if st.respErr != "" {
		t.Fatalf("send error: %s", st.respErr)
	}
	if st.resp == nil || st.resp.StatusCode != 200 || gotPath != "/ping" || gotAuth != "Bearer tok123" {
		t.Fatalf("exchange: resp=%+v path=%s auth=%s", st.resp, gotPath, gotAuth)
	}
	for _, a := range st.assertions {
		if a.Passed == nil || !*a.Passed {
			t.Errorf("assertion %+v failed: %s", a, a.Detail)
		}
	}
	if len(ws.api.history) == 0 {
		t.Fatal("history not recorded")
	}

	// Edit URL (marks dirty like the UI inputs do) and save.
	st.urlInput.Set("{{baseUrl}}/pong")
	st.markDirty(buf)
	ws.saveAPITab(buf)
	if st.dirty || buf.Dirty {
		t.Fatal("tab still dirty after save")
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "/pong") {
		t.Fatalf("saved .bru does not contain edit: %v\n%s", err, data)
	}
}

// TestAPIScriptsRunOnSend drives the JS script pipeline end to end:
// pre-request vars.set feeds {{route}} expansion, post-response
// vars.set persists as a post-response var, tests-script test()
// results land in the tab assertions, and the Scripts sub-tabs render.
func TestAPIScriptsRunOnSend(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	var gotPath, gotScriptHeader, gotCollHeader string
	var sawScripted, sawExtra bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.URL.Path == "/scripted" {
			gotScriptHeader = r.Header.Get("X-Script")
			gotCollHeader = r.Header.Get("X-Coll")
		}
		sawScripted = sawScripted || r.URL.Path == "/scripted"
		sawExtra = sawExtra || r.URL.Path == "/extra"
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"token":"abc123"}`))
	}))
	defer srv.Close()

	root := t.TempDir()
	collDir := filepath.Join(root, "api")
	req := &apiclient.Request{
		Name: "Scripted", Method: "GET", URL: "{{baseUrl}}/{{route}}",
		ScriptPreRequest:   `request.setHeader("X-Script", "yes"); vars.set("route", "scripted"); console.log("pre", vars.get("route"))`,
		ScriptPostResponse: `console.log("post-token", response.body().token); vars.set("session", response.body().token)`,
		Tests:              `test("status ok", function() { expect(response.status()).to.equal(200) }); test("token ok", function() { expect(response.body().token).to.equal("abc123") }); const extra = sendRequest({url: vars.get("baseUrl") + "/extra"}); test("extra call", function() { expect(extra.status).to.equal(200) }); test("collection post var", function() { expect(vars.get("collVar")).to.equal("ok") })`,
	}
	path := apiclient.UniqueRequestPath(collDir, "Scripted")
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		t.Fatal(err)
	}
	env := &apiclient.Environment{Name: "Local", Vars: map[string]apiclient.Var{"baseUrl": {Value: srv.URL}}}
	if err := apiclient.SaveEnvironment(filepath.Join(collDir, "environments"), "api", env, nil); err != nil {
		t.Fatal(err)
	}

	// Collection-level inherited scripts live in collection.api.
	collAPI := "script:pre-request {\nrequest.setHeader(\"X-Coll\", \"yes\")\n}\n\nscript:post-response {\nvars.set(\"collVar\", \"ok\")\n}\n"
	if err := os.WriteFile(filepath.Join(collDir, "collection.api"), []byte(collAPI), 0o644); err != nil {
		t.Fatal(err)
	}

	ws := New("api-scripts-test")
	ws.Root = root
	if err := ws.loadAPICollection(collDir); err != nil {
		t.Fatal(err)
	}
	ws.api.envName = "Local"
	ws.openAPIFile(path)
	buf := ws.Buf()
	if buf == nil || buf.Kind != editor.KindAPIRequest {
		t.Fatalf("api buffer = %+v", buf)
	}
	st := ws.apiTabFor(buf)
	if st == nil {
		t.Fatal("api tab state missing")
	}
	if st.scriptPreEd == nil || st.scriptPostEd == nil || st.testsEd == nil {
		t.Fatal("script editors not created")
	}
	if !strings.Contains(st.scriptPreEd.text(), "vars.set") || !strings.Contains(st.scriptPostEd.text(), "response.body()") || !strings.Contains(st.testsEd.text(), "test(") {
		t.Fatalf("script editors not loaded from file: pre=%q post=%q tests=%q", st.scriptPreEd.text(), st.scriptPostEd.text(), st.testsEd.text())
	}

	ws.sendAPITab(buf, nil, nil)
	if st.respErr != "" {
		t.Fatalf("send error: %s", st.respErr)
	}
	if !sawScripted {
		t.Fatalf("pre-request script did not feed URL expansion: last path=%q", gotPath)
	}
	if gotScriptHeader != "yes" {
		t.Fatalf("request.setHeader did not apply: X-Script=%q", gotScriptHeader)
	}
	if gotCollHeader != "yes" {
		t.Fatalf("collection pre-request script did not apply: X-Coll=%q", gotCollHeader)
	}
	if !sawExtra {
		t.Fatal("tests-script sendRequest did not call /extra")
	}
	foundSession := false
	for _, kv := range st.req.VarsPostResponse {
		if kv.Key == "session" && kv.Value == "abc123" && kv.Enabled {
			foundSession = true
		}
	}
	if !foundSession {
		t.Fatalf("post-response vars.set not persisted: %+v", st.req.VarsPostResponse)
	}
	scriptTests := 0
	for _, a := range st.assertions {
		if a.Kind == "script" {
			scriptTests++
			if a.Passed == nil || !*a.Passed {
				t.Errorf("script test %q failed: %s", a.Value, a.Detail)
			}
		}
	}
	if scriptTests != 4 {
		t.Fatalf("script test assertions = %d, want 4 (all: %+v)", scriptTests, st.assertions)
	}
	joinedLog := strings.Join(st.consoleLog, "\n")
	if !strings.Contains(joinedLog, "pre scripted") {
		t.Fatalf("console log missing pre-script output: %q", joinedLog)
	}
	// Chronological order: request line, pre-request logs, response
	// line, post-response logs (a merged append used to put the
	// pre-request logs after the response line).
	iReq := strings.Index(joinedLog, "> GET")
	iPre := strings.Index(joinedLog, "pre scripted")
	iResp := strings.Index(joinedLog, "< 200")
	iPost := strings.Index(joinedLog, "post-token")
	if !(iReq >= 0 && iReq < iPre && iPre < iResp && iResp < iPost) {
		t.Fatalf("console order wrong (req=%d pre=%d resp=%d post=%d):\n%s", iReq, iPre, iResp, iPost, joinedLog)
	}
	// Post-response script vars (request + collection) persist into the saved file.
	ws.saveAPITab(buf)
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "session") || !strings.Contains(string(saved), "collVar") {
		t.Fatalf("saved request missing script post-response vars:\n%s", saved)
	}

	// The Scripts & Tests view renders its four sub-tab buttons.
	hp := headless.New(geometry.SizePixels(1000, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "api scripts tabs"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		w2 := New("api scripts tabs")
		w2.Root = root
		return *w2
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	update(func(s *Workspace) {
		_ = s.loadAPICollection(collDir)
		s.openAPIFile(path)
		if st2 := s.apiTabFor(s.Buf()); st2 != nil {
			st2.subTab = "scripts"
		}
	})
	w.Draw()
	w.Draw()
	wants := []string{"api-script-tab-pre", "api-script-tab-post", "api-script-tab-tests", "api-script-tab-assertions"}
	found := map[string]bool{}
	for _, hb := range w.RenderedHitboxes() {
		for _, want := range wants {
			if strings.Contains(hb.Key, want) {
				found[want] = true
			}
		}
	}
	for _, want := range wants {
		if !found[want] {
			t.Errorf("scripts sub-tab %q not rendered", want)
		}
	}
}

// TestDatabaseAndAPIScenesRender is a headless smoke test: the Database
// panel, a console tab with results, a data tab grid, and an API
// request tab all render inside the real Workspace.Render without
// panicking (kit Table/TextArea/Combobox inside Flint's tree).
func TestDatabaseAndAPIScenesRender(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	dbPath := filepath.Join(root, "app.db")
	collDir := filepath.Join(root, "api")
	req := &apiclient.Request{Name: "Ping", Method: "GET", URL: "https://example.com/ping", Auth: &apiclient.Auth{}}
	apiPath := apiclient.UniqueRequestPath(collDir, "Ping")
	if err := apiclient.SaveRequestFile(req, apiPath); err != nil {
		t.Fatal(err)
	}

	hp := headless.New(geometry.SizePixels(1100, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "db/api scenes"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("db/api scenes")
		ws.Root = root
		ws.tools.rail = true
		p := database.Profile{ID: "lite1", Name: "Local SQLite", Engine: "sqlite", Database: dbPath}
		ws.db.profiles = []database.Profile{p}
		ws.db.loaded = true
		ws.db.loadedRoot = root
		ws.ensureDBProfiles()
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	ws0 := handle.View.Read(application.App)
	p, _ := ws0.dbProfile("lite1")
	// No SetEnv/dispatch wiring: every DB path falls back to its
	// synchronous branch, which is exactly what this scene exercises.
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})

	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	// Open console + execute (sync via direct call inside update).
	update(func(s *Workspace) {
		s.connectDBProfileAsync(p, nil, w)
		s.openDBConsole(p, "main")
		b := s.Buf()
		if b == nil {
			t.Fatal("console tab did not open")
		}
		b.SelectAll()
		b.Insert("CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT);\nINSERT INTO t VALUES (1, 'x');\nSELECT * FROM t;")
		s.executeConsole(b, nil, w)
		s.openDBObject(p, "main", "t", "table")
		s.loadDBData(s.Buf(), nil, w)
	})
	w.Draw()
	w.Draw()
	if img := hp.LastWindow().Image(); img == nil || len(img.Pixels) == 0 {
		t.Fatal("blank frame after DB tabs")
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "db_data_tab.png"), png, 0o644)
		}
	}

	// API panel + request tab.
	update(func(s *Workspace) {
		_ = s.loadAPICollection(collDir)
		s.openAPIFile(apiPath)
		s.api.history = []apiclient.HistoryEntry{
			{Method: "GET", URL: "https://jsonplaceholder.typicode.com/posts/1", StatusCode: 200, DurationMs: 120},
			{Method: "POST", URL: "https://jsonplaceholder.typicode.com/posts", StatusCode: 201, DurationMs: 45},
			{Method: "GET", URL: "https://jsonplaceholder.typicode.com/posts/9999", StatusCode: 404, DurationMs: 80},
			{Method: "DELETE", URL: "https://jsonplaceholder.typicode.com/posts/1", Error: "dial tcp: timeout"},
		}
		// Raw body editor with sample JSON for the screenshot hook.
		if st := s.apiTabFor(s.Buf()); st != nil {
			st.subTab = "body"
			st.bodyKind = "raw"
			st.bodyContentType = "application/json"
			if st.bodyEd != nil && st.bodyEd.buf != nil {
				st.bodyEd.buf.LangOverride = "json"
				st.bodyEd.buf.SelectAll()
				st.bodyEd.buf.Insert("{\n  \"userId\": 1,\n  \"title\": \"sunt aut facere repellat\"\n}")
			}
		}
	})
	w.Draw()
	w.Draw()
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "api_raw_body.png"), png, 0o644)
		}
	}
	if img := hp.LastWindow().Image(); img == nil || len(img.Pixels) == 0 {
		t.Fatal("blank frame after API tab")
	}
	// Database panel as left tool.
	update(func(s *Workspace) {
		s.loadDBSchemaAsync(p.ID, "main", nil, w)
		if s.db.expanded == nil {
			s.db.expanded = map[string]bool{}
		}
		tkey := "t:" + p.ID + "|main|t"
		s.db.expanded[p.ID] = true
		s.db.expanded["s:"+p.ID+"|main"] = true
		s.db.expanded["c:"+p.ID+"|main|tables"] = true
		s.db.expanded[tkey] = true
		s.db.expanded[tkey+"|keys"] = true
		s.toggleDBExplorerTab(nil, w)
	})
	w.Draw()
	w.Draw()
	if img := hp.LastWindow().Image(); img == nil || len(img.Pixels) == 0 {
		t.Fatal("blank frame after DB panel")
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "db_panel.png"), png, 0o644)
		}
	}
	// Connect dialog renders.
	update(func(s *Workspace) { s.dbConnect = newDBConnectState(s, nil) })
	w.Draw()
	if img := hp.LastWindow().Image(); img == nil || len(img.Pixels) == 0 {
		t.Fatal("blank frame after connect dialog")
	}
	// Engine dropdown: the Flint popup layer must open ABOVE the modal
	// (kit Select's anchored popup painted under later fields) and the
	// pick must land.
	{
		hw := hp.LastWindow()
		centerOf := func(key string) (geometry.Point[geometry.Pixels], bool) {
			for _, hb := range w.RenderedHitboxes() {
				if hb.Key == key {
					return geometry.PointPixels(hb.Bounds.Origin.X.AsF32()+hb.Bounds.Size.Width.AsF32()/2, hb.Bounds.Origin.Y.AsF32()+hb.Bounds.Size.Height.AsF32()/2), true
				}
			}
			return geometry.Point[geometry.Pixels]{}, false
		}
		clickAt := func(p geometry.Point[geometry.Pixels]) {
			hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: p})
			hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: p})
		}
		pos, ok := centerOf("n:btn-dbconn-engine")
		if !ok {
			t.Fatal("engine selector button missing")
		}
		clickAt(pos)
		w.Draw()
		// Find MySQL's index in the sorted engine list = menu item index.
		myIdx := -1
		for i, e := range database.Engines() {
			if e.ID == "mysql" {
				myIdx = i
			}
		}
		itemPos, ok := centerOf("n:btn-menu-item-" + strconv.Itoa(myIdx))
		if !ok {
			t.Fatal("engine dropdown did not open above the dialog")
		}
		clickAt(itemPos)
		w.Draw()
		wsNow := handle.View.Read(application.App)
		if wsNow.dbConnect == nil || wsNow.dbConnect.engineID != "mysql" {
			t.Fatalf("engine pick did not apply: %+v", wsNow.dbConnect)
		}
		// Bottom panel is open underneath (toggled before the dialog).
		if !wsNow.db.panelOpen {
			t.Fatal("database right panel not open")
		}
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "db_connect_mysql.png"), png, 0o644)
		}
	}
	// SQLite form (file path only, no host/user) renders too.
	update(func(s *Workspace) {
		if s.dbConnect != nil {
			s.dbConnect.applyEngine("sqlite")
		}
	})
	w.Draw()
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "db_connect_sqlite.png"), png, 0o644)
		}
	}
	// API explorer tab (tree + redesigned detail/history) renders.
	update(func(s *Workspace) {
		s.dbConnect = nil
		s.toggleAPIExplorerTab(update, w)
	})
	w.Draw()
	w.Draw()
	if img := hp.LastWindow().Image(); img == nil || len(img.Pixels) == 0 {
		t.Fatal("blank frame after API explorer")
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "api_explorer.png"), png, 0o644)
		}
	}
	update(func(s *Workspace) { s.disconnectDBProfile(p.ID) })
	_ = io.Discard
}

// TestAPIResponseLayoutToggle toggles the response pane between
// side-by-side and stacked and drags both splitters.
func TestAPIResponseLayoutToggle(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	collDir := filepath.Join(root, "api")
	req := &apiclient.Request{
		Name: "Ping", Method: "GET", URL: "https://example.com/ping",
		Auth: &apiclient.Auth{},
	}
	path := apiclient.UniqueRequestPath(collDir, "Ping")
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		t.Fatal(err)
	}
	hp := headless.New(geometry.SizePixels(1100, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "layout"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("layout")
		ws.Root = root
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	update(func(s *Workspace) {
		_ = s.loadAPICollection(collDir)
		s.openAPIFile(path)
	})
	w.Draw()
	wsNow := handle.View.Read(application.App)
	st := wsNow.apiTabFor(wsNow.Buf())
	if st == nil {
		t.Fatal("no api tab state")
	}
	hw := hp.LastWindow()
	find := func(substr string) (geometry.Point[geometry.Pixels], bool) {
		for _, hb := range w.RenderedHitboxes() {
			if strings.Contains(hb.Key, substr) {
				return geometry.PointPixels(hb.Bounds.Origin.X.AsF32()+hb.Bounds.Size.Width.AsF32()/2, hb.Bounds.Origin.Y.AsF32()+hb.Bounds.Size.Height.AsF32()/2), true
			}
		}
		return geometry.Point[geometry.Pixels]{}, false
	}
	clickAt := func(p geometry.Point[geometry.Pixels]) {
		hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: p})
		hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: p})
	}
	drag := func(from geometry.Point[geometry.Pixels], dx, dy float32) {
		hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: from})
		hw.DispatchInput(platform.MouseMoveEvent{
			Position:      geometry.PointPixels(from.X.AsF32()+dx, from.Y.AsF32()+dy),
			PressedButton: btnPtr(platform.ButtonLeft),
		})
		hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(from.X.AsF32()+dx, from.Y.AsF32()+dy)})
	}
	layoutPt, ok := find("api-layout-")
	if !ok {
		t.Fatal("layout toggle button not found")
	}
	clickAt(layoutPt)
	w.Draw()
	if st.respLayout != "stacked" {
		t.Fatalf("layout after toggle = %q, want stacked", st.respLayout)
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "api_stacked.png"), png, 0o644)
		}
	}
	gripPt, ok := find("api-split-grip-")
	if !ok {
		t.Fatal("stacked split grip not found")
	}
	drag(gripPt, 0, -70) // drag up: response grows
	w.Draw()
	if st.respSplitStacked < 150 {
		t.Fatalf("stacked split did not grow on drag: %.1f", st.respSplitStacked)
	}
	layoutPt, ok = find("api-layout-")
	if !ok {
		t.Fatal("layout toggle button not found (2)")
	}
	clickAt(layoutPt)
	w.Draw()
	if st.respLayout != "side" {
		t.Fatalf("layout after second toggle = %q, want side", st.respLayout)
	}
	gripPt, ok = find("api-split-grip-")
	if !ok {
		t.Fatal("side split grip not found")
	}
	drag(gripPt, -60, 0) // drag left: response grows
	w.Draw()
	if st.respSplitSide < 280 {
		t.Fatalf("side split did not grow on drag: %.1f", st.respSplitSide)
	}
}

// TestDBPlusMenuSubmenu verifies the IntelliJ-style "+" menu: the
// engines live in a Data Source submenu with icons, hovering the
// parent opens the submenu panel, and picking an engine opens the
// connect dialog for it.
func TestDBPlusMenuSubmenu(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	hp := headless.New(geometry.SizePixels(1100, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "submenu"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("submenu")
		ws.Root = root
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	wsNow := handle.View.Read(application.App)
	menu := dbNewDataSourceMenu(wsNow, update, nil)
	var dsIdx = -1
	var sqliteSubIx = -1
	for i, it := range menu {
		if it.Label == "Data Source" {
			dsIdx = i
			if len(it.Sub) != len(database.Engines()) {
				t.Fatalf("Data Source submenu has %d items, want %d engines", len(it.Sub), len(database.Engines()))
			}
			for j, sub := range it.Sub {
				if sub.Icon == "" {
					t.Fatalf("engine submenu item %q has no icon", sub.Label)
				}
				if sub.Label == "SQLite" {
					sqliteSubIx = j
				}
			}
		}
	}
	if dsIdx < 0 || sqliteSubIx < 0 {
		t.Fatalf("Data Source submenu not found (ds=%d sqlite=%d)", dsIdx, sqliteSubIx)
	}
	if menu[0].Icon == "" {
		t.Fatal("Query Console item has no icon")
	}
	update(func(s *Workspace) {
		s.Popup = &ui.PopupState{Items: menu, X: 120, Y: 120, Hover: -1, SubFor: -1, SubHover: -1}
	})
	w.Draw()
	hw := hp.LastWindow()
	centerOf := func(substr string) (geometry.Point[geometry.Pixels], bool) {
		for _, hb := range w.RenderedHitboxes() {
			if strings.Contains(hb.Key, substr) {
				return geometry.PointPixels(hb.Bounds.Origin.X.AsF32()+hb.Bounds.Size.Width.AsF32()/2, hb.Bounds.Origin.Y.AsF32()+hb.Bounds.Size.Height.AsF32()/2), true
			}
		}
		return geometry.Point[geometry.Pixels]{}, false
	}
	parentPt, ok := centerOf("menu-item-" + strconv.Itoa(dsIdx))
	if !ok {
		t.Fatal("Data Source menu row not found")
	}
	hw.DispatchInput(platform.MouseMoveEvent{Position: parentPt})
	w.Draw()
	wsNow = handle.View.Read(application.App)
	if wsNow.Popup == nil || wsNow.Popup.SubFor != dsIdx {
		t.Fatalf("hover did not open submenu: popup=%+v", wsNow.Popup)
	}
	subPt, ok := centerOf("menu-sub-item-" + strconv.Itoa(sqliteSubIx))
	if !ok {
		t.Fatal("engine submenu row not rendered after hover")
	}
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: subPt})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: subPt})
	w.Draw()
	wsNow = handle.View.Read(application.App)
	if wsNow.dbConnect == nil {
		t.Fatal("picking SQLite did not open the connect dialog")
	}
	if wsNow.dbConnect.engineID != "sqlite" {
		t.Fatalf("connect dialog engine = %q, want sqlite", wsNow.dbConnect.engineID)
	}
	if wsNow.Popup != nil {
		t.Fatal("popup did not close after submenu pick")
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "db_plus_submenu.png"), png, 0o644)
		}
	}
	// Profile context menu (IntelliJ layout) opens its New submenu.
	update(func(s *Workspace) {
		s.dbConnect = nil
		s.db.profiles = []database.Profile{{ID: "pg1", Name: "postgres@localhost", Engine: "postgres", Host: "localhost"}}
		s.db.loaded = true
	})
	wsNow = handle.View.Read(application.App)
	pItems := dbRowContext(wsNow, dbTreeRow{kind: "profile", profileID: "pg1"}, update, nil)
	newIx := -1
	for i, it := range pItems {
		if it.Label == "New" {
			newIx = i
			if len(it.Sub) != 2 {
				t.Fatalf("profile New submenu has %d items, want 2", len(it.Sub))
			}
		}
	}
	if newIx < 0 {
		t.Fatal("profile menu has no New submenu")
	}
	update(func(s *Workspace) {
		s.Popup = &ui.PopupState{Items: pItems, X: 300, Y: 150, Hover: -1, SubFor: -1, SubHover: -1}
	})
	w.Draw()
	if pt, ok := centerOf("menu-item-" + strconv.Itoa(newIx)); ok {
		hw.DispatchInput(platform.MouseMoveEvent{Position: pt})
		w.Draw()
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "db_profile_menu.png"), png, 0o644)
		}
	}
}

// TestAPIEmptyCollectionState verifies the no-collection empty state:
// centered call-to-action rows are present and the tree actions
// (New Request / Folder / Import / Run All / filter) stay hidden
// until a collection is opened.
func TestAPIEmptyCollectionState(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	hp := headless.New(geometry.SizePixels(900, 650))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "api empty"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("api empty")
		ws.Root = t.TempDir()
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	update(func(s *Workspace) { s.toggleAPIExplorerTab(update, w) })
	w.Draw()
	w.Draw()
	has := func(substr string) bool {
		for _, hb := range w.RenderedHitboxes() {
			if strings.Contains(hb.Key, substr) {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"api-empty-open", "api-empty-new", "api-empty-import"} {
		if !has(want) {
			t.Fatalf("empty state missing %q", want)
		}
	}
	for _, notWant := range []string{"api-new-request", "api-new-folder", "api-filter"} {
		if has(notWant) {
			t.Fatalf("tree action %q visible with no collection open", notWant)
		}
	}
	if img := hp.LastWindow().Image(); img == nil || len(img.Pixels) == 0 {
		t.Fatal("blank frame")
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "api_empty.png"), png, 0o644)
		}
	}
}

// TestAPIResponseSelectableText verifies the response viewer is a
// real editor pane: headers text syncs into its buffer, a drag
// selects a range (so Ctrl+C copies only the selection), and the
// Copy body action stays reachable in a narrow pane.
func TestAPIResponseSelectableText(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	collDir := filepath.Join(root, "api")
	req := &apiclient.Request{Name: "Ping", Method: "GET", URL: "https://example.com/ping", Auth: &apiclient.Auth{}}
	path := apiclient.UniqueRequestPath(collDir, "Ping")
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		t.Fatal(err)
	}
	hp := headless.New(geometry.SizePixels(900, 650))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "resp select"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("resp select")
		ws.Root = root
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	update(func(s *Workspace) {
		_ = s.loadAPICollection(collDir)
		s.openAPIFile(path)
	})
	var headers []apiclient.KV
	for i := 0; i < 40; i++ {
		headers = append(headers, apiclient.KV{Key: "X-Header-" + strconv.Itoa(i), Value: strings.Repeat("value-", 10) + strconv.Itoa(i)})
	}
	update(func(s *Workspace) {
		st := s.apiTabFor(s.Buf())
		if st == nil {
			return
		}
		st.respSub = "headers"
		st.resp = &apiclient.Response{
			StatusCode: 200, Status: "200 OK",
			Headers: headers,
			Body:    []byte("{}"),
		}
	})
	w.Draw()
	w.Draw()
	wsNow := handle.View.Read(application.App)
	st := wsNow.apiTabFor(wsNow.Buf())
	if st == nil {
		t.Fatal("no api tab state")
	}
	if st.respEd == nil || st.respEd.buf == nil {
		t.Fatal("response editor buffer not created")
	}
	body := st.respEd.buf.Text()
	if !strings.Contains(body, "X-Header-0: ") || !strings.Contains(body, "X-Header-39: ") {
		t.Fatalf("response buffer missing headers, first 120: %q", body[:min(120, len(body))])
	}
	// A synced response must start unselected: regression check for
	// Cursor being moved to 0 while Anchor stayed at the end of
	// the inserted text (whole-response highlight on open).
	if selLo, selHi := st.respEd.buf.Selection(); selLo != 0 || selHi != 0 || st.respEd.buf.HasSelection() {
		t.Fatalf("fresh response unexpectedly has selection %d..%d", selLo, selHi)
	}
	var pane *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "editor-pane") {
			pane = &w.RenderedHitboxes()[i]
			break
		}
	}
	if pane == nil {
		t.Fatal("response editor pane not rendered")
	}
	hw := hp.LastWindow()
	x0 := pane.Bounds.Origin.X.AsF32() + 70
	y0 := pane.Bounds.Origin.Y.AsF32() + 26
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(x0, y0)})
	hw.DispatchInput(platform.MouseMoveEvent{Position: geometry.PointPixels(x0+120, y0), PressedButton: btnPtr(platform.ButtonLeft)})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(x0+120, y0)})
	w.Draw()
	lo, hi := st.respEd.buf.Selection()
	if hi <= lo {
		t.Fatalf("drag did not select response text: selection %d..%d", lo, hi)
	}
	if sel := st.respEd.buf.SelectedText(); sel == "" || !strings.Contains(body, sel) {
		t.Fatalf("SelectedText %q is not a slice of the response", sel)
	}
	// The response viewer is read-only: typing must not change its
	// text (selection above still works).
	hw.DispatchInput(platform.KeyDownEvent{Keystroke: keymap.Keystroke{Key: "x", KeyChar: "x"}})
	w.Draw()
	if st.respEd.buf.Text() != body {
		t.Fatalf("typing edited the read-only response body: %q", st.respEd.buf.Text())
	}
	foundCopy := false
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "api-resp-copy-") {
			foundCopy = true
			break
		}
	}
	if !foundCopy {
		t.Fatal("copy-body action not reachable in narrow pane")
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "api_resp_headers.png"), png, 0o644)
		}
	}
}

// TestAPIAutoDetectCollection verifies a .flint/api collection in
// the project root loads automatically, while a bare api/ folder
// without .bru files is ignored.
func TestAPIAutoDetectCollection(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	collDir := filepath.Join(root, ".flint", "api")
	req := &apiclient.Request{Name: "Ping", Method: "GET", URL: "https://example.com/ping", Auth: &apiclient.Auth{}}
	path := apiclient.UniqueRequestPath(collDir, "Ping")
	if err := apiclient.SaveRequestFile(req, path); err != nil {
		t.Fatal(err)
	}
	ws := New("autodetect")
	ws.Root = root
	ws.ensureAPIAutoCollection()
	if ws.api.collection == nil {
		t.Fatal("collection in .flint/api was not auto-detected")
	}
	if ws.api.collectionRoot != collDir {
		t.Fatalf("collectionRoot = %q, want %q", ws.api.collectionRoot, collDir)
	}
	// A bare api/ folder without .bru files must not be picked up.
	root2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root2, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	ws2 := New("autodetect-empty")
	ws2.Root = root2
	ws2.ensureAPIAutoCollection()
	if ws2.api.collection != nil {
		t.Fatal("empty api/ folder was auto-loaded as a collection")
	}
}

// TestDBHorizontalPanAndGridColumnResize is the regression test for
// the dead horizontal pans (stored-left re-anchor rolled every pan
// back to 0) and for invisible/unusable grid column grips: a grip
// drag widens the column, shift+wheel pans the DB tree and the grid.
func TestDBHorizontalPanAndGridColumnResize(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	dbPath := filepath.Join(root, "app.db")
	hp := headless.New(geometry.SizePixels(1100, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "probe"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("probe")
		ws.Root = root
		ws.tools.rail = true
		p := database.Profile{ID: "lite1", Name: "Local SQLite", Engine: "sqlite", Database: dbPath}
		ws.db.profiles = []database.Profile{p}
		ws.db.loaded = true
		ws.db.loadedRoot = root
		ws.ensureDBProfiles()
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	ws0 := handle.View.Read(application.App)
	p, _ := ws0.dbProfile("lite1")
	update(func(s *Workspace) {
		s.connectDBProfileAsync(p, nil, w)
		s.openDBConsole(p, "main")
		b := s.Buf()
		b.SelectAll()
		b.Insert("CREATE TABLE wide_table (id INTEGER PRIMARY KEY, name TEXT, email TEXT);\nINSERT INTO wide_table VALUES (1, 'a very long name value here', 'someone@somewhere.example.com'), (2, 'x', 'y@z.co');")
		s.executeConsole(b, nil, w)
		s.loadDBSchemaAsync(p.ID, "main", nil, w)
		s.openDBObject(p, "main", "wide_table", "table")
		s.loadDBData(s.Buf(), nil, w)
		if s.db.expanded == nil {
			s.db.expanded = map[string]bool{}
		}
		tkey := "t:" + p.ID + "|main|wide_table"
		s.db.expanded[p.ID] = true
		s.db.expanded["s:"+p.ID+"|main"] = true
		s.db.expanded["c:"+p.ID+"|main|tables"] = true
		s.db.expanded[tkey] = true
		s.toggleDBExplorerTab(nil, w)
	})
	w.Draw()
	w.Draw()
	wsNow := handle.View.Read(application.App)
	buf := wsNow.Buf()
	st := wsNow.dbTabFor(buf)
	if st == nil || st.tableObj == nil {
		t.Fatalf("no data tab/table: buf=%+v st=%+v", buf, st)
	}
	defer wsNow.disconnectDBProfile(p.ID)
	hw := hp.LastWindow()
	center := func(hb gpui.Hitbox) geometry.Point[geometry.Pixels] {
		return geometry.PointPixels(hb.Bounds.Origin.X.AsF32()+hb.Bounds.Size.Width.AsF32()/2, hb.Bounds.Origin.Y.AsF32()+hb.Bounds.Size.Height.AsF32()/2)
	}
	var grip *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "db-grip-") {
			t.Logf("grip key=%q bounds=%v", hb.Key, hb.Bounds)
			if grip == nil {
				grip = &w.RenderedHitboxes()[i]
			}
		}
		if strings.Contains(hb.Key, "table-head-cell") {
			t.Logf("headcell key=%q bounds=%v", hb.Key, hb.Bounds)
		}
	}
	if grip == nil {
		t.Fatal("no column resize grip hitboxes")
	}
	w0 := st.tableObj.ColumnWidth(1)
	t.Logf("col1 width before=%.1f saved=%v", w0, st.colWidths)
	gc := center(*grip)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: gc})
	for _, dx := range []float32{40, 80} {
		hw.DispatchInput(platform.MouseMoveEvent{
			Position:      geometry.PointPixels(gc.X.AsF32()+dx, gc.Y.AsF32()),
			PressedButton: btnPtr(platform.ButtonLeft),
		})
		w.Draw()
	}
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(gc.X.AsF32()+80, gc.Y.AsF32())})
	w.Draw()
	w.Draw()
	w1 := st.tableObj.ColumnWidth(1)
	t.Logf("col1 width after=%.1f saved=%v err=%s", w1, st.colWidths, st.loadErr)
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "table-head-cell") {
			t.Logf("headcell after key=%q bounds=%v", hb.Key, hb.Bounds)
		}
	}
	if w1 < w0+40 {
		t.Fatalf("grip drag did not widen column 1: %.1f -> %.1f", w0, w1)
	}
	// Narrow drag (the reported breakage): cells must stay single-line
	// (nowrap elements) and the release rebuild must keep the width.
	// The grip moved with the widened column — re-find it first.
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "db-grip-") {
			gc = center(hb)
			_ = i
			break
		}
	}
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: gc})
	hw.DispatchInput(platform.MouseMoveEvent{
		Position:      geometry.PointPixels(gc.X.AsF32()-120, gc.Y.AsF32()),
		PressedButton: btnPtr(platform.ButtonLeft),
	})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(gc.X.AsF32()-120, gc.Y.AsF32())})
	w.Draw()
	w.Draw()
	w2 := st.tableObj.ColumnWidth(1)
	t.Logf("col1 width after narrow drag=%.1f", w2)
	if w2 >= w1-40 {
		t.Fatalf("grip drag did not narrow column 1: %.1f -> %.1f", w1, w2)
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "db_grid_narrow.png"), png, 0o644)
		}
	}
	// DB tree horizontal pan via shift+wheel.
	t.Logf("tree left before: handle=%.1f stored=%.1f maxLeft=%.1f", wsNow.db.treeScroll.Left().AsF32(), wsNow.db.treeLeft, wsNow.db.treeScroll.MaxLeft().AsF32())
	var treePt *geometry.Point[geometry.Pixels]
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "dbrow-") {
			// Visible part of the (overflowing) row, not its center.
			c := geometry.PointPixels(hb.Bounds.Origin.X.AsF32()+60, hb.Bounds.Origin.Y.AsF32()+12)
			treePt = &c
			t.Logf("dbrow key=%q bounds=%v", hb.Key, hb.Bounds)
			break
		}
	}
	if treePt != nil {
		for i := 0; i < 3; i++ {
			hw.DispatchInput(platform.ScrollEvent{
				Position:  *treePt,
				Delta:     platform.ScrollDeltaPixels(0, -60),
				Modifiers: keymap.Modifiers{Shift: true},
			})
		}
		w.Draw()
		t.Logf("tree left after shift-wheel: handle=%.1f stored=%.1f", wsNow.db.treeScroll.Left().AsF32(), wsNow.db.treeLeft)
		if wsNow.db.treeScroll.Left().AsF32() < 40 {
			t.Fatalf("tree did not pan horizontally: left=%.1f stored=%.1f", wsNow.db.treeScroll.Left().AsF32(), wsNow.db.treeLeft)
		}
	}
	// The visible horizontal scrollbar exists and dragging it pans.
	update(func(s *Workspace) {
		s.db.treeLeft = 0
		s.db.treeScroll.SetLeft(geometry.Px(0))
	})
	w.Draw()
	var hbar *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "db-tree-hscroll") {
			hbar = &w.RenderedHitboxes()[i]
			t.Logf("hscrollbar key=%q bounds=%v", hb.Key, hb.Bounds)
			break
		}
	}
	if hbar == nil {
		t.Fatal("no visible DB tree horizontal scrollbar hitbox")
	}
	hx := hbar.Bounds.Origin.X.AsF32() + hbar.Bounds.Size.Width.AsF32()*0.75
	hy := hbar.Bounds.Origin.Y.AsF32() + hbar.Bounds.Size.Height.AsF32()/2
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(hx, hy)})
	hw.DispatchInput(platform.MouseMoveEvent{Position: geometry.PointPixels(hx-16, hy), PressedButton: btnPtr(platform.ButtonLeft)})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(hx-16, hy)})
	w.Draw()
	t.Logf("tree left after hscrollbar drag: stored=%.1f handle=%.1f", wsNow.db.treeLeft, wsNow.db.treeScroll.Left().AsF32())
	if wsNow.db.treeLeft < 80 {
		t.Fatalf("h-scrollbar drag did not pan the tree: stored=%.1f", wsNow.db.treeLeft)
	}
	// Grid horizontal pan via shift+wheel over the table body.
	gridPt := geometry.PointPixels(gc.X.AsF32()-40, gc.Y.AsF32()+80)
	for i := 0; i < 3; i++ {
		hw.DispatchInput(platform.ScrollEvent{
			Position:  gridPt,
			Delta:     platform.ScrollDeltaPixels(0, -60),
			Modifiers: keymap.Modifiers{Shift: true},
		})
	}
	w.Draw()
	t.Logf("grid left after shift-wheel: handle=%.1f stored=%.1f", st.gridScrollH.Left().AsF32(), st.gridScrollLeft)
	// After narrowing, the grid barely overflows: the handle clamps
	// to its small max-left while the stored offset records the full
	// pan — either signal proves the handler ran.
	if st.gridScrollLeft < 100 || st.gridScrollH.Left().AsF32() <= 0 {
		t.Fatalf("grid did not pan horizontally: left=%.1f stored=%.1f", st.gridScrollH.Left().AsF32(), st.gridScrollLeft)
	}
	// Narrow panel: the WHERE/ORDER BY segmented row must wrap to
	// two lines instead of overlapping (fields jump to a new line).
	update(func(s *Workspace) { s.db.panelWidth = 600 })
	w.Draw()
	findY := func(substr string) float32 {
		for _, hb := range w.RenderedHitboxes() {
			if strings.Contains(hb.Key, substr) {
				return hb.Bounds.Origin.Y.AsF32()
			}
		}
		return -1
	}
	whereY, sortY := findY("db-where-"), findY("db-sortdir-")
	t.Logf("controls wrap: whereY=%.1f sortY=%.1f", whereY, sortY)
	if whereY < 0 || sortY <= whereY+10 {
		t.Fatalf("controls did not wrap at narrow width: whereY=%.1f sortY=%.1f", whereY, sortY)
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "db_controls_wrap.png"), png, 0o644)
		}
	}
	// Console results use the same updated grid (custom header,
	// visible grips, h-scrollbar): execute a SELECT and drag a grip.
	update(func(s *Workspace) {
		s.db.panelWidth = 380
		s.openDBConsole(p, "main")
		b := s.Buf()
		b.SelectAll()
		b.Insert("SELECT id, name, email FROM wide_table ORDER BY id;")
		s.executeConsole(b, nil, w)
	})
	w.Draw()
	w.Draw()
	wsNow = handle.View.Read(application.App)
	cst := wsNow.dbTabFor(wsNow.Buf())
	if cst == nil || len(cst.results) == 0 || cst.results[len(cst.results)-1].table == nil {
		t.Fatalf("console result grid missing: %+v", cst)
	}
	cv := &cst.results[len(cst.results)-1]
	gripW0 := cv.table.ColumnWidth(1)
	var cgrip *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "db-grip-") {
			cgrip = &w.RenderedHitboxes()[i]
			break
		}
	}
	if cgrip == nil {
		t.Fatal("console grid header grip not found")
	}
	gc2 := center(*cgrip)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: gc2})
	hw.DispatchInput(platform.MouseMoveEvent{Position: geometry.PointPixels(gc2.X.AsF32()+60, gc2.Y.AsF32()), PressedButton: btnPtr(platform.ButtonLeft)})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(gc2.X.AsF32()+60, gc2.Y.AsF32())})
	w.Draw()
	if got := cv.table.ColumnWidth(1); got < gripW0+30 {
		t.Fatalf("console grip drag did not widen column 1: %.1f -> %.1f", gripW0, got)
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hp.LastWindow().PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "db_console_grid.png"), png, 0o644)
		}
	}
}
