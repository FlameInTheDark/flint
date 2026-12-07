package workspace

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"
	"github.com/FlameInTheDark/flint/internal/secrets"
	"github.com/FlameInTheDark/flint/internal/ui"
	"github.com/FlameInTheDark/go-gpui-kit/component"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/style"
)

// dbConnectState is the New/Edit Connection dialog state. The form is
// ENGINE-DRIVEN: each engine declares its FieldSpecs (SQLite has a file
// path and no host/user at all; Mongo has hosts/authSource/TLS;
// Elasticsearch has a base URL + API key…), and the dialog renders
// exactly those fields. Switching engine rebuilds the inputs, carrying
// values over by target (host stays host, port resets to the new
// engine's default).
type dbConnectState struct {
	editingID      string
	project        bool
	existingParams map[string]string
	existingDSN    string

	nameInput ui.InputState
	nameF     gpui.FocusHandle
	groupInput ui.InputState
	groupF     gpui.FocusHandle

	engineID     string
	values       map[string]*ui.InputState // spec Key -> text/number/path/select value
	focuses      map[string]gpui.FocusHandle
	bools        map[string]bool // spec Key -> bool value
	pwInputs     map[string]*component.Input
	readOnly     bool
	shareProject bool
	err          string
	testing      bool
	scroll     *elements.ScrollHandle
	scrollTop  float32
}

func (st *dbConnectState) spec() []database.FieldSpec {
	def := database.EngineByID(st.engineID)
	if def == nil {
		return database.DefaultFormFields(0)
	}
	return def.FormFields()
}

// snapshotByTarget captures current values keyed by spec target so an
// engine switch can carry them into the new engine's fields.
func (st *dbConnectState) snapshotByTarget() (map[string]string, map[string]bool) {
	vals := map[string]string{}
	bools := map[string]bool{}
	for _, f := range st.spec() {
		switch f.Kind {
		case database.FieldBool:
			bools[f.Target] = st.bools[f.Key]
		case database.FieldPassword:
			if in := st.pwInputs[f.Key]; in != nil {
				vals[f.Target] = in.Text()
			}
		default:
			if in := st.values[f.Key]; in != nil {
				vals[f.Target] = in.String()
			}
		}
	}
	return vals, bools
}

// applyEngine switches the form to another engine, rebuilding inputs.
func (st *dbConnectState) applyEngine(id string) {
	prev := database.EngineByID(st.engineID)
	vals, bools := st.snapshotByTarget()
	st.engineID = id
	st.buildInputs(vals, bools, prev)
}

// buildInputs (re)creates the input widgets for the current engine's
// spec, seeding from snapshot values by target.
func (st *dbConnectState) buildInputs(vals map[string]string, bools map[string]bool, prev *database.EngineDef) {
	st.values = map[string]*ui.InputState{}
	st.focuses = map[string]gpui.FocusHandle{}
	st.pwInputs = map[string]*component.Input{}
	newBools := map[string]bool{}
	for _, f := range st.spec() {
		st.focuses[f.Key] = gpui.NewFocusHandle()
		v := vals[f.Target]
		// Port resets to the new engine's default on switch (a typed
		// 5432 would be wrong for MySQL).
		if f.Target == "port" && prev != nil && prev.ID != st.engineID {
			v = f.Default
		} else if v == "" {
			v = f.Default
		}
		switch f.Kind {
		case database.FieldBool:
			newBools[f.Key] = bools[f.Target] || v == "true"
		case database.FieldPassword:
			placeholder := f.Placeholder
			if st.editingID != "" && f.Target == "password" {
				placeholder = "Password (leave blank to keep saved)"
			}
			st.pwInputs[f.Key] = component.NewInput().Placeholder(placeholder).Masked().Width(360)
			if v != "" {
				st.pwInputs[f.Key].SetText(v)
			}
		default:
			in := &ui.InputState{}
			in.Set(v)
			st.values[f.Key] = in
		}
	}
	st.bools = newBools
}

