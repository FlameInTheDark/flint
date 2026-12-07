package workspace

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"
	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/secrets"
	"github.com/FlameInTheDark/flint/internal/ui"
	"github.com/FlameInTheDark/go-gpui-kit/component"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/style"

	gc "github.com/FlameInTheDark/go-gpui/color"
)

// ---------- shared small builders ----------

func dbIconBtn(id, icon, tip string, t ui.Theme, onClick func(*gpui.Window)) *elements.Div {
	return elements.NewDiv().ID(elements.ButtonID(id)).Flex().FlexShrink(0).ItemsCenter().JustifyCenter().
		W(ui.Px(23)).H(ui.Px(23)).Rounded(ui.AbsPx(4)).CursorPointer().
		TooltipBuilder(ui.Tooltip(tip)).
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
		Child(ui.ToolbarIcon(icon, t.Dim)).
		OnClick(func(_ gpui.ClickEvent, w *gpui.Window) { onClick(w) })
}

func dbPanelHeader(t ui.Theme, title string, buttons ...gpui.Element) *elements.Div {
	h := elements.NewDiv().Flex().ItemsCenter().H(ui.Px(32)).FlexShrink(0).Gap(ui.DefPx(3)).Px(ui.DefPx(8)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1).
		Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().
			Child(elements.NewText(title).WithTextColor(t.Text)))
	for _, b := range buttons {
		h = h.Child(b)
	}
	return h
}

// ---------- Database tool window ----------

type dbTreeRow struct {
	key       string
	label     string
	sub       string
	depth     int
	kind      string // folder|profile|schema|category|table|column|key|fk|index|sequence
	profileID string
	schema    string
	name      string
	table     string // owning table for leaf/category rows under a table
	category  string // tables|views|columns|keys|foreign keys|indexes|routines|sequences
	pk, fk    bool
	connected bool
	connecting bool
	hasKids   bool
	expanded  bool
	color     string
}

// dbTreeRows flattens the IntelliJ-style Database tree:
// folders -> data sources -> schemas -> tables/views/routines/sequences
// -> table -> columns/keys/foreign keys/indexes.
func (ws *Workspace) dbTreeRows() []dbTreeRow {
	ws.ensureDBProfiles()
	filter := strings.ToLower(strings.TrimSpace(ws.db.filterInput.String()))
	matches := func(s string) bool {
		return filter == "" || strings.Contains(strings.ToLower(s), filter)
	}
	// Folder order: explicitly created folders first (in creation
	// order), then groups implied by profiles in encounter order.
	var groupNames []string
	seenGroup := map[string]bool{}
	for _, g := range ws.db.folders {
		if !seenGroup[g] {
			seenGroup[g] = true
			groupNames = append(groupNames, g)
		}
	}
	for _, p := range ws.db.profiles {
		if p.Group != "" && !seenGroup[p.Group] {
			seenGroup[p.Group] = true
			groupNames = append(groupNames, p.Group)
		}
	}

	var rows []dbTreeRow
	appendProfile := func(p database.Profile, depth int) {
		connected := ws.dbSession(p.ID) != nil
		expanded := ws.db.expanded[p.ID]
		row := dbTreeRow{
			key: "p:" + p.ID, label: p.DisplayName(), sub: p.Endpoint(), depth: depth, kind: "profile",
			profileID: p.ID, name: p.ID, connected: connected, connecting: ws.db.connecting[p.ID],
			hasKids: connected, expanded: expanded, color: p.Color,
		}
		// Filter: show the profile when it, a schema, or a loaded table matches.
		profileMatch := matches(p.DisplayName() + " " + p.Endpoint() + " " + p.Group)
		schemaMatch := false
		if filter != "" {
			for _, sch := range ws.db.schemas[p.ID] {
				if matches(sch) {
					schemaMatch = true
				}
				if info, ok := ws.db.schemaCache[p.ID+"|"+sch]; ok {
					for _, t := range info.Tables {
						if matches(t.Name) {
							schemaMatch = true
						}
					}
				}
			}
		}
		if filter != "" && !profileMatch && !schemaMatch {
			return
		}
		rows = append(rows, row)
		if !connected || (!expanded && filter == "") {
			return
		}
		for _, schema := range ws.db.schemas[p.ID] {
			skey := p.ID + "|" + schema
			sinfo, loaded := ws.db.schemaCache[skey]
			sExp := ws.db.expanded["s:"+skey] || filter != ""
			srow := dbTreeRow{
				key: "s:" + skey, label: schema, depth: depth + 1, kind: "schema",
				profileID: p.ID, schema: schema, name: schema, connected: true,
				expanded: sExp, hasKids: loaded && (len(sinfo.Tables) > 0 || len(sinfo.Routines) > 0 || len(sinfo.Sequences) > 0),
			}
			if filter != "" && !matches(schema) && !profileMatch {
				// Schema shown only when a child matches (checked below).
				hasMatch := false
				if loaded {
					for _, t := range sinfo.Tables {
						if matches(t.Name) {
							hasMatch = true
						}
					}
				}
				if !hasMatch {
					continue
				}
			}
			rows = append(rows, srow)
			if !sExp || !loaded {
				continue
			}
			var tables, views []database.TableInfo
			isKV := false
			if sess := ws.dbSession(p.ID); sess != nil && sess.Engine() != nil && sess.Engine().Category == database.CategoryKeyValue {
				isKV = true
			}
			for _, t := range sinfo.Tables {
				if t.Kind == "view" || t.Kind == "materialized view" {
					views = append(views, t)
				} else {
					tables = append(tables, t)
				}
			}
			appendTable := func(t database.TableInfo, depth int) {
				tkey := "t:" + p.ID + "|" + schema + "|" + t.Name
				tExp := ws.db.expanded[tkey] || filter != ""
				rows = append(rows, dbTreeRow{
					key: tkey, label: t.Name, sub: t.Kind, depth: depth, kind: "table",
					profileID: p.ID, schema: schema, name: t.Name, table: t.Name,
					connected: true, expanded: tExp, hasKids: len(t.Columns) > 0,
				})
				if !tExp {
					return
				}
				cat := func(name string, count int) (dbTreeRow, bool) {
					ckey := tkey + "|" + name
					return dbTreeRow{
						key: ckey, label: name, sub: strconv.Itoa(count), depth: depth + 1, kind: "category",
						profileID: p.ID, schema: schema, name: name, table: t.Name, category: name,
						expanded: ws.db.expanded[ckey] || filter != "", hasKids: count > 0,
					}, count > 0
				}
				if crow, ok := cat("columns", len(t.Columns)); ok {
					rows = append(rows, crow)
					if crow.expanded {
						for _, c := range t.Columns {
							if filter != "" && !matches(c.Name+" "+c.Type) && !matches(t.Name) {
								continue
							}
							rows = append(rows, dbTreeRow{
								key: tkey + "|col:" + c.Name, label: c.Name, sub: c.Type, depth: depth + 2, kind: "column",
								profileID: p.ID, schema: schema, name: c.Name, table: t.Name, category: "columns",
								pk: c.PK, fk: c.FKRef != "",
							})
						}
					}
				}
				var pkCols []string
				var fkCols []database.ColumnInfo
				for _, c := range t.Columns {
					if c.PK {
						pkCols = append(pkCols, c.Name)
					}
					if c.FKRef != "" {
						fkCols = append(fkCols, c)
					}
				}
				if crow, ok := cat("keys", boolToInt(len(pkCols) > 0)); ok {
					rows = append(rows, crow)
					if crow.expanded {
						rows = append(rows, dbTreeRow{
							key: tkey + "|key:pk", label: "key #1", sub: "(" + strings.Join(pkCols, ", ") + ")",
							depth: depth + 2, kind: "key", profileID: p.ID, schema: schema, name: "key #1",
							table: t.Name, category: "keys", pk: true,
						})
					}
				}
				if crow, ok := cat("foreign keys", len(fkCols)); ok {
					rows = append(rows, crow)
					if crow.expanded {
						for i, c := range fkCols {
							rows = append(rows, dbTreeRow{
								key: fmt.Sprintf("%s|fk:%d", tkey, i), label: fmt.Sprintf("foreign-key #%d", i+1),
								sub: "(" + c.Name + ") → " + c.FKRef, depth: depth + 2, kind: "fk",
								profileID: p.ID, schema: schema, name: c.Name, table: t.Name, category: "foreign keys", fk: true,
							})
						}
					}
				}
				if crow, ok := cat("indexes", len(t.Indexes)); ok {
					rows = append(rows, crow)
					if crow.expanded {
						for _, ix := range t.Indexes {
							sub := "(" + strings.Join(ix.Columns, ", ") + ")"
							if ix.Unique {
								sub = "unique " + sub
							}
							rows = append(rows, dbTreeRow{
								key: tkey + "|idx:" + ix.Name, label: ix.Name, sub: sub, depth: depth + 2, kind: "index",
								profileID: p.ID, schema: schema, name: ix.Name, table: t.Name, category: "indexes",
							})
						}
					}
				}
			}
			appendCategory := func(name string, items []database.TableInfo) {
				if len(items) == 0 {
					return
				}
				ckey := skey + "|" + name
				rows = append(rows, dbTreeRow{
					key: "c:" + ckey, label: name, sub: strconv.Itoa(len(items)), depth: depth + 2, kind: "category",
					profileID: p.ID, schema: schema, name: name, category: name,
					expanded: ws.db.expanded["c:"+ckey] || ws.db.expanded[ckey] || filter != "", hasKids: true,
				})
				// Category expansion state lives under the same key the
				// toggle writes ("c:<pid>|<schema>|<category>").
				if !(ws.db.expanded["c:"+ckey] || filter != "") {
					return
				}
				for _, t := range items {
					if filter != "" && !matches(t.Name) && !matches(schema) && !profileMatch {
						continue
					}
					appendTable(t, depth+3)
				}
			}
			appendKVKeyGroups := func(items []database.TableInfo, depth int) {
				var visible []database.TableInfo
				for _, t := range items {
					if filter == "" || matches(t.Name) {
						visible = append(visible, t)
					}
				}
				if len(visible) == 0 {
					return
				}
				root := buildKVKeyTree(visible)
				var emit func(n *kvKeyNode, depth int)
				emit = func(n *kvKeyNode, depth int) {
					for _, seg := range n.order {
						child := n.children[seg]
						if child.self != nil {
							t := *child.self
							kkey := "t:" + p.ID + "|" + schema + "|" + t.Name
							hasKids := len(child.children) > 0
							exp := ws.db.expanded[kkey] || filter != ""
							rows = append(rows, dbTreeRow{
								key: kkey, label: seg, sub: kvKeySub(t), depth: depth, kind: "table",
								profileID: p.ID, schema: schema, name: t.Name, table: t.Name,
								connected: true, expanded: exp, hasKids: hasKids,
							})
							if hasKids && exp {
								emit(child, depth+1)
							}
							continue
						}
						fkey := "kvf:" + p.ID + "|" + schema + "|" + child.prefix
						exp := ws.db.expanded[fkey] || filter != ""
						rows = append(rows, dbTreeRow{
							key: fkey, label: seg, sub: strconv.Itoa(child.count), depth: depth, kind: "category",
							profileID: p.ID, schema: schema, name: child.prefix, category: "kvfolder",
							expanded: exp, hasKids: true,
						})
						if exp {
							emit(child, depth+1)
						}
					}
				}
				emit(root, depth)
			}
			if isKV {
				appendKVKeyGroups(tables, depth+2)
			} else {
				appendCategory("tables", tables)
				appendCategory("views", views)
			}
			if len(sinfo.Routines) > 0 {
				ckey := skey + "|routines"
				rows = append(rows, dbTreeRow{
					key: "c:" + ckey, label: "routines", sub: strconv.Itoa(len(sinfo.Routines)), depth: depth + 2, kind: "category",
					profileID: p.ID, schema: schema, name: "routines", category: "routines",
					expanded: ws.db.expanded["c:"+ckey] || filter != "", hasKids: true,
				})
				if ws.db.expanded["c:"+ckey] || filter != "" {
					for _, r := range sinfo.Routines {
						sub := r.Kind
						if r.Return != "" {
							sub += " → " + r.Return
						}
						rows = append(rows, dbTreeRow{
							key: ckey + ":" + r.Name, label: r.Name, sub: sub, depth: depth + 3, kind: "index",
							profileID: p.ID, schema: schema, name: r.Name, category: "routines",
						})
					}
				}
			}
			if len(sinfo.Sequences) > 0 {
				ckey := skey + "|sequences"
				rows = append(rows, dbTreeRow{
					key: "c:" + ckey, label: "sequences", sub: strconv.Itoa(len(sinfo.Sequences)), depth: depth + 2, kind: "category",
					profileID: p.ID, schema: schema, name: "sequences", category: "sequences",
					expanded: ws.db.expanded["c:"+ckey] || filter != "", hasKids: true,
				})
				if ws.db.expanded["c:"+ckey] || filter != "" {
					for _, sq := range sinfo.Sequences {
						rows = append(rows, dbTreeRow{
							key: ckey + ":" + sq.Name, label: sq.Name, sub: sq.Type, depth: depth + 3, kind: "sequence",
							profileID: p.ID, schema: schema, name: sq.Name, category: "sequences",
						})
					}
				}
			}
		}
	}
	for _, g := range groupNames {
		var inGroup []database.Profile
		for _, p := range ws.db.profiles {
			if p.Group == g {
				inGroup = append(inGroup, p)
			}
		}
		gkey := "g:" + g
		rows = append(rows, dbTreeRow{
			key: gkey, label: g, depth: 0, kind: "folder", name: g,
			expanded: ws.db.expanded[gkey], hasKids: len(inGroup) > 0,
		})
		if ws.db.expanded[gkey] || filter != "" {
			for _, p := range inGroup {
				appendProfile(p, 1)
			}
		}
	}
	for _, p := range ws.db.profiles {
		if p.Group == "" {
			appendProfile(p, 0)
		}
	}
	return rows
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// dbTreeRowW is a tree row's natural content width (the tree scrolls
// horizontally instead of shrinking rows into overlap).
func dbTreeRowW(ws *Workspace, row dbTreeRow) float32 {
	advance := ws.CharAdvance
	if advance <= 0 {
		advance = 7.5
	}
	rowW := float32(row.depth*14+100) + float32(len([]rune(row.label)))*advance
	if row.sub != "" {
		rowW += 10 + float32(len([]rune(row.sub)))*advance
	}
	if row.connecting {
		rowW += 76
	}
	return rowW
}

func dbTreeRowEl(ws *Workspace, row dbTreeRow, contentW float32, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) *elements.Div {
	sel := ws.db.hasSel && ws.db.sel.profileID == row.profileID &&
		((row.kind == "profile" && ws.db.sel.kind == "profile") ||
			(row.kind == "schema" && ws.db.sel.kind == "schema" && ws.db.sel.schema == row.schema) ||
			(row.kind == "table" && ws.db.sel.kind == "table" && ws.db.sel.schema == row.schema && ws.db.sel.name == row.name))
	if row.kind == "folder" && ws.db.hasSel && ws.db.sel.kind == "folder" && ws.db.sel.name == row.name {
		sel = true
	}
	// Natural content width, stretched to the widest row so the
	// selection/hover highlight spans the full scroll width like
	// IntelliJ's tree (rows never shrink; the tree pans instead).
	rowW := dbTreeRowW(ws, row)
	if contentW > 0 {
		if minW := contentW - float32(row.depth*14); rowW < minW {
			rowW = minW
		}
	}
	el := elements.NewDiv().ID(elements.ButtonID("dbrow-" + row.key)).W(ui.Px(rowW)).
		Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(5)).
		H(ui.Px(24)).Px(ui.DefPx(4)).Ml(ui.Px(float32(row.depth * 14))).
		Rounded(ui.AbsPx(4)).CursorPointer().WhitespaceNowrap().OverflowHidden().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) })
	if sel {
		el = el.BgColor(t.Accent)
	}
	labelCol := t.Text
	subCol := t.Dim
	if sel {
		labelCol = gc.RGB(0xFFFFFF).Hsla()
		subCol = gc.RGB(0xFFFFFF).Hsla().Alpha(0.75)
	}

	// Chevron for expandable kinds.
	expandable := row.kind == "profile" || row.kind == "schema" || row.kind == "table" || row.kind == "category" || row.kind == "folder"
	if expandable {
		chev := elements.NewDiv().Flex().ItemsCenter().JustifyCenter().W(ui.Px(16)).H(ui.Px(16)).FlexShrink(0).
			Child(ui.ChevronIcon(t.Dim, row.expanded))
		if row.hasKids || row.kind == "profile" || row.kind == "folder" {
			chev = chev.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
				win.StopPropagation()
				update(func(s *Workspace) { s.toggleDBRow(row, update, win) })
				win.Refresh()
			})
		}
		el = el.Child(chev)
	} else {
		el = el.Child(elements.NewDiv().W(ui.Px(16)).FlexShrink(0))
	}

	// Leading icon by kind.
	switch row.kind {
	case "profile":
		dot := t.Overlay
		if row.connected {
			dot = t.Green
		} else if row.connecting {
			dot = t.Accent
		}
		el = el.Child(elements.NewDiv().W(ui.Px(8)).H(ui.Px(8)).Rounded(ui.AbsPx(4)).BgColor(dot).FlexShrink(0))
		iconCol := t.Sky
		if sel {
			iconCol = labelCol
		} else if row.color != "" {
			if c, err := parseHexColor(row.color); err == nil {
				iconCol = c
			}
		}
		el = el.Child(ui.ToolbarIcon("database", iconCol))
	case "folder":
		el = el.Child(ui.ToolbarIcon("folder", t.Sky))
	case "schema":
		el = el.Child(ui.ToolbarIcon("folder", t.Yellow))
	case "category":
		el = el.Child(ui.ToolbarIcon("folder", t.Sky))
	case "table":
		if icon, col, ok := kvTypeVisual(t, row.sub); ok {
			el = el.Child(ui.ToolbarIcon(icon, col))
		} else {
			el = el.Child(ui.ToolbarIcon("table", t.Teal))
		}
	case "column":
		if row.pk {
			el = el.Child(ui.ToolbarIcon("key", t.Orange))
		} else if row.fk {
			el = el.Child(ui.ToolbarIcon("key", t.Sky))
		} else {
			el = el.Child(ui.ToolbarIcon("column", t.Dim))
		}
	case "key":
		el = el.Child(ui.ToolbarIcon("key", t.Orange))
	case "fk":
		el = el.Child(ui.ToolbarIcon("key", t.Sky))
	case "index":
		el = el.Child(ui.ToolbarIcon("index", t.Dim))
	case "sequence":
		el = el.Child(ui.ToolbarIcon("hash", t.Dim))
	}

	el = el.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().
		Child(elements.NewText(row.label).WithTextColor(labelCol)))
	if row.sub != "" {
		el = el.Child(elements.NewDiv().FlexShrink(0).Ml(ui.Px(4)).WhitespaceNowrap().
			Child(elements.NewText(row.sub).WithTextColor(subCol)))
	}
	if row.connecting {
		el = el.Child(elements.NewText("connecting…").WithTextColor(t.Accent))
	}

	el = el.OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
		openData := row.kind == "table" && ev.Down.ClickCount >= 2
		update(func(s *Workspace) {
			switch row.kind {
			case "column", "key", "fk", "index":
				s.db.sel = dbSelection{kind: "table", profileID: row.profileID, schema: row.schema, name: row.table}
			case "sequence":
				s.db.sel = dbSelection{kind: "schema", profileID: row.profileID, schema: row.schema}
			case "category":
				if row.table != "" {
					s.db.sel = dbSelection{kind: "table", profileID: row.profileID, schema: row.schema, name: row.table}
				} else {
					s.db.sel = dbSelection{kind: "schema", profileID: row.profileID, schema: row.schema}
				}
			case "folder":
				s.db.sel = dbSelection{kind: "folder", name: row.name}
			default:
				s.db.sel = dbSelection{kind: row.kind, profileID: row.profileID, schema: row.schema, name: row.name}
			}
			s.db.hasSel = true
			switch row.kind {
			case "profile":
				p, _ := s.dbProfile(row.profileID)
				if s.dbSession(p.ID) == nil {
					s.connectDBProfileAsync(p, update, win)
				} else {
					s.db.expanded[row.profileID] = !s.db.expanded[row.profileID]
					if s.db.expanded[row.profileID] {
						if sch := s.dbDefaultSchema(p); sch != "" {
							s.db.expanded["s:"+p.ID+"|"+sch] = true
							s.loadDBSchemaAsync(p.ID, sch, update, win)
						}
					}
				}
			case "schema", "category", "folder":
				s.toggleDBRow(row, update, win)
			case "table":
				if openData {
					p, _ := s.dbProfile(row.profileID)
					s.openDBObject(p, row.schema, row.name, "")
				} else {
					s.toggleDBRow(row, update, win)
				}
			}
		})
		win.Refresh()
		if openData {
			win.Focus(ws.FocusEditor)
		}
	})
	el = el.OnRightDown(func(ev platform.MouseDownEvent, win *gpui.Window) {
		items := dbRowContext(ws, row, update, win)
		if len(items) > 0 {
			openContext(items, ev.Position)
		}
		win.Refresh()
	})
	return el
}

