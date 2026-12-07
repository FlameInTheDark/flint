package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/config"
	"github.com/FlameInTheDark/flint/internal/database"
	_ "github.com/FlameInTheDark/flint/internal/database/all"
	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/secrets"
	"github.com/FlameInTheDark/flint/internal/ui"
	"github.com/FlameInTheDark/go-gpui-kit/component"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/gpui"
)

// dbState is the Database tool window + tab state (the debugState
// pattern: one struct on Workspace, logic in db*.go files).
type dbState struct {
	profiles    []database.Profile
	loadedRoot  string
	loaded      bool
	loadErr     string
	sessions    map[string]database.Session
	connecting  map[string]bool
	expanded    map[string]bool
	schemas     map[string][]string // profileID -> schema names (loaded)
	schemaCache map[string]*database.SchemaInfo
	history     map[string][]string // profileID -> recent queries (newest first)
	status      string
	filterInput ui.InputState
	filterFocus gpui.FocusHandle

	treeScroll *elements.ScrollHandle
	treeTop    float32
	treeLeft   float32

	vault secrets.SecretStore

	// Right-panel width (0 = 380 default), visibility, and the last
	// clicked tree node driving the detail pane.
	panelOpen   bool
	panelWidth  float32
	treeWidth   float32
	sel         dbSelection
	hasSel      bool
	folders      []string // data-source groups (IntelliJ folders), incl. empty
}

// dbSelection is the Database tree node shown in the detail pane.
type dbSelection struct {
	kind      string // profile|schema|table
	profileID string
	schema    string
	name      string
}

// dbTabState is one console/data/ddl/key tab's workspace-side state.
// mode: "console" (SQL editor + results), "data" (grid editor),
// "ddl" (definition text), "key" (Redis key viewer).
type dbTabState struct {
	mode      string
	profileID string
	schema    string
	object    string // table / key name
	category  database.Category

	// console
	results       []dbResultView
	messages      []string
	running       bool
	cancel        context.CancelFunc
	historyOpen   bool
	limitInput    ui.InputState
	limitFocus    gpui.FocusHandle
	consoleScroll *elements.ScrollHandle
	consoleTop    float32

	// data grid
	tableObj    *component.Table
	gridSig     string
	loadStarted bool
	colWidths      map[string]float32 // user-resized column widths by name
	showFilter     bool               // WHERE/ORDER BY row visible (default true)
	hiddenCols     map[string]bool    // columns hidden via the Columns menu
	gridScrollH    *elements.ScrollHandle
	gridScrollLeft float32
	gridCols       []component.TableColumn // current table columns (incl. _rn)
	grip           dbGripDrag              // header grip drag state
	viewText    string             // full cell value in the viewer pane
	viewOpen    bool
	columns     []database.ColumnInfo
	page        int
	pageSize    int
	total       int64 // -1 unknown
	whereInput  ui.InputState
	whereFocus  gpui.FocusHandle
	sortInput   ui.InputState
	sortFocus   gpui.FocusHandle
	sortDesc    bool
	loading     bool
	loadErr     string
	rows        [][]database.Value // current page raw values (for edit SQL)
	dirtyCells  map[[2]int]string  // [row][col] -> edited text
	deletedRows map[int]bool       // page row indexes marked for delete
	selRow      int

	// cell editor (overlay bar under the grid)
	editing   bool
	editRow   int
	editCol   int
	editInput ui.InputState
	editFocus gpui.FocusHandle

	// ddl / key text
	textScroll *elements.ScrollHandle
	textTop    float32
	ddlText    string
	ddlLoaded  bool

	// key viewer (typed KV detail; see renderDBKeyTab)
	keyType        string
	keyTTL         int64 // seconds; -1 = no expiry, -2 = missing
	keySize        int64 // bytes; -1 = unknown
	keyCount       int64 // elements (string: bytes); -1 = unknown
	keyFilter      ui.InputState
	keyFilterFocus gpui.FocusHandle
	keyStr         string // loaded string value (dirty baseline for the editor)
	keyEd          *bodyEditorState
	keyFormat      string // auto|text|json|yaml|toml|xml ("" = auto)
	keyEdit        *kvEditCtx
	keyEditEd      *bodyEditorState
	keyEditScore   ui.InputState
	keyScoreFocus  gpui.FocusHandle
	keyErr         string
	keyEditErr     string
}

type dbResultView struct {
	result *database.Result
	err    string
	stmt   string
	table  *component.Table
	cols   []component.TableColumn
	grip      dbGripDrag
	colWidths map[string]float32 // live widths by column id/name (grip apply)
	scrollH *elements.ScrollHandle
	scrollLeft float32
}

// dbGripDrag is one grid header grip's drag state. col -1 (or 0,
// the row-number column, which never has a grip) means idle; the
// move handler also requires the button to be held, so a missed
// mouse-up cannot latch the drag into hover-resizing.
type dbGripDrag struct {
	col              int
	startX, startW   float32
}

// --- profile/session plumbing ---

func (ws *Workspace) dbVault() secrets.SecretStore {
	if ws.db.vault == nil {
		ws.db.vault = secrets.NewFileVault()
	}
	return ws.db.vault
}

func (ws *Workspace) dbSecretFunc() database.SecretFunc {
	vault := ws.dbVault()
	return func(ref string) (string, error) {
		return secrets.Resolve(vault, ref)
	}
}