func newDBConnectState(ws *Workspace, existing *database.Profile) *dbConnectState {
	st := &dbConnectState{
		nameF:          gpui.NewFocusHandle(),
		groupF:         gpui.NewFocusHandle(),
		scroll:         elements.NewScrollHandle(),
		engineID:       "postgres",
		existingParams: map[string]string{},
	}
	if database.EngineByID(st.engineID) == nil {
		if engines := database.Engines(); len(engines) > 0 {
			st.engineID = engines[0].ID
		}
	}
	var seedVals map[string]string
	var seedBools map[string]bool
	if existing != nil {
		st.editingID = existing.ID
		st.project = existing.Project
		st.shareProject = existing.Project
		st.existingDSN = existing.DSN
		st.existingParams = existing.Params
		st.nameInput.Set(existing.Name)
		st.groupInput.Set(existing.Group)
		st.readOnly = existing.ReadOnly
		st.engineID = existing.Engine
		seedVals = map[string]string{
			"host":     existing.Host,
			"database": existing.Database,
			"user":     existing.User,
			"ssl": existing.SSLMode,
			// dsn deliberately not seeded: it may embed a password.
			// Blank on save keeps the stored DSN.
		}
		if existing.Port != 0 {
			seedVals["port"] = strconv.Itoa(existing.Port)
		}
		seedBools = map[string]bool{}
		for k, v := range existing.Params {
			seedVals["param:"+k] = v
			seedBools["param:"+k] = v == "true"
		}
	}
	st.buildInputs(seedVals, seedBools, nil)
	return st
}

// fieldText returns an input's current text ("" when absent).
func (st *dbConnectState) fieldText(key string) string {
	if in := st.values[key]; in != nil {
		return in.String()
	}
	return ""
}

// profileFromDialog builds the Profile from the current form. It also
// returns the typed main password and typed secret-param values
// (plaintext — the caller vaults them before persisting).
func (st *dbConnectState) profileFromDialog() (database.Profile, string, map[string]string, error) {
	p := database.Profile{
		ID:       st.editingID,
		Name:     strings.TrimSpace(st.nameInput.String()),
		Group:    strings.TrimSpace(st.groupInput.String()),
		Engine:   st.engineID,
		ReadOnly: st.readOnly,
		Project:  st.shareProject || st.project,
		Params:   map[string]string{},
	}
	var password string
	secretParams := map[string]string{}
	if p.Engine == "" {
		return p, "", nil, fmt.Errorf("select an engine")
	}
	for _, f := range st.spec() {
		var val string
		switch f.Kind {
		case database.FieldBool:
			if st.bools[f.Key] {
				val = "true"
			}
		case database.FieldPassword:
			if in := st.pwInputs[f.Key]; in != nil {
				val = in.Text()
			}
		default:
			val = strings.TrimSpace(st.fieldText(f.Key))
		}
		if f.Required && val == "" && f.Kind != database.FieldPassword {
			return p, "", nil, fmt.Errorf("%s is required", f.Label)
		}
		target := f.Target
		switch {
		case target == "password":
			password = val
		case strings.HasPrefix(target, "param:") && f.Kind == database.FieldPassword:
			secretParams[strings.TrimPrefix(target, "param:")] = val
			if val != "" {
				p.Params[strings.TrimPrefix(target, "param:")] = val // plaintext until vaulted by the caller
			}
		case target == "host":
			p.Host = val
		case target == "port":
			if val != "" {
				n, err := strconv.Atoi(val)
				if err != nil || n < 0 || n > 65535 {
					return p, "", nil, fmt.Errorf("invalid port %q", val)
				}
				p.Port = n
			}
		case target == "database":
			p.Database = val
		case target == "user":
			p.User = val
		case target == "ssl":
			p.SSLMode = val
		case target == "dsn":
			if val != "" {
				p.DSN = val
			} else if st.editingID != "" {
				p.DSN = st.existingDSN // blank on edit keeps the saved DSN
			}
		case strings.HasPrefix(target, "param:"):
			key := strings.TrimPrefix(target, "param:")
			if val != "" {
				p.Params[key] = val
			}
		}
	}
	if def := database.EngineByID(p.Engine); def != nil && p.Port == 0 {
		p.Port = def.DefaultPort
	}
	if p.ID == "" {
		p.ID = newDBProfileID()
	}
	if p.Name == "" {
		p.Name = p.Engine
	}
	return p, password, secretParams, nil
}