func parseHexColor(s string) (gc.Hsla, error) {
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return gc.Hsla{}, fmt.Errorf("bad hex color")
	}
	n, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return gc.Hsla{}, err
	}
	return gc.RGB(uint32(n)).Hsla(), nil
}

// toggleDBRow expands/collapses a tree row, loading async where needed
// and seeding sensible defaults (schema -> tables, table -> columns).
func (ws *Workspace) toggleDBRow(row dbTreeRow, update updateFn, w *gpui.Window) {
	switch row.kind {
	case "folder":
		key := "g:" + row.name
		ws.db.expanded[key] = !ws.db.expanded[key]
	case "profile":
		p, _ := ws.dbProfile(row.profileID)
		if ws.dbSession(p.ID) == nil {
			ws.connectDBProfileAsync(p, update, w)
			return
		}
		ws.db.expanded[row.profileID] = !ws.db.expanded[row.profileID]
		if ws.db.expanded[row.profileID] {
			if sch := ws.dbDefaultSchema(p); sch != "" {
				ws.db.expanded["s:"+p.ID+"|"+sch] = true
				ws.db.expanded["c:"+p.ID+"|"+sch+"|tables"] = true
				ws.loadDBSchemaAsync(p.ID, sch, update, w)
			}
		}
	case "schema":
		key := "s:" + row.profileID + "|" + row.schema
		ws.db.expanded[key] = !ws.db.expanded[key]
		if ws.db.expanded[key] {
			ws.loadDBSchemaAsync(row.profileID, row.schema, update, w)
			ws.db.expanded["c:"+row.profileID+"|"+row.schema+"|tables"] = true
		}
	case "category":
		ws.db.expanded[row.key] = !ws.db.expanded[row.key]
	case "table":
		tkey := "t:" + row.profileID + "|" + row.schema + "|" + row.name
		ws.db.expanded[tkey] = !ws.db.expanded[tkey]
		if ws.db.expanded[tkey] {
			ws.db.expanded[tkey+"|columns"] = true
		}
	}
}

// refreshDBProfile reloads the schema list and clears cached schemas.
func (ws *Workspace) refreshDBProfile(p database.Profile, update updateFn, w *gpui.Window) {
	for k := range ws.db.schemaCache {
		if strings.HasPrefix(k, p.ID+"|") {
			delete(ws.db.schemaCache, k)
		}
	}
	sess := ws.dbSession(p.ID)
	if sess == nil {
		ws.connectDBProfileAsync(p, update, w)
		return
	}
	dispatch := ws.dispatch
	if dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if schemas, err := sess.Schemas(ctx); err == nil {
			ws.db.schemas[p.ID] = schemas
		}
		cancel()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		schemas, err := sess.Schemas(ctx)
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				if err == nil {
					s.db.schemas[p.ID] = schemas
				}
			})
			if w != nil {
				w.Refresh()
			}
		})
	}()
}

// refreshDBTable clears the schema cache entry and reloads a data tab
// open on the table, if any.
func (ws *Workspace) refreshDBTable(p database.Profile, schema, table string, update updateFn, w *gpui.Window) {
	delete(ws.db.schemaCache, p.ID+"|"+schema)
	ws.loadDBSchemaAsync(p.ID, schema, update, w)
	for b, st := range ws.dbTabs {
		if st != nil && st.mode == "data" && st.profileID == p.ID && st.schema == schema && st.object == table {
			ws.loadDBData(b, update, w)
		}
	}
}

// openDBConsoleText opens a console pre-filled with text (SQL scripts,
// DDL dumps, templates…). Caller runs inside an update.
func (ws *Workspace) openDBConsoleText(p database.Profile, schema, text string) {
	ws.openDBConsole(p, schema)
	if b := ws.Buf(); b != nil && b.Kind == editor.KindSQLConsole {
		b.SelectAll()
		b.Insert(text)
		b.Cursor = len(text)
		b.Dirty = false
	}
}

func (ws *Workspace) tableInfoCached(profileID, schema, table string) (database.TableInfo, bool) {
	info, ok := ws.db.schemaCache[profileID+"|"+schema]
	if !ok {
		return database.TableInfo{}, false
	}
	for _, t := range info.Tables {
		if t.Name == table {
			return t, true
		}
	}
	return database.TableInfo{}, false
}

func (ws *Workspace) renameDBTable(p database.Profile, schema, table string, update updateFn, w *gpui.Window) {
	ws.OpenPrompt("Rename table "+table+" to", table, "Rename", func(ws *Workspace, text string) error {
		newName := strings.TrimSpace(text)
		if newName == "" || newName == table {
			return nil
		}
		sess := ws.dbSession(p.ID)
		sqlSess, ok := sess.(*database.SQLSession)
		if !ok || sqlSess == nil {
			return fmt.Errorf("rename is only available for SQL engines")
		}
		stmts := "ALTER TABLE " + sqlSess.Dialect.QualifiedName(schema, table) + " RENAME TO " + sqlSess.Dialect.QuoteIdent(newName)
		dispatch := ws.dispatch
		applyDone := func(err error) {
			update(func(s *Workspace) {
				if err != nil {
					s.db.status = "Rename failed: " + err.Error()
					return
				}
				s.db.status = fmt.Sprintf("Renamed %s to %s", table, newName)
				s.refreshDBTable(p, schema, table, update, w)
				for b, st := range s.dbTabs {
					if st != nil && st.object == table && st.profileID == p.ID {
						b.Name = newName
						st.object = newName
					}
				}
			})
			if w != nil {
				w.Refresh()
			}
		}
		if dispatch == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, err := sess.Exec(ctx, stmts)
			cancel()
			applyDone(err)
			return nil
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err := sess.Exec(ctx, stmts)
			dispatch(func() {
				defer func() { _ = recover() }()
				applyDone(err)
			})
		}()
		return nil
	})
}

// dropDBObject confirms then DROPs a table/view/sequence (SQL engines).
func (ws *Workspace) dropDBObject(p database.Profile, schema, name, kindLabel string, update updateFn, w *gpui.Window) {
	kw := "TABLE"
	switch kindLabel {
	case "view":
		kw = "VIEW"
	case "sequence":
		kw = "SEQUENCE"
	}
	ws.Confirm(fmt.Sprintf("Drop %s %s.%s? This cannot be undone.", strings.ToLower(kindLabel), schema, name), func(ws *Workspace) error {
		sess := ws.dbSession(p.ID)
		sqlSess, ok := sess.(*database.SQLSession)
		if !ok || sqlSess == nil {
			return fmt.Errorf("drop is only available for SQL engines")
		}
		stmt := "DROP " + kw + " " + sqlSess.Dialect.QualifiedName(schema, name)
		dispatch := ws.dispatch
		applyDone := func(err error) {
			update(func(s *Workspace) {
				if err != nil {
					s.db.status = "Drop failed: " + err.Error()
					return
				}
				s.db.status = fmt.Sprintf("Dropped %s %s", kindLabel, name)
				s.refreshDBTable(p, schema, name, update, w)
			})
			if w != nil {
				w.Refresh()
			}
		}
		if dispatch == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, err := sess.Exec(ctx, stmt)
			cancel()
			applyDone(err)
			return nil
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err := sess.Exec(ctx, stmt)
			dispatch(func() {
				defer func() { _ = recover() }()
				applyDone(err)
			})
		}()
		return nil
	})
}