func (ws *Workspace) ensureDBProfiles() {
	if ws.db.sessions == nil {
		ws.db.sessions = map[string]database.Session{}
	}
	if ws.db.connecting == nil {
		ws.db.connecting = map[string]bool{}
	}
	if ws.db.expanded == nil {
		ws.db.expanded = map[string]bool{}
	}
	if ws.db.schemas == nil {
		ws.db.schemas = map[string][]string{}
	}
	if ws.db.schemaCache == nil {
		ws.db.schemaCache = map[string]*database.SchemaInfo{}
	}
	if ws.db.history == nil {
		ws.db.history = map[string][]string{}
	}
	if !ws.db.filterFocus.IsValid() {
		ws.db.filterFocus = gpui.NewFocusHandle()
	}
	if ws.db.treeScroll == nil {
		ws.db.treeScroll = elements.NewScrollHandle()
	}
	root := ws.Root
	if ws.db.loaded && ws.db.loadedRoot == root {
		return
	}
	profiles, err := database.LoadProfiles(root)
	ws.db.profiles = profiles
	if ws.db.folders == nil {
		ws.db.folders = database.LoadFolders()
	}
	ws.db.loaded = true
	ws.db.loadedRoot = root
	if err != nil {
		ws.db.loadErr = err.Error()
	} else {
		ws.db.loadErr = ""
	}
	ws.loadDBHistory()
}

func (ws *Workspace) dbProfile(id string) (database.Profile, bool) {
	for _, p := range ws.db.profiles {
		if p.ID == id {
			return p, true
		}
	}
	return database.Profile{}, false
}

func (ws *Workspace) dbSession(id string) database.Session {
	return ws.db.sessions[id]
}

func (ws *Workspace) dbDefaultSchema(p database.Profile) string {
	def := database.EngineByID(p.Engine)
	_ = def
	switch p.Engine {
	case "postgres":
		return "public"
	case "mysql", "clickhouse", "cassandra":
		return p.Database
	case "sqlite", "duckdb":
		return "main"
	case "sqlserver":
		return "dbo"
	case "mongodb":
		if p.Database != "" {
			return p.Database
		}
		return "test"
	case "redis":
		if p.Database != "" {
			return p.Database
		}
		return "0"
	case "elasticsearch":
		return p.Database
	}
	return p.Database
}

// connectDBProfileAsync opens (or reuses) the profile session off the UI
// thread, then loads its schema list.
func (ws *Workspace) connectDBProfileAsync(p database.Profile, update updateFn, w *gpui.Window) {
	if update == nil {
		// Callers already inside an update (openDBConsole) may pass nil;
		// applying directly is correct there.
		update = func(f func(*Workspace)) { f(ws) }
	}
	ws.ensureDBProfiles()
	if _, ok := ws.db.sessions[p.ID]; ok {
		return
	}
	if ws.db.connecting[p.ID] {
		return
	}
	ws.db.connecting[p.ID] = true
	ws.db.status = "Connecting to " + p.DisplayName() + "…"
	secret := ws.dbSecretFunc()
	dispatch := ws.dispatch
	profile := p
	if dispatch == nil {
		// Headless/tests without dispatch: connect synchronously.
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		sess, err := database.ConnectProfile(ctx, profile, secret)
		var schemas []string
		if err == nil {
			err = sess.Ping(ctx)
		}
		if err == nil {
			schemas, err = sess.Schemas(ctx)
		}
		if err != nil && sess != nil {
			_ = sess.Close()
			sess = nil
		}
		cancel()
		ws.finishDBConnect(profile.ID, sess, err, schemas, update, w)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		sess, err := database.ConnectProfile(ctx, profile, secret)
		var schemas []string
		if err == nil {
			err = sess.Ping(ctx)
		}
		if err == nil {
			schemas, err = sess.Schemas(ctx)
		}
		if err != nil && sess != nil {
			_ = sess.Close()
			sess = nil
		}
		finish := func() { ws.finishDBConnect(profile.ID, sess, err, schemas, update, w) }
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				// finishDBConnect expects to run inside update; the
				// synchronous path above calls it directly.
				s.applyDBConnect(profile.ID, sess, err, schemas)
			})
			_ = finish
			if w != nil {
				w.Refresh()
			}
		})
	}()
}

func (ws *Workspace) finishDBConnect(id string, sess database.Session, err error, schemas []string, update updateFn, w *gpui.Window) {
	update(func(s *Workspace) { s.applyDBConnect(id, sess, err, schemas) })
	if w != nil {
		w.Refresh()
	}
}

func (ws *Workspace) applyDBConnect(id string, sess database.Session, err error, schemas []string) {
	ws.db.connecting[id] = false
	if err != nil {
		ws.db.status = "Connection failed: " + err.Error()
		return
	}
	if ws.db.sessions == nil {
		ws.db.sessions = map[string]database.Session{}
	}
	ws.db.sessions[id] = sess
	if schemas != nil {
		ws.db.schemas[id] = schemas
	}
	p, _ := ws.dbProfile(id)
	ws.db.status = "Connected to " + p.DisplayName()
	ws.db.expanded[id] = true
}

func (ws *Workspace) disconnectDBProfile(id string) {
	if sess, ok := ws.db.sessions[id]; ok {
		_ = sess.Close()
		delete(ws.db.sessions, id)
	}
	delete(ws.db.schemas, id)
	for k := range ws.db.schemaCache {
		if strings.HasPrefix(k, id+"|") {
			delete(ws.db.schemaCache, k)
		}
	}
	ws.db.status = "Disconnected"
}