func renderDBConnectDialog(ws *Workspace, st *dbConnectState, t ui.Theme, update updateFn, winW, winH float32, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) []gpui.Element {
	title := "New Data Source"
	if st.editingID != "" {
		title = "Edit Data Source"
	}
	engineLabel := st.engineID
	if def := database.EngineByID(st.engineID); def != nil {
		engineLabel = def.Name
	}
	engineBtn := dbSelectButton("dbconn-engine", engineLabel, t, func(pos geometry.Point[geometry.Pixels]) {
		var items []ui.MenuItem
		for _, def := range database.Engines() {
			def := def
			items = append(items, ui.MenuItem{Label: def.Name, HasCheck: true, Checked: def.ID == st.engineID, Action: func() {
				update(func(s *Workspace) { st.applyEngine(def.ID) })
				if w != nil {
					w.Refresh()
				}
			}})
		}
		openContext(items, pos)
	})

	labelCol := func(label string) gpui.Element {
		return elements.NewDiv().W(ui.Px(150)).FlexShrink(0).Child(elements.NewText(label).WithTextColor(t.Dim))
	}
	fieldRow := func(label string, control gpui.Element) gpui.Element {
		return elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(10)).H(ui.Px(34)).
			Child(labelCol(label)).
			Child(elements.NewDiv().Flex1().MinW_0().Child(control))
	}
	toggleRow := func(id, label string, on bool, flip func()) gpui.Element {
		bg := t.Surface2
		knob := t.Dim
		if on {
			bg = t.Accent
			knob = t.Text
		}
		pill := elements.NewDiv().ID(elements.ButtonID(id)).Flex().ItemsCenter().
			W(ui.Px(36)).H(ui.Px(20)).Rounded(ui.AbsPx(10)).Px(ui.DefPx(2)).BgColor(bg).CursorPointer()
		if on {
			pill = pill.JustifyEnd()
		}
		return elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(10)).H(ui.Px(30)).
			Child(pill.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
				update(func(s *Workspace) { flip() })
				win.Refresh()
			}).Child(elements.NewDiv().W(ui.Px(16)).H(ui.Px(16)).Rounded(ui.AbsPx(8)).BgColor(knob))).
			Child(elements.NewText(label).WithTextColor(t.Text))
	}

	renderField := func(f database.FieldSpec) gpui.Element {
		var control gpui.Element
		switch f.Kind {
		case database.FieldBool:
			on := st.bools[f.Key]
			control = toggleRow("dbconn-field-"+f.Key, f.Label, on, func() { st.bools[f.Key] = !st.bools[f.Key] })
			// Bool rows carry their own label; skip the label column.
			col := elements.NewDiv().Flex().FlexCol()
			if f.Help != "" {
				col = col.Child(elements.NewDiv().Pl(ui.DefPx(46)).Child(elements.NewText(f.Help).WithTextColor(t.Overlay)))
			}
			return elements.NewDiv().Flex().FlexCol().Child(control).Child(col)
		case database.FieldPassword:
			control = st.pwInputs[f.Key]
		case database.FieldSelect:
			cur := st.fieldText(f.Key)
			curLabel := cur
			for _, o := range f.Options {
				if o.Value == cur {
					curLabel = o.Label
					if curLabel == "" {
						curLabel = o.Value
					}
				}
			}
			if curLabel == "" && len(f.Options) > 0 {
				curLabel = f.Options[0].Label
			}
			key := f.Key
			control = dbSelectButton("dbconn-field-"+key, curLabel, t, func(pos geometry.Point[geometry.Pixels]) {
				var items []ui.MenuItem
				for _, o := range f.Options {
					o := o
					label := o.Label
					if label == "" {
						label = o.Value
					}
					items = append(items, ui.MenuItem{Label: label, HasCheck: true, Checked: o.Value == cur, Action: func() {
						update(func(s *Workspace) {
							if in := st.values[key]; in != nil {
								in.Set(o.Value)
							}
						})
						if w != nil {
							w.Refresh()
						}
					}})
				}
				openContext(items, pos)
			})
		case database.FieldPath:
			key := f.Key
			input := st.values[key]
			browse := ui.Button("dbconn-browse-"+key, "Browse…", t, false, func(win *gpui.Window) {
				if ws.promptPath != nil && input != nil {
					if path, ok := ws.promptPath(platform.FileDialogOptions{Files: true, Prompt: "Select database file"}); ok && path != "" {
						update(func(s *Workspace) { input.Set(path) })
						win.Refresh()
					}
					return
				}
				ws.OpenPrompt("Database file path", input.String(), "OK", func(ws *Workspace, text string) error {
					if input != nil {
						input.Set(strings.TrimSpace(text))
					}
					return nil
				})
			})
			control = elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(6)).
				Child(elements.NewDiv().Flex1().MinW_0().Child(ui.RenderInput(ui.InputConfig{
					ID: "dbconn-field-" + key, State: input, Theme: t, Placeholder: f.Placeholder, Focus: st.focuses[key],
					Update: func(ff func(*ui.InputState)) { update(func(s *Workspace) { ff(input) }) },
				}))).
				Child(browse)
		default:
			key := f.Key
			input := st.values[key]
			control = ui.RenderInput(ui.InputConfig{
				ID: "dbconn-field-" + key, State: input, Theme: t, Placeholder: f.Placeholder, Focus: st.focuses[key],
				Update: func(ff func(*ui.InputState)) { update(func(s *Workspace) { ff(input) }) },
			})
		}
		row := fieldRow(f.Label, control)
		if f.Help != "" {
			return elements.NewDiv().Flex().FlexCol().Child(row).
				Child(elements.NewDiv().Pl(ui.DefPx(160)).Child(elements.NewText(f.Help).WithTextColor(t.Overlay)))
		}
		return row
	}

	body := func() gpui.Element {
		persistScroll(st.scroll, &st.scrollTop)
		col := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowYScroll().TrackScroll(st.scroll).Px(ui.DefPx(16)).Py(ui.DefPx(10)).Gap(ui.DefPx(2))
		col = col.Child(fieldRow("Name", ui.RenderInput(ui.InputConfig{
			ID: "dbconn-Name", State: &st.nameInput, Theme: t, Placeholder: "Local " + engineLabel, Focus: st.nameF,
			Update: func(f func(*ui.InputState)) { update(func(s *Workspace) { f(&st.nameInput) }) },
		})))
		col = col.Child(fieldRow("Folder", ui.RenderInput(ui.InputConfig{
			ID: "dbconn-Group", State: &st.groupInput, Theme: t, Placeholder: "(root) — e.g. Production", Focus: st.groupF,
			Update: func(f func(*ui.InputState)) { update(func(s *Workspace) { f(&st.groupInput) }) },
		})))
		col = col.Child(fieldRow("Engine", engineBtn))
		advancedSeen := false
		for _, f := range st.spec() {
			if f.Section == "advanced" && !advancedSeen {
				advancedSeen = true
				col = col.Child(elements.NewDiv().Pt(ui.DefPx(8)).Pb(ui.DefPx(2)).
					Child(elements.NewText("ADVANCED").WithTextColor(t.Overlay)))
			}
			col = col.Child(renderField(f))
		}
		col = col.Child(toggleRow("dbconn-readonly", "Read-only (reject writes)", st.readOnly, func() { st.readOnly = !st.readOnly }))
		if !st.project {
			col = col.Child(toggleRow("dbconn-share", "Share with project (.flint/connections.json, secret-free)", st.shareProject, func() { st.shareProject = !st.shareProject }))
		}
		if st.err != "" {
			col = col.Child(elements.NewDiv().Py(ui.DefPx(4)).Child(elements.NewText(st.err).WithTextColor(t.Red)))
		}
		footer := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(8)).BorderT_1().BorderColor(t.Surface1).Px(ui.DefPx(16)).Py(ui.DefPx(10)).
			Child(ui.Button("dbconn-test", map[bool]string{true: "Testing…", false: "Test Connection"}[st.testing], t, false, func(win *gpui.Window) {
				testConnectDialog(ws, st, update, win)
			})).
			Child(elements.NewDiv().FlexGrow(1)).
			Child(ui.Button("dbconn-cancel", "Cancel", t, false, func(win *gpui.Window) {
				update(func(s *Workspace) { s.dbConnect = nil })
				win.Refresh()
			})).
			Child(ui.Button("dbconn-save", "Save", t, true, func(win *gpui.Window) {
				saveConnectDialog(ws, st, update, win)
			}))
		// Footer is pinned OUTSIDE the scroll area: fields scroll under
		// it, the buttons never move or clip (the old layout put the
		// footer inside the scrolled column).
		outer := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowHidden()
		return outer.Child(col).Child(footer)
	}
	return ui.RenderModal(ui.ModalConfig{
		Theme: t, Title: title, Width: 640, Height: 520,
		WindowSize: geometry.SizePixels(winW, winH),
		Focus:      ws.FocusModal,
		Body:       body,
		OnClose: func(win *gpui.Window) {
			update(func(s *Workspace) { s.dbConnect = nil })
			win.Refresh()
		},
	})
}