// exportDBTable prompts for a destination path, queries the table
// off-thread and writes CSV or JSON.
func (ws *Workspace) exportDBTable(p database.Profile, schema, table, format string, update updateFn, w *gpui.Window) {
	ext := "csv"
	if format == "json" {
		ext = "json"
	}
	defaultName := table + "_" + schema + "." + ext
	if ws.Root != "" {
		defaultName = filepath.Join(ws.Root, defaultName)
	}
	ws.OpenPrompt("Export "+table+" to", defaultName, "Export", func(ws *Workspace, text string) error {
		path := strings.TrimSpace(text)
		if path == "" {
			return fmt.Errorf("path is required")
		}
		sess := ws.dbSession(p.ID)
		if sess == nil {
			return fmt.Errorf("not connected")
		}
		sqlSess, ok := sess.(*database.SQLSession)
		if !ok || sqlSess == nil {
			return fmt.Errorf("export is only available for SQL engines")
		}
		query := "SELECT * FROM " + sqlSess.Dialect.QualifiedName(schema, table)
		dispatch := ws.dispatch
		write := func(res *database.Result, err error) {
			update(func(s *Workspace) {
				if err != nil {
					s.db.status = "Export failed: " + err.Error()
					return
				}
				var data []byte
				if format == "json" {
					data = resultToJSON(res)
				} else {
					data = resultToCSV(res)
				}
				if werr := os.WriteFile(path, data, 0o644); werr != nil {
					s.db.status = "Export failed: " + werr.Error()
					return
				}
				s.db.status = fmt.Sprintf("Exported %d rows to %s", len(res.Rows), path)
			})
			if w != nil {
				w.Refresh()
			}
		}
		if dispatch == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			res, err := sess.Query(ctx, query, 10000)
			cancel()
			write(res, err)
			return nil
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			res, err := sess.Query(ctx, query, 10000)
			dispatch(func() {
				defer func() { _ = recover() }()
				write(res, err)
			})
		}()
		return nil
	})
}

func resultToCSV(res *database.Result) []byte {
	var b strings.Builder
	wr := csv.NewWriter(&b)
	_ = wr.Write(func() []string {
		names := make([]string, len(res.Columns))
		for i, c := range res.Columns {
			names[i] = c.Name
		}
		return names
	}())
	for _, row := range res.Rows {
		rec := make([]string, len(res.Columns))
		for i := range res.Columns {
			if i < len(row) && row[i] != nil {
				rec[i] = database.FormatValue(row[i])
			}
		}
		_ = wr.Write(rec)
	}
	wr.Flush()
	return []byte(b.String())
}

func resultToJSON(res *database.Result) []byte {
	objs := make([]map[string]any, 0, len(res.Rows))
	for _, row := range res.Rows {
		obj := map[string]any{}
		for i, c := range res.Columns {
			if i < len(row) {
				obj[c.Name] = row[i]
			}
		}
		objs = append(objs, obj)
	}
	data, err := json.MarshalIndent(objs, "", "  ")
	if err != nil {
		return []byte("[]")
	}
	return append(data, '\n')
}

// importCSVToConsole reads a CSV file and opens a console pre-filled
// with INSERT statements for review (never executed automatically).
func (ws *Workspace) importCSVToConsole(p database.Profile, schema, table string, update updateFn, w *gpui.Window) {
	ws.OpenPrompt("Import CSV file path", "", "Import", func(ws *Workspace, text string) error {
		path := strings.TrimSpace(text)
		if path == "" {
			return fmt.Errorf("path is required")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		records, err := csv.NewReader(f).ReadAll()
		if err != nil {
			return err
		}
		if len(records) < 1 {
			return fmt.Errorf("empty CSV")
		}
		headers := records[0]
		sess := ws.dbSession(p.ID)
		quote := func(s string) string { return "\"" + strings.ReplaceAll(s, "\"", "\"\"") + "\"" }
		qualified := table
		if sqlSess, ok := sess.(*database.SQLSession); ok && sqlSess != nil {
			qualified = sqlSess.Dialect.QualifiedName(schema, table)
			quote = func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
		}
		var b strings.Builder
		b.WriteString(fmt.Sprintf("-- Generated from %s — review before executing.\n", path))
		cols := make([]string, len(headers))
		for i, h := range headers {
			if sqlSess, ok := sess.(*database.SQLSession); ok && sqlSess != nil {
				cols[i] = sqlSess.Dialect.QuoteIdent(h)
			} else {
				cols[i] = quote(h)
			}
		}
		for _, rec := range records[1:] {
			vals := make([]string, len(headers))
			for i := range headers {
				v := ""
				if i < len(rec) {
					v = rec[i]
				}
				vals[i] = quote(v)
			}
			b.WriteString(fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s);\n", qualified, strings.Join(cols, ", "), strings.Join(vals, ", ")))
		}
		ws.openDBConsoleText(p, schema, b.String())
		return nil
	})
}

// tableScript generates a starter SQL script for a table.
func (ws *Workspace) tableScript(p database.Profile, schema, table, kind string) string {
	var cols []string
	if ti, ok := ws.tableInfoCached(p.ID, schema, table); ok {
		for _, c := range ti.Columns {
			cols = append(cols, c.Name)
		}
	}
	sess := ws.dbSession(p.ID)
	qualified := table
	quoteIdent := func(s string) string { return s }
	if sqlSess, ok := sess.(*database.SQLSession); ok && sqlSess != nil {
		qualified = sqlSess.Dialect.QualifiedName(schema, table)
		quoteIdent = sqlSess.Dialect.QuoteIdent
	}
	colList := "*"
	if len(cols) > 0 {
		quoted := make([]string, len(cols))
		for i, c := range cols {
			quoted[i] = quoteIdent(c)
		}
		colList = strings.Join(quoted, ", ")
	}
	switch kind {
	case "select":
		return fmt.Sprintf("SELECT %s FROM %s\nLIMIT 100;\n", colList, qualified)
	case "insert":
		vals := make([]string, len(cols))
		for i := range cols {
			vals[i] = "NULL"
		}
		if len(vals) == 0 {
			return fmt.Sprintf("INSERT INTO %s DEFAULT VALUES;\n", qualified)
		}
		return fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s);\n", qualified, colList, strings.Join(vals, ", "))
	case "update":
		sets := make([]string, 0, len(cols))
		for _, c := range cols {
			sets = append(sets, quoteIdent(c)+" = NULL")
		}
		if len(sets) == 0 {
			sets = []string{"-- column = value"}
		}
		return fmt.Sprintf("UPDATE %s SET %s WHERE %s IS NULL;\n", qualified, strings.Join(sets, ", "), quoteIdent(firstOr(cols, "id")))
	case "delete":
		return fmt.Sprintf("DELETE FROM %s WHERE %s IS NULL;\n", qualified, quoteIdent(firstOr(cols, "id")))
	}
	return ""
}

func firstOr(s []string, def string) string {
	if len(s) > 0 {
		return s[0]
	}
	return def
}

// dumpSchemaScripts opens a console with every table's DDL in the
// schema (fetched off-thread).
func (ws *Workspace) dumpSchemaScripts(p database.Profile, schema string, update updateFn, w *gpui.Window) {
	sess := ws.dbSession(p.ID)
	info, ok := ws.db.schemaCache[p.ID+"|"+schema]
	if !ok || sess == nil {
		ws.db.status = "Expand the schema first, then dump its DDL"
		return
	}
	dispatch := ws.dispatch
	build := func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var b strings.Builder
		b.WriteString(fmt.Sprintf("-- DDL for %s.%s (generated by Flint)\n\n", p.DisplayName(), schema))
		for _, t := range info.Tables {
			if t.Kind == "view" || t.Kind == "materialized view" {
				continue
			}
			ddl, err := sess.TableDDL(ctx, schema, t.Name)
			if err != nil {
				b.WriteString(fmt.Sprintf("-- %s: %v\n\n", t.Name, err))
				continue
			}
			b.WriteString(ddl)
			b.WriteString(";\n\n")
		}
		return b.String(), nil
	}
	if dispatch == nil {
		text, err := build()
		if err != nil {
			ws.db.status = "DDL dump failed: " + err.Error()
			return
		}
		ws.openDBConsoleText(p, schema, text)
		return
	}
	go func() {
		text, err := build()
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				if err != nil {
					s.db.status = "DDL dump failed: " + err.Error()
					return
				}
				s.openDBConsoleText(p, schema, text)
			})
			if w != nil {
				w.Refresh()
			}
		})
	}()
}

// dbKeyboardAction runs the F4 / Ctrl+F6 / Ctrl+F5 / Shift+F6 actions
// for the current tree selection.
func (ws *Workspace) dbKeyboardAction(cmd string, update updateFn, w *gpui.Window) {
	if !ws.db.hasSel || ws.db.sel.profileID == "" && ws.db.sel.kind != "folder" {
		return
	}
	sel := ws.db.sel
	p, _ := ws.dbProfile(sel.profileID)
	table := sel.name
	if sel.kind == "column" || sel.kind == "key" || sel.kind == "fk" || sel.kind == "index" {
		// sel.name holds the leaf name; the owning table is resolved by
		// the caller through the row — keyboard actions use the table
		// selection, which leaf clicks also set.
		table = sel.name
	}
	switch cmd {
	case "editData":
		if sel.kind == "table" {
			ws.openDBObject(p, sel.schema, sel.name, "")
		}
	case "modify":
		if sel.kind == "table" {
			ws.openDBDDL(p, sel.schema, sel.name)
		}
	case "refresh":
		switch sel.kind {
		case "table":
			ws.refreshDBTable(p, sel.schema, sel.name, update, w)
		case "schema":
			delete(ws.db.schemaCache, p.ID+"|"+sel.schema)
			ws.loadDBSchemaAsync(p.ID, sel.schema, update, w)
		case "profile":
			ws.refreshDBProfile(p, update, w)
		}
	case "rename":
		if sel.kind == "table" {
			ws.renameDBTable(p, sel.schema, sel.name, update, w)
		}
	}
	_ = table
}