// loadDBSchemaAsync introspects one schema (tables/columns) off-thread.
func (ws *Workspace) loadDBSchemaAsync(profileID, schema string, update updateFn, w *gpui.Window) {
	key := profileID + "|" + schema
	if _, ok := ws.db.schemaCache[key]; ok {
		return
	}
	sess := ws.dbSession(profileID)
	if sess == nil {
		return
	}
	dispatch := ws.dispatch
	if dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		info, err := sess.Schema(ctx, schema)
		cancel()
		if err == nil {
			ws.db.schemaCache[key] = info
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		info, err := sess.Schema(ctx, schema)
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				if err == nil && info != nil {
					s.db.schemaCache[key] = info
				} else if err != nil {
					s.db.status = "Introspection failed: " + err.Error()
				}
			})
			if w != nil {
				w.Refresh()
			}
		})
	}()
}

func (ws *Workspace) saveDBFolders() {
	_ = database.SaveFolders(ws.db.folders)
}

func (ws *Workspace) saveDBProfiles() error {
	if err := database.SaveGlobalProfiles(ws.db.profiles); err != nil {
		return err
	}
	hasProject := false
	for _, p := range ws.db.profiles {
		if p.Project {
			hasProject = true
		}
	}
	if hasProject && ws.Root != "" {
		return database.SaveProjectProfiles(ws.Root, ws.db.profiles)
	}
	return nil
}

func newDBProfileID() string {
	var b [8]byte
	// crypto/rand via fmt time fallback is fine for a local id.
	sum := sha256.Sum256([]byte(fmt.Sprintf("flint-db-%d", time.Now().UnixNano())))
	copy(b[:], sum[:8])
	return fmt.Sprintf("db-%x", b[:])
}

// --- history persistence (per profile, config dir) ---

func dbHistoryPath(root, profileID string) string {
	sum := sha256.Sum256([]byte(root + "|" + profileID))
	return filepath.Join(config.Dir(), "projects", fmt.Sprintf("db-history-%x.json", sum[:8]))
}

func (ws *Workspace) loadDBHistory() {
	for _, p := range ws.db.profiles {
		if _, ok := ws.db.history[p.ID]; ok {
			continue
		}
		data, err := os.ReadFile(dbHistoryPath(ws.Root, p.ID))
		if err != nil {
			continue
		}
		var list []string
		if json.Unmarshal(data, &list) == nil {
			ws.db.history[p.ID] = list
		}
	}
}

func (ws *Workspace) appendDBHistory(profileID, query string) {
	q := strings.TrimSpace(query)
	if q == "" {
		return
	}
	list := ws.db.history[profileID]
	out := []string{q}
	for _, h := range list {
		if h != q {
			out = append(out, h)
		}
	}
	if len(out) > 200 {
		out = out[:200]
	}
	ws.db.history[profileID] = out
	path := dbHistoryPath(ws.Root, profileID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		if data, err := json.MarshalIndent(out, "", "  "); err == nil {
			_ = os.WriteFile(path, append(data, '\n'), 0o644)
		}
	}
}

// --- tab opening ---

func (ws *Workspace) ensureDBTabs() {
	if ws.dbTabs == nil {
		ws.dbTabs = map[*editor.Buffer]*dbTabState{}
	}
}

func (ws *Workspace) openDBConsole(p database.Profile, schema string) {
	ws.ensureDBTabs()
	sess := ws.dbSession(p.ID)
	if sess == nil {
		ws.connectDBProfileAsync(p, nil, nil)
		ws.db.status = "Connecting… reopen the console once connected"
		return
	}
	def := sess.Engine()
	name := fmt.Sprintf("Console (%s)", p.DisplayName())
	count := 0
	for _, b := range ws.Buffers {
		if b.Kind == editor.KindSQLConsole && b.Name == name {
			count++
		}
	}
	if count > 0 {
		name = fmt.Sprintf("Console %d (%s)", count+1, p.DisplayName())
	}
	initial := ""
	switch def.Category {
	case database.CategorySQL, database.CategoryWideColumn:
		initial = "-- " + p.DisplayName() + " · schema " + schema + "\n-- Ctrl+Enter executes the selection (or all statements).\n"
	case database.CategoryDocument:
		initial = "// MongoDB — db.<collection>.find({...}) / .aggregate([...])\n"
	case database.CategoryKeyValue:
		initial = "# Redis console — one command per line set\nPING\n"
	case database.CategorySearch:
		initial = "// Query DSL JSON, or POST /index/_search\n{\n  \"query\": {\"match_all\": {}},\n  \"size\": 20\n}\n"
	}
	buf := editor.NewBuffer("", name, initial)
	buf.Kind = editor.KindSQLConsole
	buf.LangOverride = "sql"
	if def.Category == database.CategoryDocument || def.Category == database.CategoryKeyValue || def.Category == database.CategorySearch {
		buf.LangOverride = "json"
		if def.Category == database.CategoryKeyValue {
			buf.LangOverride = "shell"
		}
	}
	ws.addBuffer(buf)
	st := &dbTabState{
		mode:          "console",
		profileID:     p.ID,
		schema:        schema,
		category:      def.Category,
		consoleScroll: elements.NewScrollHandle(),
	}
	st.limitInput.Set("1000")
	st.limitFocus = gpui.NewFocusHandle()
	ws.dbTabs[buf] = st
	ws.selectLeftToolKeep()
}