// dbSelectButton is a Flint-styled dropdown trigger: a bordered button
// whose menu opens through the root popup layer (openContext), so it
// always paints above modal siblings — unlike anchored in-tree popups.
func dbSelectButton(id, label string, t ui.Theme, open func(pos geometry.Point[geometry.Pixels])) *elements.Div {
	return dbSelectButtonW(id, label, t, 260, open)
}

func dbSelectButtonW(id, label string, t ui.Theme, width float32, open func(pos geometry.Point[geometry.Pixels])) *elements.Div {
	return elements.NewDiv().ID(elements.ButtonID(id)).
		Flex().FlexShrink(0).ItemsCenter().Gap(ui.DefPx(6)).
		W(ui.Px(width)).H(ui.Px(26)).Px(ui.DefPx(8)).
		BgColor(t.EditorBg).Border_1().BorderColor(t.Surface2).Rounded(ui.AbsPx(4)).
		CursorPointer().WhitespaceNowrap().OverflowHidden().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
		Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().Child(elements.NewText(label).WithTextColor(t.Text))).
		Child(ui.ChevronIcon(t.Dim, false)).
		OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
			open(ev.Down.Position)
			win.Refresh()
		})
}

func testConnectDialog(ws *Workspace, st *dbConnectState, update updateFn, w *gpui.Window) {
	if st.testing {
		return
	}
	p, password, secretParams, err := st.profileFromDialog()
	if err != nil {
		st.err = err.Error()
		return
	}
	st.testing = true
	st.err = ""
	// The dialog passwords go straight to the connector (never stored
	// until Save): the secret func returns typed values for any ref the
	// driver asks about (main password or secret params).
	secretFn := func(ref string) (string, error) {
		if ref == p.PasswordRef {
			return password, nil
		}
		for _, v := range secretParams {
			if ref == v {
				return v, nil
			}
		}
		if password != "" {
			return password, nil
		}
		return "", nil
	}
	dispatch := ws.dispatch
	if dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		sess, err := database.ConnectProfile(ctx, p, secretFn)
		if err == nil {
			err = sess.Ping(ctx)
			_ = sess.Close()
		}
		cancel()
		st.testing = false
		if err != nil {
			st.err = "Connection failed: " + err.Error()
		} else {
			st.err = ""
			ws.db.status = "Connected to " + p.DisplayName()
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		sess, err := database.ConnectProfile(ctx, p, secretFn)
		if err == nil {
			err = sess.Ping(ctx)
			_ = sess.Close()
		}
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				cur := s.dbConnect
				if cur == nil {
					return
				}
				cur.testing = false
				if err != nil {
					cur.err = "Connection failed: " + err.Error()
				} else {
					cur.err = ""
					s.db.status = "Connected to " + p.DisplayName()
				}
			})
			if w != nil {
				w.Refresh()
			}
		})
	}()
}