// dbRowContext builds the rich right-click menu for a tree row
// (IntelliJ Database shape: submenus flattened into labeled groups
// because Flint popups are single-level).
func dbRowContext(ws *Workspace, row dbTreeRow, update updateFn, w *gpui.Window) []ui.MenuItem {
	act := func(f func(*Workspace)) func() { return func() { update(f) } }
	sep := ui.MenuItem{Separator: true}
	it := func(label, shortcut string, fn func(*Workspace)) ui.MenuItem {
		return ui.MenuItem{Label: label, Shortcut: shortcut, Action: act(fn)}
	}
	itI := func(label, icon, shortcut string, fn func(*Workspace)) ui.MenuItem {
		return ui.MenuItem{Label: label, Icon: icon, Shortcut: shortcut, Action: act(fn)}
	}
	p, hasP := ws.dbProfile(row.profileID)
	connected := hasP && ws.dbSession(row.profileID) != nil
	qualified := row.schema + "." + row.name
	if row.schema == "" {
		qualified = row.name
	}
	switch row.kind {
	case "folder":
		folder := row.name
		return []ui.MenuItem{
			it("New Data Source in Folder…", "", func(s *Workspace) {
				st := newDBConnectState(s, nil)
				st.groupInput.Set(folder)
				s.dbConnect = st
			}),
			it("Rename Folder…", "", func(s *Workspace) {
				s.OpenPrompt("Rename folder", folder, "Rename", func(ws *Workspace, text string) error {
					newName := strings.TrimSpace(text)
					if newName == "" || newName == folder {
						return nil
					}
					for i := range ws.db.folders {
						if ws.db.folders[i] == folder {
							ws.db.folders[i] = newName
						}
					}
					for i := range ws.db.profiles {
						if ws.db.profiles[i].Group == folder {
							ws.db.profiles[i].Group = newName
						}
					}
					ws.saveDBFolders()
					_ = ws.saveDBProfiles()
					return nil
				})
			}),
			sep,
			it("Delete Folder", "", func(s *Workspace) {
				for i := range s.db.profiles {
					if s.db.profiles[i].Group == folder {
						s.db.profiles[i].Group = ""
					}
				}
				out := s.db.folders[:0]
				for _, f := range s.db.folders {
					if f != folder {
						out = append(out, f)
					}
				}
				s.db.folders = out
				s.saveDBFolders()
				_ = s.saveDBProfiles()
			}),
			it("Refresh", "Ctrl+F5", func(s *Workspace) {
				s.db.loaded = false
				s.ensureDBProfiles()
			}),
		}
	case "profile":
		items := []ui.MenuItem{
			itI("Properties", "settings", "F4", func(s *Workspace) { s.dbConnect = newDBConnectState(s, &p) }),
			{Label: "New", Icon: "plus", Sub: []ui.MenuItem{
				{Label: "Query Console", Icon: "terminal", Disabled: !connected, Action: act(func(s *Workspace) { s.openDBConsole(p, s.dbDefaultSchema(p)) })},
				{Label: "Test Connection", Icon: "activity", Action: func() { testDBProfile(ws, p, update, w) }},
			}},
			sep,
			itI("Refresh", "refresh", "Ctrl+F5", func(s *Workspace) { s.refreshDBProfile(p, update, w) }),
		}
		if connected {
			items = append(items, itI("Disconnect", "close", "", func(s *Workspace) { s.disconnectDBProfile(row.profileID) }))
		} else {
			items = append(items, ui.MenuItem{Label: "Connect", Icon: "plus", Action: func() {
				update(func(s *Workspace) { s.connectDBProfileAsync(p, update, w) })
			}})
		}
		items = append(items,
			sep,
			itI("Rename…", "edit", "Shift+F6", func(s *Workspace) {
				s.OpenPrompt("Rename data source", p.DisplayName(), "Rename", func(ws *Workspace, text string) error {
					name := strings.TrimSpace(text)
					if name == "" {
						return fmt.Errorf("name is required")
					}
					for i := range ws.db.profiles {
						if ws.db.profiles[i].ID == p.ID {
							ws.db.profiles[i].Name = name
						}
					}
					return ws.saveDBProfiles()
				})
			}),
			itI("Copy Connection Info", "copy", "", func(s *Workspace) {
				s.copyText(fmt.Sprintf("%s (%s) %s", p.DisplayName(), p.Engine, p.Endpoint()))
			}),
			ui.MenuItem{Label: "SQL Scripts", Icon: "filecode", Disabled: !connected, Sub: []ui.MenuItem{
				{Label: "Dump Schema DDL", Icon: "filecode", Action: act(func(s *Workspace) { s.dumpSchemaScripts(p, s.dbDefaultSchema(p), update, w) })},
			}},
			sep,
		)
		if p.Project {
			items = append(items, itI("Remove from Project", "delete", "", func(s *Workspace) {
				s.db.profiles = removeProfile(s.db.profiles, p.ID)
				_ = s.saveDBProfiles()
			}))
		} else {
			items = append(items, itI("Remove Data Source…", "delete", "Delete", func(s *Workspace) {
				s.Confirm(fmt.Sprintf("Delete data source %q?", p.DisplayName()), func(ws *Workspace) error {
					ws.disconnectDBProfile(p.ID)
					ws.db.profiles = removeProfile(ws.db.profiles, p.ID)
					_ = ws.dbVault().Delete(secrets.VaultKey(p.ID))
					_ = ws.saveDBProfiles()
					return nil
				})
			}))
		}
		return items
	case "schema":
		return []ui.MenuItem{
			ui.MenuItem{Label: "New SQL Console", Disabled: !connected, Action: act(func(s *Workspace) { s.openDBConsole(p, row.schema) })},
			it("New Table…", "", func(s *Workspace) {
				s.openDBConsoleText(p, row.schema, "-- New table template — edit and execute (Ctrl+Enter)\nCREATE TABLE "+row.schema+".new_table (\n    id INT PRIMARY KEY,\n    name VARCHAR(255)\n);\n")
			}),
			sep,
			it("Refresh", "Ctrl+F5", func(s *Workspace) {
				delete(s.db.schemaCache, p.ID+"|"+row.schema)
				s.loadDBSchemaAsync(p.ID, row.schema, update, w)
			}),
			it("Copy Name", "", func(s *Workspace) { s.copyText(row.schema) }),
			sep,
			it("SQL Scripts: Dump Schema DDL", "", func(s *Workspace) { s.dumpSchemaScripts(p, row.schema, update, w) }),
			sep,
			it("Drop Schema…", "Delete", func(s *Workspace) {
				s.openDBConsoleText(p, row.schema, fmt.Sprintf("-- Dropping a schema is destructive. Review, then execute.\n-- DROP SCHEMA %s CASCADE;\n", row.schema))
			}),
		}
	case "category":
		if row.category == "kvfolder" {
			prefix := row.name
			return []ui.MenuItem{
				it("Refresh", "Ctrl+F5", func(s *Workspace) {
					delete(s.db.schemaCache, p.ID+"|"+row.schema)
					s.loadDBSchemaAsync(p.ID, row.schema, update, w)
				}),
				sep,
				it("Delete Keys in \""+prefix+"\"…", "Delete", func(s *Workspace) {
					s.Confirm(fmt.Sprintf("Delete all keys under %q?", prefix+":"), func(ws *Workspace) error {
						ws.deleteKVGroup(p, row.schema, prefix, update, w)
						return nil
					})
				}),
			}
		}
		items := []ui.MenuItem{
			it("Refresh", "Ctrl+F5", func(s *Workspace) {
				if row.table != "" {
					s.refreshDBTable(p, row.schema, row.table, update, w)
				} else {
					delete(s.db.schemaCache, p.ID+"|"+row.schema)
					s.loadDBSchemaAsync(p.ID, row.schema, update, w)
				}
			}),
		}
		if row.table == "" && row.category == "tables" {
			items = append(items, it("New Table…", "", func(s *Workspace) {
				s.openDBConsoleText(p, row.schema, "-- New table template — edit and execute (Ctrl+Enter)\nCREATE TABLE "+row.schema+".new_table (\n    id INT PRIMARY KEY,\n    name VARCHAR(255)\n);\n")
			}))
		}
		return items
	case "table":
		isView := row.sub == "view" || row.sub == "materialized view"
		if sess := ws.dbSession(row.profileID); sess != nil && sess.Engine() != nil && sess.Engine().Category == database.CategoryKeyValue {
			key := row.name
			return []ui.MenuItem{
				it("Open Key", "F4", func(s *Workspace) { s.openDBObject(p, row.schema, key, "") }),
				it("Copy Key Name", "", func(s *Workspace) { s.copyText(key) }),
				sep,
				it("Delete Key", "Delete", func(s *Workspace) {
					s.Confirm(fmt.Sprintf("Delete key %q?", key), func(ws *Workspace) error {
						ws.deleteKVKeys(p, row.schema, []string{key}, update, w)
						return nil
					})
				}),
			}
		}
		modifyLabel := "Modify Table…"
		if isView {
			modifyLabel = "Modify View…"
		}
		return []ui.MenuItem{
			it(modifyLabel, "Ctrl+F6", func(s *Workspace) { s.openDBDDL(p, row.schema, row.name) }),
			it("Edit Data", "F4", func(s *Workspace) { s.openDBObject(p, row.schema, row.name, "") }),
			it("Refresh", "Ctrl+F5", func(s *Workspace) { s.refreshDBTable(p, row.schema, row.name, update, w) }),
			sep,
			it("Copy Name", "", func(s *Workspace) { s.copyText(row.name) }),
			it("Copy Qualified Name", "", func(s *Workspace) { s.copyText(qualified) }),
			it("Copy DDL", "", func(s *Workspace) {
				sess := s.dbSession(p.ID)
				if sess == nil {
					s.db.status = "Not connected"
					return
				}
				dispatch := s.dispatch
				fetch := func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					ddl, err := sess.TableDDL(ctx, row.schema, row.name)
					if err != nil {
						s.db.status = "Getting DDL failed: " + err.Error()
						return
					}
					s.copyText(ddl)
					s.db.status = "DDL copied to clipboard"
				}
				if dispatch == nil {
					fetch()
					return
				}
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					ddl, err := sess.TableDDL(ctx, row.schema, row.name)
					dispatch(func() {
						defer func() { _ = recover() }()
						update(func(st *Workspace) {
							if err != nil {
								st.db.status = "Getting DDL failed: " + err.Error()
								return
							}
							st.copyText(ddl)
							st.db.status = "DDL copied to clipboard"
						})
						if w != nil {
							w.Refresh()
						}
					})
				}()
			}),
			it("Rename…", "Shift+F6", func(s *Workspace) { s.renameDBTable(p, row.schema, row.name, update, w) }),
			sep,
			it("SQL Scripts: SELECT", "", func(s *Workspace) { s.openDBConsoleText(p, row.schema, s.tableScript(p, row.schema, row.name, "select")) }),
			it("SQL Scripts: INSERT", "", func(s *Workspace) { s.openDBConsoleText(p, row.schema, s.tableScript(p, row.schema, row.name, "insert")) }),
			it("SQL Scripts: UPDATE", "", func(s *Workspace) { s.openDBConsoleText(p, row.schema, s.tableScript(p, row.schema, row.name, "update")) }),
			it("SQL Scripts: DELETE", "", func(s *Workspace) { s.openDBConsoleText(p, row.schema, s.tableScript(p, row.schema, row.name, "delete")) }),
			sep,
			it("Import/Export: Export to CSV…", "", func(s *Workspace) { s.exportDBTable(p, row.schema, row.name, "csv", update, w) }),
			it("Import/Export: Export to JSON…", "", func(s *Workspace) { s.exportDBTable(p, row.schema, row.name, "json", update, w) }),
			it("Import/Export: Import CSV to Console…", "", func(s *Workspace) { s.importCSVToConsole(p, row.schema, row.name, update, w) }),
			sep,
			it("Drop "+map[bool]string{true: "View…", false: "Table…"}[isView], "Delete", func(s *Workspace) {
				kindLabel := "table"
				if isView {
					kindLabel = "view"
				}
				s.dropDBObject(p, row.schema, row.name, kindLabel, update, w)
			}),
		}
	case "column":
		return []ui.MenuItem{
			it("Edit Data", "F4", func(s *Workspace) { s.openDBObject(p, row.schema, row.table, "") }),
			it("Modify Table…", "Ctrl+F6", func(s *Workspace) { s.openDBDDL(p, row.schema, row.table) }),
			sep,
			it("Copy Name", "", func(s *Workspace) { s.copyText(row.name) }),
			it("Refresh", "Ctrl+F5", func(s *Workspace) { s.refreshDBTable(p, row.schema, row.table, update, w) }),
		}
	case "key", "fk":
		return []ui.MenuItem{
			it("Edit Data", "F4", func(s *Workspace) { s.openDBObject(p, row.schema, row.table, "") }),
			it("Copy Name", "", func(s *Workspace) { s.copyText(row.name) }),
			it("Refresh", "Ctrl+F5", func(s *Workspace) { s.refreshDBTable(p, row.schema, row.table, update, w) }),
		}
	case "index":
		if row.category == "routines" {
			return []ui.MenuItem{
				it("New SQL Console", "", func(s *Workspace) {
					s.openDBConsoleText(p, row.schema, fmt.Sprintf("-- %s\nCALL %s();\n", row.name, row.name))
				}),
				it("Copy Name", "", func(s *Workspace) { s.copyText(row.name) }),
			}
		}
		return []ui.MenuItem{
			it("Edit Data", "F4", func(s *Workspace) { s.openDBObject(p, row.schema, row.table, "") }),
			it("Copy Name", "", func(s *Workspace) { s.copyText(row.name) }),
			sep,
			it("Drop Index… (template)", "", func(s *Workspace) {
				s.openDBConsoleText(p, row.schema, fmt.Sprintf("-- Dropping an index is destructive. Review, then execute.\n-- DROP INDEX %s;\n", row.name))
			}),
			it("Refresh", "Ctrl+F5", func(s *Workspace) { s.refreshDBTable(p, row.schema, row.table, update, w) }),
		}
	case "sequence":
		return []ui.MenuItem{
			it("Copy Name", "", func(s *Workspace) { s.copyText(row.name) }),
			sep,
			it("Drop Sequence…", "Delete", func(s *Workspace) { s.dropDBObject(p, row.schema, row.name, "sequence", update, w) }),
			it("Refresh", "Ctrl+F5", func(s *Workspace) {
				delete(s.db.schemaCache, p.ID+"|"+row.schema)
				s.loadDBSchemaAsync(p.ID, row.schema, update, w)
			}),
		}
	}
	return nil
}

func removeProfile(profiles []database.Profile, id string) []database.Profile {
	out := profiles[:0]
	for _, p := range profiles {
		if p.ID != id {
			out = append(out, p)
		}
	}
	return out
}

func testDBProfile(ws *Workspace, p database.Profile, update updateFn, w *gpui.Window) {
	secret := ws.dbSecretFunc()
	dispatch := ws.dispatch
	if dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		sess, err := database.ConnectProfile(ctx, p, secret)
		if err == nil {
			err = sess.Ping(ctx)
			_ = sess.Close()
		}
		cancel()
		if err != nil {
			ws.db.status = "Test failed: " + err.Error()
		} else {
			ws.db.status = "Connected to " + p.DisplayName()
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		sess, err := database.ConnectProfile(ctx, p, secret)
		if err == nil {
			err = sess.Ping(ctx)
			_ = sess.Close()
		}
		dispatch(func() {
			defer func() { _ = recover() }()
			update(func(s *Workspace) {
				if err != nil {
					s.db.status = "Test failed: " + err.Error()
				} else {
					s.db.status = "Connected to " + p.DisplayName()
				}
			})
			if w != nil {
				w.Refresh()
			}
		})
	}()
}

// ---------- kit grid helpers ----------

// buildKitTable converts a Result into a kit Table with a row-number
// column and custom NULL/blob cells. Handlers are (re)bound in render.
// editCellRef points at the cell currently being edited inline; its
// render closure paints the editor input in place of the text cell.
type editCellRef struct {
	row, col int
	render   func() gpui.Element
}