func (ws *Workspace) openDBObject(p database.Profile, schema, object, kind string) {
	ws.ensureDBTabs()
	for i, b := range ws.Buffers {
		if st := ws.dbTabs[b]; st != nil && st.mode != "console" && st.profileID == p.ID && st.schema == schema && st.object == object {
			ws.Active = i
			return
		}
	}
	sess := ws.dbSession(p.ID)
	if sess == nil {
		ws.db.status = "Not connected"
		return
	}
	buf := editor.NewBuffer("", object, "")
	buf.Kind = editor.KindDBData
	mode := "data"
	if sess.Engine().Category == database.CategoryKeyValue {
		mode = "key"
	}
	buf.LangOverride = "text"
	ws.addBuffer(buf)
	st := &dbTabState{
		mode:          mode,
		profileID:     p.ID,
		schema:        schema,
		object:        object,
		category:      sess.Engine().Category,
		tableObj:      component.NewTable(nil, nil),
		page:          0,
		pageSize:      200,
		total:         -1,
		selRow:        -1,
		textScroll:    elements.NewScrollHandle(),
		consoleScroll: elements.NewScrollHandle(),
		showFilter:    true,
		keyTTL:        -1,
		keySize:       -1,
		keyCount:      -1,
		gridScrollH:   elements.NewScrollHandle(),
	}
	st.whereFocus = gpui.NewFocusHandle()
	st.sortFocus = gpui.NewFocusHandle()
	st.keyFilterFocus = gpui.NewFocusHandle()
	st.keyScoreFocus = gpui.NewFocusHandle()
	st.editFocus = gpui.NewFocusHandle()
	ws.dbTabs[buf] = st
	_ = kind
}

func (ws *Workspace) openDBDDL(p database.Profile, schema, object string) {
	ws.ensureDBTabs()
	for i, b := range ws.Buffers {
		if st := ws.dbTabs[b]; st != nil && st.mode == "ddl" && st.profileID == p.ID && st.object == object {
			ws.Active = i
			return
		}
	}
	buf := editor.NewBuffer("", object+" (DDL)", "")
	buf.Kind = editor.KindDBData
	ws.addBuffer(buf)
	st := &dbTabState{
		mode:       "ddl",
		profileID:  p.ID,
		schema:     schema,
		object:     object,
		tableObj:   component.NewTable(nil, nil),
		textScroll: elements.NewScrollHandle(),
		selRow:     -1,
	}
	ws.dbTabs[buf] = st
}

// selectLeftToolKeep is a no-op anchor kept for readability at call
// sites (left panel switching goes through selectLeftTool).
func (ws *Workspace) selectLeftToolKeep() {}

func (ws *Workspace) dbTabFor(buf *editor.Buffer) *dbTabState {
	if ws.dbTabs == nil {
		return nil
	}
	return ws.dbTabs[buf]
}

func (ws *Workspace) closeDBTab(buf *editor.Buffer) {
	st := ws.dbTabs[buf]
	if st == nil {
		return
	}
	if st.cancel != nil {
		st.cancel()
	}
	delete(ws.dbTabs, buf)
}

// --- console execution ---

func (ws *Workspace) dbMaxRows(st *dbTabState) int {
	n, err := strconv.Atoi(strings.TrimSpace(st.limitInput.String()))
	if err != nil || n <= 0 {
		return 1000
	}
	return n
}

// executeConsole runs the console buffer's selection (or whole text).
func (ws *Workspace) executeConsole(buf *editor.Buffer, update updateFn, w *gpui.Window) {
	st := ws.dbTabFor(buf)
	if st == nil || st.running {
		return
	}
	sess := ws.dbSession(st.profileID)
	if sess == nil {
		ws.db.status = "Not connected — connect from the Database panel"
		return
	}
	text := buf.Text()
	if sel := buf.SelectedText(); strings.TrimSpace(sel) != "" {
		text = sel
	}
	if strings.TrimSpace(text) == "" {
		return
	}
	p, _ := ws.dbProfile(st.profileID)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	st.cancel = cancel
	st.running = true
	st.results = nil
	st.messages = []string{"Running…"}
	ws.appendDBHistory(st.profileID, text)
	maxRows := ws.dbMaxRows(st)
	category := st.category
	dispatch := ws.dispatch
	if dispatch == nil {
		views, msgs := runConsoleSync(ctx, sess, category, text, maxRows)
		cancel()
		st.results, st.messages, st.running = views, msgs, false
		st.cancel = nil
		return
	}
	go func() {
		views, msgs := runConsole(ctx, sess, category, text, maxRows)
		cancel()
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				if cur := s.dbTabFor(buf); cur != nil {
					cur.results = views
					cur.messages = msgs
					cur.running = false
					cur.cancel = nil
				}
			})
			if w != nil {
				w.Refresh()
			}
		})
	}()
	_ = p
}

func runConsoleSync(ctx context.Context, sess database.Session, category database.Category, text string, maxRows int) ([]dbResultView, []string) {
	return runConsole(ctx, sess, category, text, maxRows)
}

func runConsole(ctx context.Context, sess database.Session, category database.Category, text string, maxRows int) ([]dbResultView, []string) {
	var views []dbResultView
	var msgs []string
	if category != database.CategorySQL {
		if category == database.CategoryKeyValue {
			return runRedisConsole(ctx, sess, text, maxRows)
		}
		text = stripWholeLineComments(text)
		// Document/search/wide-column: one call (Query, with an Exec
		// fallback for write-shaped Mongo calls).
		res, err := sess.Query(ctx, text, maxRows)
		if err != nil {
			res2, err2 := sess.Exec(ctx, text)
			if err2 == nil {
				res = res2
				err = nil
			} else {
				msgs = append(msgs, "Error: "+err.Error())
				return views, msgs
			}
		}
		views = append(views, dbResultView{result: res, stmt: text})
		msgs = append(msgs, resultSummary(res))
		return views, msgs
	}
	stmts := database.SplitStatements(text)
	if len(stmts) == 0 {
		return views, []string{"Nothing to execute"}
	}
	for _, stmt := range stmts {
		kind := database.Classify(stmt)
		var res *database.Result
		var err error
		if database.IsReadOnlyStatement(kind) {
			res, err = sess.Query(ctx, stmt, maxRows)
		} else {
			res, err = sess.Exec(ctx, stmt)
		}
		if err != nil {
			views = append(views, dbResultView{err: err.Error(), stmt: stmt})
			msgs = append(msgs, "Error: "+err.Error())
			break
		}
		views = append(views, dbResultView{result: res, stmt: stmt})
		msgs = append(msgs, resultSummary(res))
	}
	return views, msgs
}