func saveConnectDialog(ws *Workspace, st *dbConnectState, update updateFn, w *gpui.Window) {
	p, password, secretParams, err := st.profileFromDialog()
	if err != nil {
		st.err = err.Error()
		return
	}
	vault := ws.dbVault()
	// Main password -> vault (blank on edit keeps the old one).
	if password != "" {
		if verr := vault.Set(secrets.VaultKey(p.ID), password); verr != nil {
			st.err = "Storing password failed: " + verr.Error()
			return
		}
		p.PasswordRef = secrets.VaultKey(p.ID)
	} else if st.editingID != "" {
		if existing, ok := ws.dbProfile(st.editingID); ok {
			p.PasswordRef = existing.PasswordRef
		}
	}
	// Secret params (e.g. Elastic API key): typed values go to the
	// vault and the profile keeps only the vault key as the param value.
	for key, val := range secretParams {
		if val != "" {
			vk := "database/" + p.ID + "/param/" + key
			if verr := vault.Set(vk, val); verr != nil {
				st.err = "Storing secret failed: " + verr.Error()
				return
			}
			p.Params[key] = vk
		} else if old, ok := st.existingParams[key]; ok {
			p.Params[key] = old
		}
	}
	if p.Params == nil {
		p.Params = map[string]string{}
	}
	update(func(s *Workspace) {
		replaced := false
		for i := range s.db.profiles {
			if s.db.profiles[i].ID == p.ID {
				s.db.profiles[i] = p
				replaced = true
				break
			}
		}
		if !replaced {
			s.db.profiles = append(s.db.profiles, p)
		}
		if sess, ok := s.db.sessions[p.ID]; ok {
			_ = sess.Close()
			delete(s.db.sessions, p.ID)
			delete(s.db.schemas, p.ID)
		}
		if serr := s.saveDBProfiles(); serr != nil {
			s.dbConnect.err = "Saving failed: " + serr.Error()
			return
		}
		s.dbConnect = nil
		s.db.status = "Saved data source " + p.DisplayName()
	})
	if w != nil {
		w.Refresh()
	}
}