// truncateToWidth ellipsizes s by runes to fit maxPx at the given
// per-rune advance (reserving one advance for the ellipsis glyph).
// Grid headers and live cell rendering use it instead of gpui's text
// truncation, which drops a whole single run that doesn't fit —
// long column titles vanished entirely after narrowing.
func truncateToWidth(s string, maxPx, advance float32) string {
	if advance <= 0 {
		advance = 7.5
	}
	maxRunes := int((maxPx - advance) / advance)
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes < 2 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

func buildKitTable(res *database.Result, t ui.Theme, charAdvance float32, saved map[string]float32, edit *editCellRef, showHeader bool) (*component.Table, []component.TableColumn) {
	if res == nil {
		return component.NewTable(nil, nil), nil
	}
	// Column widths follow the widest sampled content (header + first
	// 200 rows): a fixed 120px made emails/timestamps wrap inside
	// 24px rows and paint over the next row.
	advance := charAdvance
	if advance <= 0 {
		advance = 7.5
	}
	seen := map[string]int{}
	colIDs := make([]string, len(res.Columns))
	cols := []component.TableColumn{{ID: "_rn", Header: "#", Width: 48, Align: "right", NoResize: true}}
	for ci, c := range res.Columns {
		id := c.Name
		if n := seen[id]; n > 0 {
			id = c.Name + "#" + strconv.Itoa(n+1)
		}
		seen[c.Name]++
		colIDs[ci] = id
		maxChars := len([]rune(c.Name))
		for ri := 0; ri < len(res.Rows) && ri < 200; ri++ {
			if ci < len(res.Rows[ri]) {
				if l := len([]rune(database.FormatValue(res.Rows[ri][ci]))); l > maxChars {
					maxChars = l
				}
			}
		}
		if maxChars > 80 {
			maxChars = 80
		}
		w := clampF(float32(maxChars)*advance+26, 84, 460)
		// The header label must fit its column: kit headers do not
		// truncate, so a narrow column paints the label over the
		// previous cell (worst on right-aligned numeric columns,
		// where header and values then disagree on alignment).
		minW := clampF(float32(len([]rune(c.Name)))*advance+24, 60, 220)
		if w < minW {
			w = minW
		}
		if saved != nil {
			if sw, ok := saved[id]; ok && sw > 0 {
				w = sw
			} else if sw, ok := saved[c.Name]; ok && sw > 0 {
				w = sw
			}
		}
		cols = append(cols, component.TableColumn{ID: id, Header: c.Name, Width: w, MinWidth: minW, Align: columnAlign(c, res.Rows, ci)})
	}
	rows := make([]component.TableRow, len(res.Rows))
	for ri, r := range res.Rows {
		cells := map[string]string{"_rn": strconv.Itoa(ri + 1)}
		elems := map[string]func(*gpui.Window) gpui.Element{}
		for ci := range res.Columns {
			if ci >= len(r) {
				continue
			}
			v := r[ci]
			cid := colIDs[ci]
			disp := sanitizeCellText(database.FormatValue(v))
			colW := cols[ci+1].Width
			maxRunes := int((colW - 26) / advance)
			if maxRunes < 4 {
				maxRunes = 4
			}
			runes := []rune(disp)
			truncated := len(runes) > maxRunes
			cellText := disp
			if truncated {
				cellText = string(runes[:maxRunes-1]) + "…"
			}
			cells[cid] = cellText
			if edit != nil && ri == edit.row && ci == edit.col {
				elems[cid] = func(*gpui.Window) gpui.Element { return edit.render() }
			} else if v == nil {
				elems[cid] = func(*gpui.Window) gpui.Element {
					return elements.NewText("NULL").WithTextColor(t.Overlay)
				}
			} else if b, isBlob := v.([]byte); isBlob && !isTextBytes(b) {
				elems[cid] = func(*gpui.Window) gpui.Element {
					return elements.NewText(fmt.Sprintf("<blob %d>", len(b))).WithTextColor(t.Overlay)
				}
			} else {
				// Every text cell renders nowrap+clipped: after a
				// column drag narrows the column, the kit's plain
				// text cells wrap onto a second line and paint over
				// the next row. Clipping (plus re-truncation on a
				// rebuild) keeps rows single-line at any width.
				full := disp
				if len([]rune(full)) > 2000 {
					full = string([]rune(full)[:2000]) + "…"
				}
				colName := res.Columns[ci].Name
				elems[cid] = func(*gpui.Window) gpui.Element {
					// Live width: grip drags update the saved-widths map
					// on every move, so truncation follows the drag in
					// real time instead of only on the release rebuild.
					w := colW
					if saved != nil {
						if sw, ok := saved[cid]; ok && sw > 0 {
							w = sw
						} else if sw, ok := saved[colName]; ok && sw > 0 {
							w = sw
						}
					}
					return elements.NewDiv().FlexShrink(0).WhitespaceNowrap().OverflowHidden().
						MaxW(ui.Px(max(24, w-16))).
						TooltipBuilder(ui.Tooltip(full)).
						Child(elements.NewText(truncateToWidth(full, w-16, advance)).WithTextColor(t.Text))
				}
			}
		}
		rows[ri] = component.TableRow{ID: strconv.Itoa(ri), Cells: cells, Data: r, Elements: elems}
	}
	return component.NewTable(cols, rows).
		RowHeight(26).HeaderHeight(32).
		Scrollable(true).
		RowSelectable(true).CellSelectable(true).
		ZebraStripes(false).Bordered(true).Header(showHeader), cols
}

// columnAlign right-aligns numeric columns (IntelliJ data-editor style).
func columnAlign(c database.Column, rows [][]database.Value, ci int) string {
	t := strings.ToLower(c.Type)
	for _, frag := range []string{"int", "serial", "float", "double", "decimal", "numeric", "money", "real"} {
		if strings.Contains(t, frag) {
			return "right"
		}
	}
	for _, r := range rows {
		if ci < len(r) && r[ci] != nil {
			switch r[ci].(type) {
			case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
				return "right"
			}
			return ""
		}
	}
	return ""
}

// sanitizeCellText makes a value safe for a single-line grid cell:
// newlines become visible escapes and tabs become spaces (the full
// value stays available via tooltip, the viewer, and copy actions).
func sanitizeCellText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, "\t", " ")
	return s
}

func isTextBytes(b []byte) bool {
	for _, c := range b {
		if c == '\n' || c == '\r' || c == '\t' {
			continue
		}
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// bindGridHandlers (re)binds kit Table callbacks for the current render.
func bindGridHandlers(st *dbTabState, table *component.Table, update updateFn, buf *editor.Buffer, w *gpui.Window) {
	if table == nil {
		return
	}
	table.OnCellDoubleClick(func(rowIx, colIx int, row component.TableRow, win *gpui.Window) {
		update(func(s *Workspace) {
			cur := s.dbTabFor(buf)
			if cur == nil || cur.mode != "data" {
				return
			}
			// colIx includes the row-number column at 0.
			dataCol := colIx - 1
			if dataCol < 0 || rowIx < 0 || rowIx >= len(cur.rows) || dataCol >= len(cur.columns) {
				return
			}
			if cur.category != database.CategorySQL {
				s.db.status = "Cell editing is available for SQL engines"
				return
			}
			cur.editing = true
			cur.editRow = rowIx
			cur.editCol = dataCol
			curValue := ""
			if dataCol < len(cur.rows[rowIx]) {
				curValue = database.FormatValue(cur.rows[rowIx][dataCol])
			}
			if cur.dirtyCells != nil {
				if v, ok := cur.dirtyCells[[2]int{rowIx, dataCol}]; ok {
					curValue = v
				}
			}
			curValue = strings.ReplaceAll(curValue, "\n", "\\n")
			curValue = strings.ReplaceAll(curValue, "\t", " ")
			cur.editInput.Set(curValue)
		})
		win.Focus(st.editFocus)
		win.Refresh()
	})
	table.OnRowClick(func(row component.TableRow, win *gpui.Window) {
		update(func(s *Workspace) {
			cur := s.dbTabFor(buf)
			if cur == nil {
				return
			}
			if n, err := strconv.Atoi(row.ID); err == nil {
				cur.selRow = n
			}
		})
		win.Refresh()
	})
	table.OnRowContextMenu(func(row component.TableRow, pos geometry.Point[geometry.Pixels], win *gpui.Window) {
		// Context menu handled by the outer pane in render (kept for
		// future use; row actions live in the bottom bar).
		_ = row
		_ = pos
		_ = win
	})
}

// ---------- console tab ----------

func renderDBConsoleTab(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window, winW float32) gpui.Element {
	p, _ := ws.dbProfile(st.profileID)
	historyBtn := dbIconBtn("db-console-history-"+buf.Name, "history", "Query history", t, func(win *gpui.Window) {
		update(func(s *Workspace) {
			if cur := s.dbTabFor(buf); cur != nil {
				cur.historyOpen = !cur.historyOpen
			}
		})
		win.Refresh()
	})
	var runBtn gpui.Element
	if st.running {
		runBtn = ui.Button("db-console-cancel-"+buf.Name, "Cancel", t, false, func(win *gpui.Window) {
			update(func(s *Workspace) {
				if cur := s.dbTabFor(buf); cur != nil && cur.cancel != nil {
					cur.cancel()
				}
			})
		})
	} else {
		runBtn = ui.Button("db-console-exec-"+buf.Name, "Execute (Ctrl+Enter)", t, true, func(win *gpui.Window) {
			update(func(s *Workspace) { s.executeConsole(buf, update, win) })
			win.Refresh()
		})
	}
	limitField := elements.NewDiv().W(ui.Px(76)).Child(ui.RenderInput(ui.InputConfig{
		ID: "db-limit-" + buf.Name, State: &st.limitInput, Theme: t, Placeholder: "1000", Focus: st.limitFocus,
		Update: func(f func(*ui.InputState)) { update(func(s *Workspace) { f(&st.limitInput) }) },
	}))
	toolbar := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(36)).Gap(ui.DefPx(6)).Px(ui.DefPx(8)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1).
		Child(runBtn).
		Child(elements.NewText("Limit:").WithTextColor(t.Dim)).
		Child(limitField).
		Child(elements.NewDiv().FlexGrow(1)).
		Child(elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().Child(elements.NewText(p.DisplayName() + " · " + st.schema).WithTextColor(t.Dim))).
		Child(historyBtn)

	// Editor pane (shared with text buffers).
	_, caretW := ws.codeShaper.CaretMetrics(buf, t)
	editorPane := editor.RenderPane(editor.PaneConfig{
		Buf:              buf,
		Theme:            t,
		Metrics:          editor.Metrics{CharAdvance: ws.CharAdvance, LineHeight: ws.LineHeight},
		Shaper:           ws.codeShaper,
		CaretLineWidth:   caretW,
		Scroll:           ws.scroll(),
		ScrollF:          ws.scrollF(),
		ScrollX:          ws.scrollX(),
		ViewportH:        ws.paneHeight(),
		ViewportW:        ws.paneWidth(),
		ShowGutter:       ws.ShowLineNumbers,
		ShowMinimap:      false,
		ShowIndentGuides: ws.Cfg.Editor.IndentGuidesEnabled(),
		FontSizePx:       float32(ws.Cfg.Editor.FontSize),
		AutoClosePairs:   ws.Cfg.Editor.AutoCloseEnabled(),
		RainbowBrackets:  ws.Cfg.Editor.RainbowEnabled(),
		Focus:            ws.FocusEditor,
		CaretVisible:     ws.CaretVisible,
		OnScrollX: func(dx float32) {
			update(func(state *Workspace) { state.addScrollX(dx) })
		},
		OnEdit: func(f func(*editor.Buffer)) {
			update(func(state *Workspace) {
				state.NoteCaretActivity()
				if b := state.Buf(); b != nil && b == buf {
					f(b)
					b.Dirty = false // consoles are not saved to disk
					state.scrollCaretIntoViewX()
				}
			})
		},
		OnKey: func(ev platform.KeyDownEvent) bool {
			k := ev.Keystroke
			if (k.Modifiers.Control || k.Modifiers.Platform) && !k.Modifiers.Alt && k.Key == "enter" {
				update(func(s *Workspace) { s.executeConsole(buf, update, w) })
				if w != nil {
					w.Refresh()
				}
				return true
			}
			return false
		},
		OnScroll: func(delta int) {
			update(func(state *Workspace) { state.setScroll(state.scroll() + delta) })
		},
		OnScrollTo: func(target int) {
			update(func(state *Workspace) { state.setScroll(target) })
		},
		OnWheelScroll: func(deltaF float32) {
			update(func(state *Workspace) { state.addScrollDelta(deltaF) })
		},
		OnSave: func() { update(func(s *Workspace) { s.executeConsole(buf, update, w) }) },
	})

	col := elements.NewDiv().Flex().FlexCol().FlexBasis(ui.Px(0)).FlexGrow(1).MinH_0().OverflowHidden().BgColor(t.EditorBg)
	col = col.Child(toolbar)
	if st.historyOpen {
		col = col.Child(renderDBHistory(ws, buf, st, t, update, w))
	}
	// Editor takes the top share; results the bottom (fixed ~42% split
	// computed from the pane height — dragging splitters is a later pass).
	editorWrap := elements.NewDiv().Flex().FlexCol().FlexGrow(1).FlexBasis(ui.Px(0)).MinH_0().OverflowHidden().Child(editorPane)
	col = col.Child(editorWrap)

	if len(st.messages) > 0 || len(st.results) > 0 || st.running {
		col = col.Child(renderDBConsoleResults(ws, buf, st, t, update, w, winW))
	}
	return col
}

func renderDBHistory(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	list := ws.db.history[st.profileID]
	box := elements.NewDiv().ID(elements.ButtonID("db-history")).Flex().FlexCol().FlexShrink(0).H(ui.Px(150)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1).OverflowYScroll().Py(ui.DefPx(4))
	if len(list) == 0 {
		return box.Child(elements.NewDiv().Px(ui.DefPx(8)).
			Child(elements.NewText("No query history yet.").WithTextColor(t.Dim)))
	}
	for i, q := range list {
		q := q
		firstLine := strings.Split(q, "\n")[0]
		if len(firstLine) > 90 {
			firstLine = firstLine[:90] + "…"
		}
		row := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("db-history-%d", i))).
			Flex().ItemsCenter().FlexShrink(0).H(ui.Px(22)).Px(ui.DefPx(8)).CursorPointer().WhitespaceNowrap().OverflowHidden().
			Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
			Child(ui.MonoText(firstLine, t.Text)).
			OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
				update(func(s *Workspace) {
					if b := s.Buf(); b != nil {
						b.SelectAll()
						b.Insert(q)
						b.Dirty = false
					}
				})
				win.Focus(ws.FocusEditor)
				win.Refresh()
			})
		box = box.Child(row)
	}
	return box
}