// runRedisConsole executes a Redis console script line by line (one
// command per logical line, like redis-cli): blank lines and # / --
// comment lines are skipped, quoted values may span lines, each
// command gets its own result view, and errors do not stop later
// commands.
func runRedisConsole(ctx context.Context, sess database.Session, text string, maxRows int) ([]dbResultView, []string) {
	var views []dbResultView
	var msgs []string
	lines := splitRedisConsoleLines(text)
	if len(lines) == 0 {
		return views, []string{"Nothing to execute"}
	}
	for _, line := range lines {
		res, err := sess.Query(ctx, line, maxRows)
		if err != nil {
			res2, err2 := sess.Exec(ctx, line)
			if err2 == nil {
				res, err = res2, nil
			} else {
				views = append(views, dbResultView{err: err.Error(), stmt: line})
				msgs = append(msgs, "Error: "+err.Error())
				continue
			}
		}
		views = append(views, dbResultView{result: res, stmt: line})
		msgs = append(msgs, resultSummary(res))
	}
	return views, msgs
}

// splitRedisConsoleLines splits a console script into one command per
// logical line: newlines inside single/double quotes don't split, and
// blank or whole-line # / -- comments are dropped.
func splitRedisConsoleLines(text string) []string {
	var commands []string
	var cur strings.Builder
	flush := func() {
		s := strings.TrimSpace(cur.String())
		cur.Reset()
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "--") {
			return
		}
		commands = append(commands, s)
	}
	inSingle, inDouble := false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if inDouble {
			cur.WriteByte(c)
			if c == '\\' && i+1 < len(text) {
				i++
				cur.WriteByte(text[i])
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			cur.WriteByte(c)
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
			cur.WriteByte(c)
		case '\'':
			inSingle = true
			cur.WriteByte(c)
		case '\n':
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return commands
}

// stripWholeLineComments drops whole-line "#" and "--" comments
// (used for non-SQL console dialects whose servers reject them).
func stripWholeLineComments(text string) string {
	var b strings.Builder
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "#") || strings.HasPrefix(t, "--") {
			continue
		}
		b.WriteString(ln)
		b.WriteByte('\n')
	}
	return b.String()
}
func resultSummary(res *database.Result) string {
	if res == nil {
		return ""
	}
	if res.IsQuery {
		s := fmt.Sprintf("%d rows in %s", len(res.Rows), res.Elapsed.Round(time.Millisecond))
		if res.Truncated {
			s += " (truncated)"
		}
		return s
	}
	if res.Affected >= 0 {
		return fmt.Sprintf("%d rows affected in %s", res.Affected, res.Elapsed.Round(time.Millisecond))
	}
	return "OK in " + res.Elapsed.Round(time.Millisecond).String()
}

// --- data tab load/submit ---

func (ws *Workspace) loadDBData(buf *editor.Buffer, update updateFn, w *gpui.Window) {
	st := ws.dbTabFor(buf)
	if st == nil || st.loading {
		return
	}
	sess := ws.dbSession(st.profileID)
	if sess == nil {
		st.loadErr = "Not connected"
		return
	}
	st.loading = true
	st.loadErr = ""
	profile, _ := ws.dbProfile(st.profileID)
	where := strings.TrimSpace(st.whereInput.String())
	sortCol := strings.TrimSpace(st.sortInput.String())
	page, pageSize := st.page, st.pageSize
	if pageSize <= 0 {
		pageSize = 200
	}
	category := st.category
	schema, object := st.schema, st.object
	dispatch := ws.dispatch
	run := func(ctx context.Context) (*database.Result, []database.ColumnInfo, int64, *database.KeyDetail, error) {
		if category == database.CategoryKeyValue {
			if kvs, ok := sess.(database.KeyValueSession); ok {
				detail, err := kvs.KeyDetail(ctx, schema, object)
				if err != nil {
					return nil, nil, -1, nil, err
				}
				return keyDetailResult(detail), nil, detail.Count, detail, nil
			}
		}
		res, cols, total, err := fetchDataPage(ctx, sess, category, schema, object, where, sortCol, st.sortDesc, page, pageSize)
		return res, cols, total, nil, err
	}
	if dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		res, cols, total, detail, err := run(ctx)
		cancel()
		st.loading = false
		ws.applyDBData(st, res, cols, total, detail, err)
		_ = profile
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		res, cols, total, detail, err := run(ctx)
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				if cur := s.dbTabFor(buf); cur != nil {
					cur.loading = false
					s.applyDBData(cur, res, cols, total, detail, err)
				}
			})
			if w != nil {
				w.Refresh()
			}
		})
	}()
	_ = profile
}