// fillFromURL pre-fills the dialog from a connection URL
// (scheme://user:pass@host:port/db?params), mapping the scheme to an
// engine and values onto field targets.
func (st *dbConnectState) fillFromURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	engineByScheme := map[string]string{
		"postgres": "postgres", "postgresql": "postgres",
		"mysql": "mysql", "mariadb": "mysql",
		"mongodb": "mongodb", "mongodb+srv": "mongodb",
		"redis": "redis", "rediss": "redis",
		"clickhouse": "clickhouse", "clickhouses": "clickhouse",
		"sqlserver": "sqlserver",
	}
	id, ok := engineByScheme[strings.ToLower(u.Scheme)]
	if !ok {
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	st.applyEngine(id)
	set := func(target, v string) {
		if v == "" {
			return
		}
		for _, f := range st.spec() {
			if f.Target != target {
				continue
			}
			switch f.Kind {
			case database.FieldPassword:
				if in := st.pwInputs[f.Key]; in != nil {
					in.SetText(v)
				}
			case database.FieldBool:
				st.bools[f.Key] = v == "true"
			default:
				if in := st.values[f.Key]; in != nil {
					in.Set(v)
				}
			}
		}
	}
	set("host", u.Hostname())
	set("port", u.Port())
	set("database", strings.Trim(u.Path, "/"))
	if u.User != nil {
		set("user", u.User.Username())
		if pw, has := u.User.Password(); has {
			for _, f := range st.spec() {
				if f.Target == "password" {
					if in := st.pwInputs[f.Key]; in != nil {
						in.SetText(pw)
					}
				}
			}
		}
	}
	q := u.Query()
	if v := q.Get("sslmode"); v != "" {
		set("ssl", v)
	} else if q.Get("tls") == "true" || strings.HasSuffix(strings.ToLower(u.Scheme), "s") {
		set("ssl", "require")
	}
	return nil
}