func renderDBConsoleResults(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window, winW float32) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().FlexShrink(0).H(ui.Px(242)).
		BgColor(t.EditorBg).BorderT_1().BorderColor(t.Surface2)
	// Messages row(s).
	for _, m := range st.messages {
		colLine := t.Dim
		if strings.HasPrefix(m, "Error:") {
			colLine = t.Red
		}
		col = col.Child(elements.NewDiv().FlexShrink(0).Px(ui.DefPx(8)).Py(ui.DefPx(2)).
			Child(elements.NewText(m).WithTextColor(colLine)))
	}
	for vi, view := range st.results {
		if view.err != "" {
			col = col.Child(elements.NewDiv().Px(ui.DefPx(8)).Child(elements.NewText(view.err).WithTextColor(t.Red)))
			continue
		}
		if view.result == nil {
			continue
		}
		vv := &st.results[vi]
		if vv.table == nil {
			if vv.colWidths == nil {
				vv.colWidths = map[string]float32{}
			}
			vv.table, vv.cols = buildKitTable(vv.result, t, ws.CharAdvance, vv.colWidths, nil, false)
		}
		bindGridHandlers(st, vv.table, update, buf, w)
		h := float32(160)
		totalW := float32(32) // kit selection gutter; columns added below
		for i := range vv.cols {
			totalW += vv.table.ColumnWidth(i)
		}
		vpW := max(200, winW-ws.paneLeft()-16)
		vv.table.Height(h).Width(max(vpW, totalW))
		if vv.scrollH == nil {
			vv.scrollH = elements.NewScrollHandle()
		}
		persistScrollLeft(vv.scrollH, &vv.scrollLeft)
		header := dbGridHeaderRow(vv.cols, vv.table, &vv.grip, buf.Name, t, func(idx int, nw float32) {
			cols := append([]component.TableColumn(nil), vv.cols...)
			cols[idx].Width = nw
			vv.cols = cols
			if vv.table != nil {
				vv.table.Columns(cols)
			}
			if vv.colWidths == nil {
				vv.colWidths = map[string]float32{}
			}
			vv.colWidths[cols[idx].ID] = nw
			vv.colWidths[cols[idx].Header] = nw
		}, nil)
		contentCol := elements.NewDiv().Flex().FlexCol().Px(ui.DefPx(4)).Child(header).Child(vv.table)
		gridWrap := elements.NewDiv().ID(elements.ButtonID("db-console-grid-scroll-" + buf.Name)).FlexShrink(0).
			OverflowXScroll().TrackScroll(vv.scrollH).
			OnScroll(func(ev platform.ScrollEvent, win *gpui.Window) {
				delta := ev.Delta.PixelDelta(geometry.Px(20))
				dx, dy := delta.X.AsF32(), delta.Y.AsF32()
				if ev.Modifiers.Shift && dx == 0 {
					dx, dy = dy, 0 // shift+wheel pans horizontally
				}
				if dx == 0 {
					return
				}
				vv.scrollLeft = max(0, vv.scrollLeft-dx)
				vv.scrollH.ScrollLeftBy(-dx)
				win.StopPropagation()
				win.Refresh()
			})
		gridBox := elements.NewDiv().Flex().FlexCol().FlexShrink(0).Relative().Child(gridWrap.Child(contentCol))
		if bar := hScrollBar("db-console-hscroll", t, vv.scrollH, &vv.scrollLeft); bar != nil {
			gridBox = gridBox.Child(bar)
		}
		col = col.Child(gridBox)
		break // one result grid dominates; messages summarize the batch
	}
	return col
}

// ---------- data tab ----------

// renderDBGridHeader is the data grid's custom header row: labels
// follow each column's alignment and clip (ellipsize) instead of
// overflowing into the previous cell, separators sit on every
// boundary, and the right edge of each data column carries a wide
// resize handle. (The kit header is hidden for the data grid — its
// labels stretch full-cell-width so they always painted left-aligned
// whatever the column alignment, and its grips are invisible 7px
// strips whose drag state can latch on a missed mouse-up.)
func renderDBGridHeader(st *dbTabState, buf *editor.Buffer, t ui.Theme) gpui.Element {
	return dbGridHeaderRow(st.gridCols, st.tableObj, &st.grip, buf.Name, t, func(idx int, nw float32) {
		cols := append([]component.TableColumn(nil), st.gridCols...)
		cols[idx].Width = nw
		st.gridCols = cols
		if st.tableObj != nil {
			st.tableObj.Columns(cols)
		}
		if st.colWidths == nil {
			st.colWidths = map[string]float32{}
		}
		st.colWidths[cols[idx].ID] = nw
		if idx-1 >= 0 && idx-1 < len(st.columns) {
			st.colWidths[st.columns[idx-1].Name] = nw
		}
	}, func() { st.gridSig = "" })
}

// dbGridHeaderRow renders the shared custom grid header: labels
// follow each column's alignment and clip (ellipsize) instead of
// overflowing into the previous cell, separators sit on every
// boundary, and the right edge of each data column carries a wide
// resize handle. apply() runs on every drag move with the new
// width; onRelease (nil for ephemeral grids) runs on drag end.
func dbGridHeaderRow(cols []component.TableColumn, table *component.Table, drag *dbGripDrag, bufName string, t ui.Theme, apply func(idx int, nw float32), onRelease func()) gpui.Element {
	row := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(32)).Ml(ui.Px(1)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface2)
	// The kit prepends a 32px selection gutter to body rows when
	// cell selection is on; mirror it so header cells align.
	row = row.Child(elements.NewDiv().FlexShrink(0).W(ui.Px(32)).H(ui.Px(32)))
	for i := range cols {
		col := cols[i]
		w := table.ColumnWidth(i)
		if w <= 0 {
			w = col.Width
		}
		if w <= 0 {
			continue
		}
		idx := i
		cell := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).W(ui.Px(w)).H(ui.Px(32)).
			Px(ui.DefPx(8)).Relative().WhitespaceNowrap()
		if i < len(cols)-1 {
			cell = cell.BorderR_1().BorderColor(t.Surface2)
		}
		switch col.Align {
		case "right":
			cell = cell.JustifyEnd()
		case "center":
			cell = cell.JustifyCenter()
		}
		cell = cell.Child(elements.NewDiv().FlexShrink(0).MinW_0().OverflowHidden().WhitespaceNowrap().
			MaxW(ui.Px(max(10, w-16))).FontWeight(500).
			TooltipBuilder(ui.Tooltip(col.Header)).
			Child(elements.NewText(truncateToWidth(col.Header, w-16, 8)).WithTextColor(t.Text)))
		if idx > 0 && !col.NoResize {
			grip := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("db-grip-%s-%d", bufName, idx))).
				Absolute().Left(ui.Px(w - 16)).Top(ui.Px(0)).W(ui.Px(16)).H(ui.Px(32)).
				CursorColResize().
				OnMouseDown(func(ev platform.MouseDownEvent, win *gpui.Window) {
					if ev.Button != platform.ButtonLeft {
						return
					}
					drag.col = idx
					drag.startX = ev.Position.X.AsF32()
					drag.startW = table.ColumnWidth(idx)
					if drag.startW <= 0 && idx < len(cols) {
						drag.startW = cols[idx].Width
					}
					if hb, ok := win.ListenerHitbox(); ok {
						win.CapturePointer(hb.ID)
					}
					win.StopPropagation()
					win.Refresh()
				}).
				OnMouseMove(func(ev platform.MouseMoveEvent, win *gpui.Window) {
					// Require the button to still be held: a missed
					// mouse-up must not leave the drag latched into
					// hover-triggered resizing.
					if !ev.Dragging() {
						drag.col = -1
						return
					}
					if drag.col != idx || idx >= len(cols) {
						return
					}
					minW := clampF(float32(len([]rune(cols[idx].Header)))*7.5+24, 60, 220)
					nw := clampF(drag.startW+(ev.Position.X.AsF32()-drag.startX), minW, 1200)
					apply(idx, nw)
					win.Refresh()
				}).
				OnMouseUp(func(_ platform.MouseUpEvent, win *gpui.Window) {
					if drag.col != idx {
						return
					}
					drag.col = -1
					if onRelease != nil {
						onRelease()
					}
					win.ReleasePointer()
					win.Refresh()
				})
			cell = cell.Child(grip)
		}
		row = row.Child(cell)
	}
	row = row.Child(elements.NewDiv().FlexGrow(1).MinW_0())
	return row
}
func renderDBDataTab(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window, winW, winH float32, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) gpui.Element {
	if !st.loadStarted && (st.mode == "data" || st.mode == "key") {
		st.loadStarted = true
		ws.loadDBData(buf, update, w)
	}
	if st.mode == "key" {
		return renderDBKeyTab(ws, buf, st, t, update, w, winW, winH)
	}
	col := elements.NewDiv().Flex().FlexCol().FlexBasis(ui.Px(0)).FlexGrow(1).MinH_0().OverflowHidden().BgColor(t.EditorBg)
	col = col.Child(renderDBDataToolbar(ws, buf, st, t, update, w, openContext))

	if st.loadErr != "" {
		col = col.Child(elements.NewDiv().Px(ui.DefPx(8)).Py(ui.DefPx(6)).
			Child(elements.NewText(st.loadErr).WithTextColor(t.Red)))
	}

	if (st.category == database.CategorySQL || st.category == database.CategoryDocument || st.category == database.CategoryWideColumn || st.category == database.CategorySearch) && st.showFilter {
		col = col.Child(renderDBDataControls(ws, buf, st, t, update, w))
	}

	// Full-value viewer for the selected cell (long/overflowing values).
	if st.viewOpen {
		col = col.Child(renderDBCellViewer(ws, buf, st, t, update, w))
	}

	// Grid.
	gridH := ws.paneHeight() - 170
	if gridH < 120 {
		gridH = 200
	}
	if st.tableObj == nil {
		st.tableObj, st.gridCols = buildKitTable(nil, t, ws.CharAdvance, nil, nil, true)
	}
	if len(st.rows) > 0 || st.columns != nil {
		// Rebuild the kit table from current rows when it is stale:
		// rows were replaced by loadDBData (new pointer each load), and
		// dirty edits overlay their pending values.
		if st.tableObj == nil || gridStale(st) {
			gridRows := st.rows
			if len(st.dirtyCells) > 0 {
				gridRows = make([][]database.Value, len(st.rows))
				for i, r := range st.rows {
					cp := append([]database.Value(nil), r...)
					gridRows[i] = cp
				}
				for cell, val := range st.dirtyCells {
					if cell[0] >= 0 && cell[0] < len(gridRows) && cell[1] >= 0 && cell[1] < len(gridRows[cell[0]]) {
						gridRows[cell[0]][cell[1]] = val
					}
				}
			}
			res := &database.Result{Rows: gridRows}
			for _, c := range st.columns {
				res.Columns = append(res.Columns, database.Column{Name: c.Name, Type: c.Type, Nullable: c.Nullable})
			}
			if len(res.Columns) == 0 && len(st.rows) > 0 {
				for range st.rows[0] {
					res.Columns = append(res.Columns, database.Column{Name: fmt.Sprintf("col%d", len(res.Columns)+1)})
				}
			}
			var editRef *editCellRef
			if st.editing && st.editCol >= 0 && st.editCol < len(st.columns) {
				colW := float32(180)
				if st.colWidths != nil {
					if sw, ok := st.colWidths[st.columns[st.editCol].Name]; ok && sw > 0 {
						colW = sw
					}
				}
				editRef = &editCellRef{row: st.editRow, col: st.editCol, render: func() gpui.Element {
					return elements.NewDiv().W(ui.Px(colW)).H(ui.Px(26)).Child(ui.RenderInput(ui.InputConfig{
						ID: "db-cell-edit-" + buf.Name, State: &st.editInput, Theme: t, Focus: st.editFocus,
						Update: func(f func(*ui.InputState)) { update(func(s *Workspace) { f(&st.editInput) }) },
						OnEnter: func(win *gpui.Window) { applyDBCellEdit(ws, buf, update, win) },
						OnEscape: func(win *gpui.Window) {
							update(func(s *Workspace) {
								if cur := s.dbTabFor(buf); cur != nil {
									cur.editing = false
								}
							})
							win.Refresh()
						},
					}))
				}}
			}
			st.tableObj, st.gridCols = buildKitTable(res, t, ws.CharAdvance, st.colWidths, editRef, false)
			st.gridSig = gridSignature(st)
		}
	} else if st.tableObj != nil {
		st.tableObj.Rows(nil)
	}
	bindGridHandlers(st, st.tableObj, update, buf, w)
	totalW := float32(32) // kit selection gutter; columns added below
	for i := 0; i <= len(st.columns); i++ {
		totalW += st.tableObj.ColumnWidth(i)
	}
	vpW := max(200, winW-ws.paneLeft()-ws.rightPanelWidth()-8)
	st.tableObj.Height(gridH).Width(max(vpW, totalW))
	// Persist kit drag-resized column widths by header name so a page
	// reload keeps the user's layout (kit resizing is built-in).
	if st.colWidths == nil {
		st.colWidths = map[string]float32{}
	}
	for i := 1; i <= len(st.columns); i++ {
		if cw := st.tableObj.ColumnWidth(i); cw > 0 {
			st.colWidths[st.columns[i-1].Name] = cw
		}
	}
	if st.gridScrollH == nil {
		st.gridScrollH = elements.NewScrollHandle()
	}
	persistScrollLeft(st.gridScrollH, &st.gridScrollLeft)
	gridWrap := elements.NewDiv().ID(elements.ButtonID("db-grid-scroll-" + buf.Name)).FlexShrink(0).
		OverflowXScroll().TrackScroll(st.gridScrollH).
		OnScroll(func(ev platform.ScrollEvent, win *gpui.Window) {
			delta := ev.Delta.PixelDelta(geometry.Px(20))
			dx, dy := delta.X.AsF32(), delta.Y.AsF32()
			if ev.Modifiers.Shift && dx == 0 {
				dx, dy = dy, 0 // shift+wheel pans horizontally
			}
			if dx == 0 {
				return // vertical stays with the table's own viewport
			}
			st.gridScrollLeft = max(0, st.gridScrollLeft-dx)
			st.gridScrollH.ScrollLeftBy(-dx)
			win.StopPropagation()
			win.Refresh()
		})
	// Custom header row (kit header hidden): labels follow column
	// alignment and clip instead of overflowing, and the resize
	// handles live on the header cells' right edges.
	contentCol := elements.NewDiv().Flex().FlexCol().Px(ui.DefPx(4)).
		Child(renderDBGridHeader(st, buf, t)).
		Child(st.tableObj)
	gridBox := elements.NewDiv().Flex().FlexCol().FlexShrink(0).Relative().Child(gridWrap.Child(contentCol))
	if bar := hScrollBar("db-grid-hscroll", t, st.gridScrollH, &st.gridScrollLeft); bar != nil {
		gridBox = gridBox.Child(bar)
	}
	col = col.Child(gridBox)

	// Bottom action bar (SQL editing).
	if st.category == database.CategorySQL {
		col = col.Child(renderDBDataActions(ws, buf, st, t, update, w))
	} else if st.category == database.CategoryKeyValue {
		col = col.Child(renderRedisKeyInfo(ws, buf, st, t, update, w))
	}
	return col
}