func (ws *Workspace) applyDBData(st *dbTabState, res *database.Result, cols []database.ColumnInfo, total int64, detail *database.KeyDetail, err error) {
	if err != nil {
		st.loadErr = err.Error()
		return
	}
	st.loadErr = ""
	if detail != nil {
		st.keyType = detail.Type
		st.keyTTL = detail.TTL
		st.keySize = detail.Size
		st.keyCount = detail.Count
		st.columns = nil // re-derive below from the typed shape
		st.keyEdit = nil
		st.keyEditEd = nil
		st.keyEditErr = ""
		st.keyErr = ""
		if detail.Type == "string" {
			st.keyStr = detail.Str
			st.keyEd = newBodyEditorState("value", detail.Str, resolveKVLang(kvFormatOf(st), detail.Str))
		} else {
			st.keyStr = ""
			st.keyEd = nil
		}
	}
	st.rows = res.Rows
	st.total = total
	if len(cols) > 0 {
		st.columns = cols
	} else if len(st.columns) == 0 {
		// Derive from result columns.
		for _, c := range res.Columns {
			st.columns = append(st.columns, database.ColumnInfo{Name: c.Name, Type: c.Type, Nullable: c.Nullable})
		}
	}
	st.dirtyCells = map[[2]int]string{}
	st.deletedRows = map[int]bool{}
	st.editing = false
	if st.tableObj == nil {
		st.tableObj = component.NewTable(nil, nil)
	}
}

func fetchDataPage(ctx context.Context, sess database.Session, category database.Category, schema, object, where, sortCol string, sortDesc bool, page, pageSize int) (*database.Result, []database.ColumnInfo, int64, error) {
	offset := page * pageSize
	switch category {
	case database.CategorySQL:
		sqlSess, ok := sess.(*database.SQLSession)
		if !ok {
			return nil, nil, -1, fmt.Errorf("engine session is not SQL-backed")
		}
		d := sqlSess.Dialect
		qualified := d.QualifiedName(schema, object)
		q := "SELECT * FROM " + qualified
		if where != "" {
			q += " WHERE " + where
		}
		if sortCol != "" {
			dir := " ASC"
			if sortDesc {
				dir = " DESC"
			}
			q += " ORDER BY " + d.QuoteIdent(sortCol) + dir
		}
		q = d.Paginate(q, pageSize, offset)
		res, err := sess.Query(ctx, q, pageSize+5)
		if err != nil {
			return nil, nil, -1, err
		}
		res.Rows = res.Rows[:min(len(res.Rows), pageSize)]
		res.Truncated = false
		// Columns metadata for PK-aware editing.
		var cols []database.ColumnInfo
		if info, serr := sess.Schema(ctx, schema); serr == nil {
			for _, t := range info.Tables {
				if t.Name == object {
					cols = t.Columns
					break
				}
			}
		}
		// Total count (best effort).
		var total int64 = -1
		countQ := "SELECT count(*) FROM " + qualified
		if where != "" {
			countQ += " WHERE " + where
		}
		if cr, cerr := sess.Query(ctx, countQ, 1); cerr == nil && len(cr.Rows) > 0 && len(cr.Rows[0]) > 0 {
			if n, ok := cr.Rows[0][0].(int64); ok {
				total = n
			}
		}
		return res, cols, total, nil
	case database.CategoryDocument:
		filter := "{}"
		if where != "" {
			filter = where
		}
		text := fmt.Sprintf("db.%s.find(%s, {\"$skip\": %d, \"$limit\": %d})", object, filter, offset, pageSize)
		res, err := sess.Query(ctx, text, pageSize+5)
		if err != nil {
			return nil, nil, -1, err
		}
		total := int64(-1)
		if cres, cerr := sess.Query(ctx, fmt.Sprintf("db.%s.aggregate([{\"$match\": %s}, {\"$group\": {\"_id\": null, \"n\": {\"$sum\": 1}}}])", object, filter), 1); cerr == nil && len(cres.Rows) > 0 {
			for ci, c := range cres.Columns {
				if c.Name == "n" && ci < len(cres.Rows[0]) {
					if s := database.FormatValue(cres.Rows[0][ci]); s != "" {
						if n, perr := strconv.ParseInt(s, 10, 64); perr == nil {
							total = n
						}
					}
				}
			}
		}
		return res, nil, total, nil
	case database.CategoryWideColumn:
		q := fmt.Sprintf("SELECT * FROM %s.%s", schema, object)
		if where != "" {
			q += " WHERE " + where
		}
		// CQL has no OFFSET: fetch the window and slice client-side.
		need := offset + pageSize
		res, err := sess.Query(ctx, q, need+5)
		if err != nil {
			return nil, nil, -1, err
		}
		if len(res.Rows) > offset {
			end := min(len(res.Rows), offset+pageSize)
			res.Rows = res.Rows[offset:end]
		} else {
			res.Rows = nil
		}
		return res, nil, -1, nil
	case database.CategorySearch:
		from := offset
		body := fmt.Sprintf(`{"query":{"match_all":{}},"from":%d,"size":%d}`, from, pageSize)
		if where != "" {
			body = fmt.Sprintf(`{"query":%s,"from":%d,"size":%d}`, where, from, pageSize)
		}
		res, err := sess.Query(ctx, "/"+object+"/_search\n"+body, pageSize+5)
		if err != nil {
			return nil, nil, -1, err
		}
		return res, nil, -1, nil
	case database.CategoryKeyValue:
		return fetchRedisKey(ctx, sess, object)
	}
	return nil, nil, -1, fmt.Errorf("unsupported category %s", category)
}

// keyDetailResult reshapes a typed key snapshot into the grid result
// the key viewer renders: string → one value row, hash → field/value,
// list → #/value, set → value, zset → member/score, stream →
// id/field/value (one row per field).
func keyDetailResult(d *database.KeyDetail) *database.Result {
	res := &database.Result{Affected: -1, IsQuery: true}
	if d == nil {
		res.Columns = []database.Column{{Name: "value"}}
		return res
	}
	switch d.Type {
	case "string":
		res.Columns = []database.Column{{Name: "value"}}
		res.Rows = [][]database.Value{{d.Str}}
	case "hash":
		res.Columns = []database.Column{{Name: "field"}, {Name: "value"}}
		for _, p := range d.Pairs {
			res.Rows = append(res.Rows, []database.Value{p[0], p[1]})
		}
	case "list":
		res.Columns = []database.Column{{Name: "#"}, {Name: "value"}}
		for i, e := range d.Elems {
			res.Rows = append(res.Rows, []database.Value{int64(i), e})
		}
	case "set":
		res.Columns = []database.Column{{Name: "value"}}
		for _, e := range d.Elems {
			res.Rows = append(res.Rows, []database.Value{e})
		}
	case "zset":
		res.Columns = []database.Column{{Name: "member"}, {Name: "score"}}
		for _, p := range d.Pairs {
			res.Rows = append(res.Rows, []database.Value{p[0], p[1]})
		}
	case "stream":
		res.Columns = []database.Column{{Name: "id"}, {Name: "field"}, {Name: "value"}}
		for _, e := range d.Stream {
			if len(e.Fields) == 0 {
				res.Rows = append(res.Rows, []database.Value{e.ID, "", ""})
				continue
			}
			for _, f := range e.Fields {
				res.Rows = append(res.Rows, []database.Value{e.ID, f[0], f[1]})
			}
		}
	case "none":
		res.Columns = []database.Column{{Name: "value"}}
		res.Rows = [][]database.Value{{"key does not exist"}}
	default:
		res.Columns = []database.Column{{Name: "value"}}
		if d.Str != "" {
			res.Rows = [][]database.Value{{d.Str}}
		}
		for _, e := range d.Elems {
			res.Rows = append(res.Rows, []database.Value{e})
		}
	}
	return res
}

// fetchRedisKey is the fallback typed-key fetch for key-value sessions
// without KeyValueSession: TYPE, then the per-type read, reshaped into
// the same column shapes keyDetailResult produces.
func fetchRedisKey(ctx context.Context, sess database.Session, key string) (*database.Result, []database.ColumnInfo, int64, error) {
	qk := redisKeyQuote(key)
	typeRes, err := sess.Query(ctx, "TYPE "+qk, 10)
	if err != nil {
		return nil, nil, -1, err
	}
	typ := ""
	if len(typeRes.Rows) > 0 && len(typeRes.Rows[0]) > 0 {
		typ = database.FormatValue(typeRes.Rows[0][0])
	}
	pairs := func(cols []database.Column, cmd string) (*database.Result, error) {
		res, err := sess.Query(ctx, cmd, 10000)
		if err != nil {
			return nil, err
		}
		out := &database.Result{Columns: cols, Affected: -1, IsQuery: true}
		for i := 0; i+1 < len(res.Rows); i += 2 {
			r := make([]database.Value, len(cols))
			if len(res.Rows[i]) > 0 {
				r[0] = res.Rows[i][0]
			}
			if len(res.Rows[i+1]) > 0 && len(r) > 1 {
				r[1] = res.Rows[i+1][0]
			}
			out.Rows = append(out.Rows, r)
		}
		return out, nil
	}
	single := func(cmd string) (*database.Result, error) {
		res, err := sess.Query(ctx, cmd, 10000)
		if err != nil {
			return nil, err
		}
		res.Affected = -1
		res.IsQuery = true
		if len(res.Columns) == 0 {
			res.Columns = []database.Column{{Name: "value"}}
		}
		return res, nil
	}
	switch typ {
	case "string":
		res, err := single("GET " + qk)
		if err != nil {
			return nil, nil, -1, err
		}
		if len(res.Rows) == 0 {
			res.Rows = [][]database.Value{{""}}
		}
		return res, nil, -1, nil
	case "hash":
		res, err := pairs([]database.Column{{Name: "field"}, {Name: "value"}}, "HGETALL "+qk)
		return res, nil, -1, err
	case "list":
		res, err := single("LRANGE " + qk + " 0 -1")
		if err != nil {
			return nil, nil, -1, err
		}
		out := &database.Result{Columns: []database.Column{{Name: "#"}, {Name: "value"}}, Affected: -1, IsQuery: true}
		for i, r := range res.Rows {
			var v database.Value
			if len(r) > 0 {
				v = r[0]
			}
			out.Rows = append(out.Rows, []database.Value{int64(i), v})
		}
		return out, nil, -1, nil
	case "set":
		res, err := single("SMEMBERS " + qk)
		if err != nil {
			return nil, nil, -1, err
		}
		sort.Slice(res.Rows, func(i, j int) bool {
			return database.FormatValue(res.Rows[i][0]) < database.FormatValue(res.Rows[j][0])
		})
		return res, nil, -1, nil
	case "zset":
		res, err := pairs([]database.Column{{Name: "member"}, {Name: "score"}}, "ZRANGE "+qk+" 0 -1 WITHSCORES")
		return res, nil, -1, err
	case "stream":
		res, err := single("XRANGE " + qk + " - +")
		return res, nil, -1, err
	case "none":
		return &database.Result{Columns: []database.Column{{Name: "value"}}, Rows: [][]database.Value{{"key does not exist"}}, Affected: -1, IsQuery: true}, nil, -1, nil
	default:
		res, err := single("TYPE " + qk)
		return res, nil, -1, err
	}
}

func redisKeyQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"'") {
		return s
	}
	return strconv.Quote(s)
}