// gridStale compares the data-tab signature with the one the grid was
// built from (rows fingerprint + pending-edit count).
func gridSignature(st *dbTabState) string {
	base := ""
	if len(st.rows) == 0 {
		base = fmt.Sprintf("empty/%d", len(st.dirtyCells))
	} else {
		base = fmt.Sprintf("%d/%d/%v/dirty%d", len(st.rows), len(st.rows[0]), st.rows[0][0], len(st.dirtyCells))
	}
	if st.editing {
		base += fmt.Sprintf("/edit%d,%d", st.editRow, st.editCol)
	}
	return base
}

func gridStale(st *dbTabState) bool {
	return st.gridSig != gridSignature(st)
}

func renderDBDataControls(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	reload := func(win *gpui.Window) {
		update(func(s *Workspace) {
			if cur := s.dbTabFor(buf); cur != nil {
				cur.page = 0
			}
			s.loadDBData(buf, update, win)
		})
		win.Refresh()
	}
	whereLabel := "WHERE"
	if st.category == database.CategoryDocument {
		whereLabel = "Filter JSON"
	} else if st.category == database.CategorySearch {
		whereLabel = "Query DSL"
	}
	row := elements.NewDiv().Flex().FlexWrap().ItemsCenter().FlexShrink(0).MinH(ui.Px(36)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1)
	// WHERE segment (flexible). Wraps below ORDER BY when the pane
	// is too narrow for both segments on one line.
	segL := elements.NewDiv().Flex().ItemsCenter().Flex1().FlexBasis(ui.Px(320)).MinW_0().H(ui.Px(36)).Gap(ui.DefPx(6)).Px(ui.DefPx(8))
	segL = segL.
		Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(elements.NewText("▽ " + whereLabel + ":").WithTextColor(t.Dim))).
		Child(elements.NewDiv().Flex1().MinW_0().Child(ui.RenderInput(ui.InputConfig{
			ID: "db-where-" + buf.Name, State: &st.whereInput, Theme: t, Placeholder: wherePlaceholder(st), Focus: st.whereFocus,
			Update:  func(f func(*ui.InputState)) { update(func(s *Workspace) { f(&s.dbTabFor(buf).whereInput) }) },
			OnEnter: func(win *gpui.Window) { reload(win) },
		}))).
		Child(ui.Button("db-apply-"+buf.Name, "Apply", t, false, reload))
	row = row.Child(segL)
	// ORDER BY segment (SQL only, shrink-proof).
	if st.category == database.CategorySQL {
		segR := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(36)).Gap(ui.DefPx(6)).Px(ui.DefPx(8))
		segR = segR.
			Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(elements.NewText("◇ ORDER BY:").WithTextColor(t.Dim))).
			Child(elements.NewDiv().W(ui.Px(150)).FlexShrink(0).Child(ui.RenderInput(ui.InputConfig{
				ID: "db-sort-" + buf.Name, State: &st.sortInput, Theme: t, Placeholder: "column", Focus: st.sortFocus,
				Update:  func(f func(*ui.InputState)) { update(func(s *Workspace) { f(&s.dbTabFor(buf).sortInput) }) },
				OnEnter: func(win *gpui.Window) { reload(win) },
			}))).
			Child(ui.Button("db-sortdir-"+buf.Name, map[bool]string{true: "DESC", false: "ASC"}[st.sortDesc], t, false, func(win *gpui.Window) {
				update(func(s *Workspace) {
					if cur := s.dbTabFor(buf); cur != nil {
						cur.sortDesc = !cur.sortDesc
						cur.page = 0
					}
					s.loadDBData(buf, update, win)
				})
				win.Refresh()
			}))
		row = row.Child(segR)
	}
	return row
}

func wherePlaceholder(st *dbTabState) string {
	switch st.category {
	case database.CategoryDocument:
		return `{"active": true}`
	case database.CategorySearch:
		return `{"term": {"status": "ok"}}`
	case database.CategoryWideColumn:
		return "id = 1"
	default:
		return "status = 'ok'"
	}
}

func applyDBCellEdit(ws *Workspace, buf *editor.Buffer, update updateFn, w *gpui.Window) {
	update(func(s *Workspace) {
		cur := s.dbTabFor(buf)
		if cur == nil {
			return
		}
		if cur.dirtyCells == nil {
			cur.dirtyCells = map[[2]int]string{}
		}
		cur.dirtyCells[[2]int{cur.editRow, cur.editCol}] = strings.ReplaceAll(cur.editInput.String(), "\\n", "\n")
		cur.editing = false
	})
	if w != nil {
		w.Refresh()
	}
}

func renderDBDataActions(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	pending := len(st.dirtyCells) + len(st.deletedRows)
	row := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(30)).Gap(ui.DefPx(4)).Px(ui.DefPx(8)).
		BgColor(t.Surface).BorderT_1().BorderColor(t.Surface1)
	// Left: pending summary or the editing hint (ellipsized).
	var left gpui.Element
	if pending > 0 {
		left = elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().
			Child(elements.NewText(fmt.Sprintf("%d pending change%s — Submit or Discard", pending, pluralS(pending))).WithTextColor(t.Accent))
	} else {
		left = elements.NewDiv().Flex1().MinW_0().OverflowHidden().WhitespaceNowrap().
			Child(elements.NewText("Double-click a cell to edit").WithTextColor(t.Dim))
	}
	row = row.Child(left)
	icon := func(id, ic, tip string, fn func(*gpui.Window)) gpui.Element {
		return dbToolbarIcon(id, ic, tip, t, false, fn)
	}
	row = row.Child(icon("db-copy-cell-"+buf.Name, "copy", "Copy cell", func(win *gpui.Window) {
		update(func(s *Workspace) {
			cur := s.dbTabFor(buf)
			if cur == nil || cur.tableObj == nil {
				return
			}
			if ri, ci, ok := cur.tableObj.SelectedCell(); ok && ri >= 0 && ri < len(cur.rows) && ci-1 >= 0 && ci-1 < len(cur.rows[ri]) {
				if v := cur.rows[ri][ci-1]; v != nil {
					s.copyText(database.FormatValue(v))
				}
			} else {
				s.db.status = "Select a cell first"
			}
		})
		win.Refresh()
	})).
		Child(icon("db-copy-row-"+buf.Name, "filecode", "Copy row (TSV)", func(win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.dbTabFor(buf)
				if cur == nil || cur.selRow < 0 || cur.selRow >= len(cur.rows) {
					s.db.status = "Select a row first"
					return
				}
				s.copyText(copyResultTSV(&database.Result{Rows: [][]database.Value{cur.rows[cur.selRow]}}))
			})
			win.Refresh()
		})).
		Child(icon("db-view-cell-"+buf.Name, "eye", "View cell value", func(win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.dbTabFor(buf)
				if cur == nil || cur.tableObj == nil {
					return
				}
				if ri, ci, ok := cur.tableObj.SelectedCell(); ok && ri >= 0 && ri < len(cur.rows) && ci-1 >= 0 && ci-1 < len(cur.rows[ri]) {
					cur.viewText = database.FormatValue(cur.rows[ri][ci-1])
					cur.viewOpen = true
				} else {
					s.db.status = "Select a cell first"
				}
			})
			win.Refresh()
		})).
		Child(icon("db-delete-row-"+buf.Name, "delete", "Delete selected row (on Submit)", func(win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.dbTabFor(buf)
				if cur == nil || cur.selRow < 0 {
					return
				}
				if cur.deletedRows == nil {
					cur.deletedRows = map[int]bool{}
				}
				cur.deletedRows[cur.selRow] = true
			})
			win.Refresh()
		}))
	// Pagination (icon buttons + label), right-aligned.
	pageLabel := fmt.Sprintf("Page %d", st.page+1)
	if st.total >= 0 && st.pageSize > 0 {
		pages := int((st.total + int64(st.pageSize) - 1) / int64(st.pageSize))
		if pages < 1 {
			pages = 1
		}
		pageLabel = fmt.Sprintf("Page %d of %d", st.page+1, pages)
	}
	nav := func(id, ic string, target func(int) int) gpui.Element {
		return icon(id, ic, "", func(win *gpui.Window) {
			update(func(s *Workspace) {
				if cur := s.dbTabFor(buf); cur != nil {
					cur.page = target(cur.page)
					if cur.page < 0 {
						cur.page = 0
					}
				}
				s.loadDBData(buf, update, win)
			})
			win.Refresh()
		})
	}
	row = row.Child(elements.NewDiv().W(ui.Px(1)).H(ui.Px(18)).BgColor(t.Surface2).Mx(ui.Px(4))).
		Child(nav("db-page-first-"+buf.Name, "chevrons-left", func(int) int { return 0 })).
		Child(nav("db-page-prev-"+buf.Name, "chevron-left", func(p int) int { return p - 1 })).
		Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Px(ui.DefPx(4)).Child(elements.NewText(pageLabel).WithTextColor(t.Dim))).
		Child(nav("db-page-next-"+buf.Name, "chevron-right", func(p int) int { return p + 1 })).
		Child(nav("db-page-last-"+buf.Name, "chevrons-right", func(p int) int {
			if st.total > 0 && st.pageSize > 0 {
				return int((st.total - 1) / int64(st.pageSize))
			}
			return p + 1
		}))
	return row
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func renderRedisKeyInfo(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	typ := ""
	if len(st.rows) > 0 && len(st.rows[0]) > 0 {
		typ = database.FormatValue(st.rows[0][0])
	}
	return elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(32)).Px(ui.DefPx(8)).
		BgColor(t.Surface).BorderT_1().BorderColor(t.Surface1).
		Child(elements.NewText("key type: " + typ + " · use the console for writes").WithTextColor(t.Dim))
}

// ---------- DDL tab ----------

func renderDBDDLTab(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	if !st.ddlLoaded {
		sess := ws.dbSession(st.profileID)
		if sess != nil {
			st.ddlLoaded = true // load once; async below fills text
			schema, object := st.schema, st.object
			dispatch := ws.dispatch
			if dispatch == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				ddl, err := sess.TableDDL(ctx, schema, object)
				cancel()
				if err == nil {
					st.ddlText = ddl
				} else {
					st.ddlText = "-- " + err.Error()
				}
			} else {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					ddl, err := sess.TableDDL(ctx, schema, object)
					dispatch(func() {
						defer func() { _ = recover() }()
						update(func(s *Workspace) {
							if cur := s.dbTabFor(buf); cur != nil {
								if err != nil {
									cur.ddlText = "-- " + err.Error()
								} else {
									cur.ddlText = ddl
								}
							}
						})
						if w != nil {
							w.Refresh()
						}
					})
				}()
			}
		}
	}
	persistScroll(st.textScroll, &st.textTop)
	box := elements.NewDiv().ID(elements.ButtonID("db-ddl")).Flex().FlexCol().FlexBasis(ui.Px(0)).FlexGrow(1).MinH_0().
		OverflowYScroll().TrackScroll(st.textScroll).BgColor(t.EditorBg).Px(ui.DefPx(10)).Py(ui.DefPx(8))
	text := st.ddlText
	if text == "" {
		text = "-- loading…"
	}
	for _, line := range strings.Split(text, "\n") {
		box = box.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(ui.MonoText(line, t.Text)))
	}
	return box
}

// renderDBCellViewer shows one cell's full value (the overflow escape
// hatch next to truncation tooltips and double-click editing).
func renderDBCellViewer(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	col := elements.NewDiv().Flex().FlexCol().FlexShrink(0).H(ui.Px(170)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1)
	head := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(30)).Gap(ui.DefPx(6)).Px(ui.DefPx(8)).
		Child(elements.NewText("Cell value").WithTextColor(t.Text)).
		Child(elements.NewDiv().FlexGrow(1)).
		Child(ui.Button("db-view-copy-"+buf.Name, "Copy", t, false, func(win *gpui.Window) {
			if cur := ws.dbTabFor(buf); cur != nil {
				ws.copyText(cur.viewText)
			}
		})).
		Child(ui.Button("db-view-close-"+buf.Name, "Close", t, false, func(win *gpui.Window) {
			update(func(s *Workspace) {
				if cur := s.dbTabFor(buf); cur != nil {
					cur.viewOpen = false
				}
			})
			win.Refresh()
		}))
	col = col.Child(head)
	scroll := elements.NewDiv().ID(elements.ButtonID("db-cell-viewer")).Flex().FlexCol().Flex1().MinH_0().
		OverflowYScroll().Px(ui.DefPx(8)).Py(ui.DefPx(6))
	lines := strings.Split(st.viewText, "\n")
	for i, ln := range lines {
		if i >= 500 {
			scroll = scroll.Child(elements.NewDiv().FlexShrink(0).Child(ui.MonoText("…", t.Dim)))
			break
		}
		scroll = scroll.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(ui.MonoText(ln, t.Text)))
	}
	col = col.Child(scroll)
	return col
}

// dbToolbarIcon is a 26px icon button for the data-tab toolbar.
func dbToolbarIcon(id, icon, tip string, t ui.Theme, active bool, fn func(*gpui.Window)) *elements.Div {
	color := t.Dim
	if active {
		color = t.Accent
	}
	b := elements.NewDiv().ID(elements.ButtonID(id)).Flex().FlexShrink(0).ItemsCenter().JustifyCenter().
		W(ui.Px(26)).H(ui.Px(26)).Rounded(ui.AbsPx(4)).CursorPointer().WhitespaceNowrap().
		TooltipBuilder(ui.Tooltip(tip)).
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
		Child(ui.ToolbarIcon(icon, color)).
		OnClick(func(_ gpui.ClickEvent, win *gpui.Window) { fn(win) })
	if active {
		b = b.BgColor(t.Surface2)
	}
	return b
}

func dbToolbarDivider(t ui.Theme) gpui.Element {
	return elements.NewDiv().FlexShrink(0).W(ui.Px(1)).H(ui.Px(18)).BgColor(t.Surface2).Mx(ui.Px(4))
}

// visibleColumns builds the kit column set honoring hidden columns
// and persisted widths.
func visibleColumns(st *dbTabState) []component.TableColumn {
	cols := []component.TableColumn{{ID: "_rn", Header: "#", Width: 48, Align: "right", NoResize: true}}
	for i, c := range st.columns {
		if st.hiddenCols != nil && st.hiddenCols[c.Name] {
			continue
		}
		w := float32(140)
		if st.colWidths != nil {
			if sw, ok := st.colWidths[c.Name]; ok && sw > 0 {
				w = sw
			}
		}
		minW := clampF(float32(len([]rune(c.Name)))*7.5+24, 60, 220)
		cols = append(cols, component.TableColumn{ID: c.Name, Header: c.Name, Width: w, MinWidth: minW, Align: columnAlign(database.Column{Name: c.Name, Type: c.Type}, st.rows, i)})
	}
	return cols
}

// renderDBDataToolbar is the IntelliJ-style icon toolbar above the
// data grid: refresh/filter/DDL/insert/discard/submit on the left,
// export + columns + overflow on the right.
func renderDBDataToolbar(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window, openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])) gpui.Element {
	p, _ := ws.dbProfile(st.profileID)
	isSQL := st.category == database.CategorySQL
	pending := len(st.dirtyCells) + len(st.deletedRows)
	row := elements.NewDiv().Flex().FlexWrap().ItemsCenter().FlexShrink(0).MinH(ui.Px(34)).Gap(ui.DefPx(2)).Px(ui.DefPx(6)).Py(ui.DefPx(3)).
		BgColor(t.Surface).BorderB_1().BorderColor(t.Surface1)
	icon := func(id, ic, tip string, active bool, fn func(*gpui.Window)) gpui.Element {
		return dbToolbarIcon(id, ic, tip, t, active, fn)
	}
	row = row.Child(icon("db-tb-refresh-"+buf.Name, "refresh", "Refresh data", false, func(win *gpui.Window) {
		update(func(s *Workspace) { s.loadDBData(buf, update, win) })
		win.Refresh()
	}))
	if st.category == database.CategorySQL || st.category == database.CategoryDocument || st.category == database.CategoryWideColumn || st.category == database.CategorySearch {
		row = row.Child(icon("db-tb-filter-"+buf.Name, "search", "Toggle filter row", st.showFilter, func(win *gpui.Window) {
			update(func(s *Workspace) {
				if cur := s.dbTabFor(buf); cur != nil {
					cur.showFilter = !cur.showFilter
				}
			})
			win.Refresh()
		}))
	}
	if isSQL {
		ddlBtn := elements.NewDiv().ID(elements.ButtonID("db-tb-ddl-"+buf.Name)).Flex().FlexShrink(0).ItemsCenter().
			H(ui.Px(26)).Px(ui.DefPx(8)).Rounded(ui.AbsPx(4)).CursorPointer().
			Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
			Child(elements.NewText("DDL").WithTextColor(t.Text)).
			OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
				update(func(s *Workspace) { s.openDBDDL(p, st.schema, st.object) })
				win.Refresh()
			})
		row = row.Child(ddlBtn)
		row = row.Child(dbToolbarDivider(t))
		row = row.Child(icon("db-tb-insert-"+buf.Name, "plus", "New row", false, func(win *gpui.Window) {
			update(func(s *Workspace) {
				if ins := s.newDBInsertState(buf); ins != nil {
					s.dbInsert = ins
				} else {
					s.db.status = "No columns known yet — expand the table in the Database panel first"
				}
			})
			win.Refresh()
		}))
		row = row.Child(icon("db-tb-discard-"+buf.Name, "undo", "Discard pending changes", pending > 0, func(win *gpui.Window) {
			update(func(s *Workspace) {
				if cur := s.dbTabFor(buf); cur != nil {
					cur.dirtyCells = map[[2]int]string{}
					cur.deletedRows = map[int]bool{}
					cur.editing = false
				}
			})
			win.Refresh()
		}))
		// Submit: accent-filled check when changes are pending.
		submitIconCol := t.Dim
		if pending > 0 {
			submitIconCol = gc.RGB(0xFFFFFF).Hsla()
		}
		submitBtn := elements.NewDiv().ID(elements.ButtonID("db-tb-submit-"+buf.Name)).Flex().FlexShrink(0).ItemsCenter().JustifyCenter().
			W(ui.Px(26)).H(ui.Px(26)).Rounded(ui.AbsPx(4)).CursorPointer().TooltipBuilder(ui.Tooltip("Submit changes")).
			Child(ui.ToolbarIcon("check", submitIconCol)).
			OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
				update(func(s *Workspace) { s.submitDBEdits(buf, update, win) })
				win.Refresh()
			})
		if pending > 0 {
			submitBtn = submitBtn.BgColor(t.Accent)
		}
		row = row.Child(submitBtn)
	}
	row = row.Child(elements.NewDiv().FlexGrow(1).MinW_0())
	if st.total >= 0 {
		row = row.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Px(ui.DefPx(4)).
			Child(elements.NewText(fmt.Sprintf("%d rows", st.total)).WithTextColor(t.Dim)))
	}
	if isSQL {
		row = row.Child(icon("db-tb-export-"+buf.Name, "download", "Export", false, func(win *gpui.Window) {
			openContext([]ui.MenuItem{
				{Label: "Export to CSV…", Action: func() {
					update(func(s *Workspace) { s.exportDBTable(p, st.schema, st.object, "csv", update, win) })
				}},
				{Label: "Export to JSON…", Action: func() {
					update(func(s *Workspace) { s.exportDBTable(p, st.schema, st.object, "json", update, win) })
				}},
			}, geometry.Point[geometry.Pixels]{X: geometry.Px(200), Y: geometry.Px(120)})
			win.Refresh()
		}))
		row = row.Child(icon("db-tb-columns-"+buf.Name, "table", "Columns…", false, func(win *gpui.Window) {
			var items []ui.MenuItem
			for _, c := range st.columns {
				c := c
				hidden := st.hiddenCols != nil && st.hiddenCols[c.Name]
				items = append(items, ui.MenuItem{Label: c.Name, HasCheck: true, Checked: !hidden, Action: func() {
					update(func(s *Workspace) {
						cur := s.dbTabFor(buf)
						if cur == nil {
							return
						}
						if cur.hiddenCols == nil {
							cur.hiddenCols = map[string]bool{}
						}
						cur.hiddenCols[c.Name] = !cur.hiddenCols[c.Name]
						if cur.tableObj != nil {
							cur.gridCols = visibleColumns(cur)
							cur.tableObj.Columns(cur.gridCols)
						}
						cur.gridSig = "" // force rebuild on next frame
					})
					win.Refresh()
				}})
			}
			openContext(items, geometry.Point[geometry.Pixels]{X: geometry.Px(220), Y: geometry.Px(120)})
			win.Refresh()
		}))
	}
	// Overflow menu.
	overflowBtn := elements.NewDiv().ID(elements.ButtonID("db-tb-overflow-"+buf.Name)).Flex().FlexShrink(0).ItemsCenter().JustifyCenter().
		W(ui.Px(26)).H(ui.Px(26)).Rounded(ui.AbsPx(4)).CursorPointer().
		Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface2) }).
		Child(elements.NewText("•••").WithTextColor(t.Text)).
		OnClick(func(ev gpui.ClickEvent, win *gpui.Window) {
			openContext([]ui.MenuItem{
				{Label: "Copy Cell", Action: func() {
					update(func(s *Workspace) {
						cur := s.dbTabFor(buf)
						if cur != nil && cur.tableObj != nil {
							if ri, ci, ok := cur.tableObj.SelectedCell(); ok && ri >= 0 && ri < len(cur.rows) && ci-1 >= 0 && ci-1 < len(cur.rows[ri]) {
								if v := cur.rows[ri][ci-1]; v != nil {
									s.copyText(database.FormatValue(v))
								}
							}
						}
					})
				}},
				{Label: "Copy Row", Action: func() {
					update(func(s *Workspace) {
						cur := s.dbTabFor(buf)
						if cur != nil && cur.selRow >= 0 && cur.selRow < len(cur.rows) {
							s.copyText(copyResultTSV(&database.Result{Rows: [][]database.Value{cur.rows[cur.selRow]}}))
						}
					})
				}},
				{Label: "View Cell Value", Action: func() {
					update(func(s *Workspace) {
						cur := s.dbTabFor(buf)
						if cur != nil && cur.tableObj != nil {
							if ri, ci, ok := cur.tableObj.SelectedCell(); ok && ri >= 0 && ri < len(cur.rows) && ci-1 >= 0 && ci-1 < len(cur.rows[ri]) {
								cur.viewText = database.FormatValue(cur.rows[ri][ci-1])
								cur.viewOpen = true
							}
						}
					})
				}},
				{Separator: true},
				{Label: "Submit Changes", Disabled: pending == 0, Action: func() {
					update(func(s *Workspace) { s.submitDBEdits(buf, update, win) })
				}},
				{Label: "Discard Changes", Disabled: pending == 0, Action: func() {
					update(func(s *Workspace) {
						if cur := s.dbTabFor(buf); cur != nil {
							cur.dirtyCells = map[[2]int]string{}
							cur.deletedRows = map[int]bool{}
							cur.editing = false
						}
					})
				}},
			}, ev.Down.Position)
			win.Refresh()
		})
	row = row.Child(overflowBtn)
	return row
}

// --- insert-row modal ---

type dbInsertState struct {
	tabBuf *editor.Buffer
	fields []insertField
}

type insertField struct {
	col   database.ColumnInfo
	input ui.InputState
	focus gpui.FocusHandle
}

func (ws *Workspace) newDBInsertState(buf *editor.Buffer) *dbInsertState {
	st := ws.dbTabFor(buf)
	if st == nil || len(st.columns) == 0 {
		return nil
	}
	ins := &dbInsertState{tabBuf: buf}
	for _, c := range st.columns {
		ins.fields = append(ins.fields, insertField{col: c, focus: gpui.NewFocusHandle()})
	}
	return ins
}

func (ws *Workspace) saveDBInsert(ins *dbInsertState, update updateFn, w *gpui.Window) {
	st := ws.dbTabFor(ins.tabBuf)
	if st == nil {
		return
	}
	sess := ws.dbSession(st.profileID)
	sqlSess, ok := sess.(*database.SQLSession)
	if !ok || sqlSess == nil {
		ws.db.status = "Insert is only available for SQL engines"
		return
	}
	var cols, vals []string
	for _, f := range ins.fields {
		v := strings.TrimSpace(f.input.String())
		if v == "" {
			continue
		}
		cols = append(cols, sqlSess.Dialect.QuoteIdent(f.col.Name))
		vals = append(vals, sqlLiteral(v, f.col))
	}
	if len(cols) == 0 {
		ws.db.status = "Enter at least one value"
		return
	}
	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", sqlSess.Dialect.QualifiedName(st.schema, st.object), strings.Join(cols, ", "), strings.Join(vals, ", "))
	dispatch := ws.dispatch
	done := func(err error) {
		update(func(s *Workspace) {
			if err != nil {
				s.db.status = "Insert failed: " + err.Error()
				return
			}
			if s.dbInsert == ins {
				s.dbInsert = nil
			}
			s.db.status = "Row inserted"
			s.loadDBData(ins.tabBuf, update, w)
		})
		if w != nil {
			w.Refresh()
		}
	}
	if dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_, err := sess.Exec(ctx, stmt)
		cancel()
		done(err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := sess.Exec(ctx, stmt)
		dispatch(func() {
			defer func() { _ = recover() }()
			done(err)
		})
	}()
}

func renderDBInsertModal(ws *Workspace, ins *dbInsertState, t ui.Theme, update updateFn, winW, winH float32, w *gpui.Window) []gpui.Element {
	st := ws.dbTabFor(ins.tabBuf)
	title := "New Row"
	if st != nil {
		title = "New Row — " + st.object
	}
	body := func() gpui.Element {
		scroll := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowYScroll().Px(ui.DefPx(16)).Py(ui.DefPx(10)).Gap(ui.DefPx(4))
		for i := range ins.fields {
			f := &ins.fields[i]
			hint := f.col.Type
			if f.col.PK {
				hint += " · PK"
			}
			scroll = scroll.Child(elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).H(ui.Px(34)).Gap(ui.DefPx(10)).
				Child(elements.NewDiv().W(ui.Px(170)).FlexShrink(0).OverflowHidden().WhitespaceNowrap().
					Child(elements.NewText(f.col.Name+" ").WithTextColor(t.Text)).
					Child(elements.NewText(hint).WithTextColor(t.Dim))).
				Child(elements.NewDiv().Flex1().MinW_0().Child(ui.RenderInput(ui.InputConfig{
					ID: fmt.Sprintf("db-insert-%d", i), State: &f.input, Theme: t, Placeholder: "NULL / default", Focus: f.focus,
					Update: func(ff func(*ui.InputState)) { update(func(s *Workspace) { ff(&f.input) }) },
				}))))
		}
		footer := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).Gap(ui.DefPx(8)).BorderT_1().BorderColor(t.Surface1).Px(ui.DefPx(16)).Py(ui.DefPx(10)).
			Child(elements.NewDiv().FlexGrow(1)).
			Child(ui.Button("db-insert-cancel", "Cancel", t, false, func(win *gpui.Window) {
				update(func(s *Workspace) { s.dbInsert = nil })
				win.Refresh()
			})).
			Child(ui.Button("db-insert-save", "Insert Row", t, true, func(win *gpui.Window) {
				ws.saveDBInsert(ins, update, win)
			}))
		outer := elements.NewDiv().Flex().FlexCol().Flex1().MinH_0().OverflowHidden()
		return outer.Child(scroll).Child(footer)
	}
	return ui.RenderModal(ui.ModalConfig{
		Theme: t, Title: title, Width: 560, Height: 460,
		WindowSize: geometry.SizePixels(winW, winH),
		Focus:      ws.FocusModal,
		Body:       body,
		OnClose: func(win *gpui.Window) {
			update(func(s *Workspace) { s.dbInsert = nil })
			win.Refresh()
		},
	})
}