// sqlLiteral renders an edited cell value as a SQL literal.
func sqlLiteral(text string, col database.ColumnInfo) string {
	if strings.EqualFold(strings.TrimSpace(text), "NULL") {
		return "NULL"
	}
	t := strings.ToLower(col.Type)
	switch {
	case strings.Contains(t, "int"), strings.Contains(t, "serial"):
		if n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil {
			return strconv.FormatInt(n, 10)
		}
	case strings.Contains(t, "bool"):
		if strings.EqualFold(text, "true") || text == "1" {
			return "TRUE"
		}
		if strings.EqualFold(text, "false") || text == "0" {
			return "FALSE"
		}
	case strings.Contains(t, "float"), strings.Contains(t, "double"), strings.Contains(t, "decimal"), strings.Contains(t, "numeric"), strings.Contains(t, "real"):
		if f, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil {
			return strconv.FormatFloat(f, 'g', -1, 64)
		}
	}
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}

// submitDBEdits applies dirty cells + deleted rows as UPDATE/DELETE
// statements keyed by primary key (or full-row match).
func (ws *Workspace) submitDBEdits(buf *editor.Buffer, update updateFn, w *gpui.Window) {
	st := ws.dbTabFor(buf)
	if st == nil || st.category != database.CategorySQL {
		return
	}
	sess := ws.dbSession(st.profileID)
	sqlSess, ok := sess.(*database.SQLSession)
	if !ok || sqlSess == nil {
		ws.db.status = "Editing is only available for SQL engines"
		return
	}
	if len(st.dirtyCells) == 0 && len(st.deletedRows) == 0 {
		return
	}
	d := sqlSess.Dialect
	qualified := d.QualifiedName(st.schema, st.object)
	var pkCols []database.ColumnInfo
	for _, c := range st.columns {
		if c.PK {
			pkCols = append(pkCols, c)
		}
	}
	whereForRow := func(rowIdx int) string {
		row := st.rows[rowIdx]
		var conds []string
		if len(pkCols) > 0 {
			for _, pk := range pkCols {
				ci := indexOfColumn(st.columns, pk.Name)
				if ci < 0 || ci >= len(row) {
					continue
				}
				if row[ci] == nil {
					conds = append(conds, d.QuoteIdent(pk.Name)+" IS NULL")
				} else {
					conds = append(conds, d.QuoteIdent(pk.Name)+" = "+sqlLiteral(database.FormatValue(row[ci]), pk))
				}
			}
		} else {
			for ci, c := range st.columns {
				if ci >= len(row) {
					continue
				}
				if row[ci] == nil {
					conds = append(conds, d.QuoteIdent(c.Name)+" IS NULL")
				} else {
					conds = append(conds, d.QuoteIdent(c.Name)+" = "+sqlLiteral(database.FormatValue(row[ci]), c))
				}
			}
		}
		return strings.Join(conds, " AND ")
	}
	var stmts []string
	// Group dirty cells by row.
	byRow := map[int]map[int]string{}
	for cell, val := range st.dirtyCells {
		if byRow[cell[0]] == nil {
			byRow[cell[0]] = map[int]string{}
		}
		byRow[cell[0]][cell[1]] = val
	}
	rowsSorted := make([]int, 0, len(byRow))
	for r := range byRow {
		rowsSorted = append(rowsSorted, r)
	}
	sort.Ints(rowsSorted)
	for _, r := range rowsSorted {
		var sets []string
		cols := byRow[r]
		colIdxs := make([]int, 0, len(cols))
		for ci := range cols {
			colIdxs = append(colIdxs, ci)
		}
		sort.Ints(colIdxs)
		for _, ci := range colIdxs {
			if ci < 0 || ci >= len(st.columns) {
				continue
			}
			c := st.columns[ci]
			sets = append(sets, d.QuoteIdent(c.Name)+" = "+sqlLiteral(cols[ci], c))
		}
		if len(sets) > 0 {
			stmts = append(stmts, fmt.Sprintf("UPDATE %s SET %s WHERE %s", qualified, strings.Join(sets, ", "), whereForRow(r)))
		}
	}
	delRows := make([]int, 0, len(st.deletedRows))
	for r := range st.deletedRows {
		delRows = append(delRows, r)
	}
	sort.Ints(delRows)
	for _, r := range delRows {
		stmts = append(stmts, fmt.Sprintf("DELETE FROM %s WHERE %s", qualified, whereForRow(r)))
	}
	if len(stmts) == 0 {
		return
	}
	dispatch := ws.dispatch
	runAll := func(ctx context.Context) error {
		for _, q := range stmts {
			if _, err := sess.Exec(ctx, q); err != nil {
				return fmt.Errorf("%s: %w", q, err)
			}
		}
		return nil
	}
	if dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := runAll(ctx)
		cancel()
		if err != nil {
			ws.db.status = "Submit failed: " + err.Error()
			return
		}
		st.dirtyCells = map[[2]int]string{}
		st.deletedRows = map[int]bool{}
		ws.loadDBData(buf, update, w)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		err := runAll(ctx)
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				if err != nil {
					s.db.status = "Submit failed: " + err.Error()
					return
				}
				if cur := s.dbTabFor(buf); cur != nil {
					cur.dirtyCells = map[[2]int]string{}
					cur.deletedRows = map[int]bool{}
				}
				s.db.status = fmt.Sprintf("Submitted %d change(s)", len(stmts))
			})
			if err == nil {
				update(func(s *Workspace) { s.loadDBData(buf, update, w) })
			}
			if w != nil {
				w.Refresh()
			}
		})
	}()
}

func indexOfColumn(cols []database.ColumnInfo, name string) int {
	for i, c := range cols {
		if c.Name == name {
			return i
		}
	}
	return -1
}

// copyResultTSV renders rows as tab-separated text for the clipboard.
func copyResultTSV(res *database.Result) string {
	var b strings.Builder
	for _, row := range res.Rows {
		for i, v := range row {
			if i > 0 {
				b.WriteByte('\t')
			}
			if v != nil {
				b.WriteString(database.FormatValue(v))
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
