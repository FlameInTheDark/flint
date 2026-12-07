package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/FlameInTheDark/flint/internal/database"
	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/ui"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/style"

	gc "github.com/FlameInTheDark/go-gpui/color"
	"gopkg.in/yaml.v3"
)

// kvKeySeparator splits Redis key names into namespace segments — the
// grouping the Database explorer tree and other Redis tools (RDM,
// DataGrip) use for the keyspace.
const kvKeySeparator = ":"

// kvKeyNode is one segment of a grouped keyspace tree. A node carries a
// key of its own (self) when a key ends exactly at this prefix, and may
// still have child segments below it.
type kvKeyNode struct {
	segment  string
	prefix   string // full ":"-joined prefix from the root
	self     *database.TableInfo
	children map[string]*kvKeyNode
	order    []string
	count    int // keys at or below this node
}

// buildKVKeyTree groups keys by their ":" segments (insertion order is
// preserved; callers pass name-sorted keys).
func buildKVKeyTree(items []database.TableInfo) *kvKeyNode {
	root := &kvKeyNode{children: map[string]*kvKeyNode{}}
	for i := range items {
		t := &items[i]
		parts := strings.Split(t.Name, kvKeySeparator)
		node := root
		node.count++
		for _, seg := range parts {
			child, ok := node.children[seg]
			if !ok {
				prefix := seg
				if node.prefix != "" {
					prefix = node.prefix + kvKeySeparator + seg
				}
				child = &kvKeyNode{segment: seg, prefix: prefix, children: map[string]*kvKeyNode{}}
				node.children[seg] = child
				node.order = append(node.order, seg)
			}
			child.count++
			node = child
		}
		node.self = t
	}
	return root
}

// kvTypeVisual maps a Redis type name to its explorer icon and accent.
func kvTypeVisual(t ui.Theme, typ string) (string, gc.Hsla, bool) {
	// Tree rows carry "type · ttl" subs; reduce to the type word.
	if i := strings.Index(typ, "·"); i >= 0 {
		typ = typ[:i]
	}
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "string":
		return "file-text", t.Sky, true
	case "hash":
		return "hash", t.Orange, true
	case "list":
		return "list", t.Green, true
	case "set":
		return "layers", t.Mauve, true
	case "zset":
		return "trending-up", t.Yellow, true
	case "stream":
		return "waves", t.Teal, true
	}
	return "", t.Text, false
}

// kvTTLText formats a TTL compactly for tree rows ("45s", "12m", "2h", "3d").
func kvTTLText(sec int64) string {
	if sec <= 0 {
		return "<1s"
	}
	switch {
	case sec < 60:
		return fmt.Sprintf("%ds", sec)
	case sec < 3600:
		return fmt.Sprintf("%dm", sec/60)
	case sec < 86400:
		return fmt.Sprintf("%dh", sec/3600)
	default:
		return fmt.Sprintf("%dd", sec/86400)
	}
}

// kvTTLLong formats a TTL for the key header ("expires in 2h 15m").
func kvTTLLong(sec int64) string {
	if sec <= 0 {
		return "expires in <1s"
	}
	units := []struct {
		v int64
		s string
	}{
		{sec / 86400, "d"},
		{sec % 86400 / 3600, "h"},
		{sec % 3600 / 60, "m"},
		{sec % 60, "s"},
	}
	var parts []string
	for _, u := range units {
		if u.v > 0 {
			parts = append(parts, strconv.FormatInt(u.v, 10)+u.s)
		}
	}
	if len(parts) > 2 {
		parts = parts[:2]
	}
	return "expires in " + strings.Join(parts, " ")
}

func kvSizeText(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1024*1024*1024))
	}
}

// kvKeySub is the tree row subtitle for a key: its type, plus TTL when set.
func kvKeySub(t database.TableInfo) string {
	sub := t.Kind
	// TTL 0 also means "unknown" for non-KV rows; real sub-second
	// expiries surface in the key header (<1s) instead of the tree.
	if t.TTL > 0 {
		sub += " · " + kvTTLText(t.TTL)
	}
	return sub
}

// inferKVType recovers the key type for sessions without typed detail
// (the fallback fetch shapes columns the same way keyDetailResult does).
func inferKVType(st *dbTabState) string {
	if st.keyType != "" {
		return st.keyType
	}
	if len(st.columns) >= 2 {
		switch {
		case st.columns[0].Name == "field":
			return "hash"
		case st.columns[0].Name == "member":
			return "zset"
		case st.columns[0].Name == "#":
			return "list"
		case st.columns[0].Name == "id" && len(st.columns) >= 3:
			return "stream"
		}
	}
	return "string"
}

// renderDBKeyTab is the structured Redis key viewer (mode "key"): a
// header with type/TTL/size/count, an optional value filter, and a
// per-type body — text for strings (JSON pretty-printed), two-column
// rows for hash/zset, indexed rows for lists, members for sets, and
// grouped entries for streams. Clicking a row opens the cell viewer.
func renderDBKeyTab(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window, winW, winH float32) gpui.Element {
	typ := inferKVType(st)
	col := elements.NewDiv().Flex().FlexCol().FlexGrow(1).MinH_0().OverflowHidden().BgColor(t.EditorBg)

	// Header: type icon, key name, meta line, refresh.
	icon, iconCol, ok := kvTypeVisual(t, typ)
	if !ok {
		icon, iconCol = "key", t.Orange
	}
	var meta []string
	meta = append(meta, typ)
	if st.keyTTL >= 0 {
		meta = append(meta, kvTTLLong(st.keyTTL))
	} else if st.keyTTL == -1 {
		meta = append(meta, "no expiry")
	}
	if st.keySize > 0 {
		meta = append(meta, kvSizeText(st.keySize))
	}
	if st.keyCount >= 0 {
		if typ == "string" {
			meta = append(meta, fmt.Sprintf("%d bytes", st.keyCount))
		} else {
			meta = append(meta, fmt.Sprintf("%d elements", st.keyCount))
		}
	}
	head := elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(8)).FlexShrink(0).
		Px(ui.DefPx(10)).Py(ui.DefPx(7)).BorderB_1().BorderColor(t.Surface1).BgColor(t.Surface)
	head = head.Child(ui.ToolbarIcon(icon, iconCol))
	titleCol := elements.NewDiv().Flex().FlexCol().MinW_0().FlexShrink(0)
	titleCol = titleCol.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().FontWeight(600).Child(
		elements.NewText(st.object).WithTextColor(t.Text)))
	titleCol = titleCol.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(
		elements.NewText(strings.Join(meta, "  ·  ")).WithTextColor(t.Dim)))
	head = head.Child(titleCol)
	head = head.Child(elements.NewDiv().FlexGrow(1).MinW_0())
	head = head.Child(dbToolbarIcon("db-key-refresh-"+buf.Name, "refresh", "Refresh key", t, false, func(win *gpui.Window) {
		update(func(s *Workspace) { s.loadDBData(buf, update, win) })
		win.Refresh()
	}))
	col = col.Child(head)

	if st.loadErr != "" {
		col = col.Child(elements.NewDiv().Px(ui.DefPx(8)).Py(ui.DefPx(6)).
			Child(elements.NewText(st.loadErr).WithTextColor(t.Red)))
	}
	if typ == "string" && st.keyEd != nil {
		availW2 := max(300, winW-ws.paneLeft()-ws.rightPanelWidth()-16)
		dirty := st.keyEd.text() != st.keyStr
		trow := elements.NewDiv().Flex().ItemsCenter().FlexWrap().Gap(ui.DefPx(8)).FlexShrink(0).
			Px(ui.DefPx(10)).Py(ui.DefPx(6)).BorderB_1().BorderColor(t.Surface1).BgColor(t.Surface)
		trow = trow.Child(renderKVFormatSelector(ws, buf, st, t, update, w))
		if lang := resolveKVLang(kvFormatOf(st), st.keyEd.text()); lang == "json" || lang == "xml" {
			trow = trow.Child(ui.Button("db-key-formatbtn-"+buf.Name, "Format", t, false, func(win *gpui.Window) {
				ws.formatKVEditor(buf, update, win, false)
			}))
		}
		trow = trow.Child(elements.NewDiv().FlexGrow(1).MinW_0())
		trow = trow.Child(ui.Button("db-key-save-"+buf.Name, "Save", t, dirty, func(win *gpui.Window) {
			ws.saveKVStringValue(buf, update, win)
		}))
		col = col.Child(trow)
		if st.keyErr != "" {
			col = col.Child(elements.NewDiv().Px(ui.DefPx(10)).Py(ui.DefPx(4)).Child(
				elements.NewText(st.keyErr).WithTextColor(t.Red)))
		}
		editorH := max(160, ws.paneHeight()-220)
		col = col.Child(elements.NewDiv().FlexGrow(1).MinH_0().Child(
			renderKVEditorPane(ws, st.keyEd, t, update, w, availW2, editorH, func() {
				ws.saveKVStringValue(buf, update, w)
			})))
		return col
	}
	if st.viewOpen {
		col = col.Child(renderDBCellViewer(ws, buf, st, t, update, w))
	}

	availW := max(300, winW-ws.paneLeft()-ws.rightPanelWidth()-16)
	filter := strings.ToLower(strings.TrimSpace(st.keyFilter.String()))

	// Filtered row indexes (all types except the single string value);
	// indexes (not values) so list editing keeps original positions.
	filteredIdx := make([]int, 0, len(st.rows))
	for i, r := range st.rows {
		if filter == "" || typ == "string" {
			filteredIdx = append(filteredIdx, i)
			continue
		}
		for _, c := range r {
			if strings.Contains(strings.ToLower(database.FormatValue(c)), filter) {
				filteredIdx = append(filteredIdx, i)
				break
			}
		}
	}
	if typ != "string" && typ != "none" {
		frow := elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(8)).FlexShrink(0).
			Px(ui.DefPx(10)).Py(ui.DefPx(6)).BorderB_1().BorderColor(t.Surface1)
		frow = frow.Child(elements.NewDiv().W(ui.Px(240)).FlexShrink(0).Child(ui.RenderInput(ui.InputConfig{
			ID:          "db-key-filter-" + buf.Name,
			State:       &st.keyFilter,
			Theme:       t,
			Placeholder: "Filter values…",
			Focus:       st.keyFilterFocus,
			Update: func(f func(*ui.InputState)) {
				update(func(s *Workspace) {
					if cur := s.dbTabFor(buf); cur != nil {
						f(&cur.keyFilter)
					}
				})
			},
		})))
		countText := fmt.Sprintf("%d values", len(filteredIdx))
		if filter != "" {
			countText += fmt.Sprintf(" (of %d)", len(st.rows))
		}
		frow = frow.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().Child(
			elements.NewText(countText).WithTextColor(t.Dim)))
		col = col.Child(frow)
	}
	if st.keyEdit != nil && st.keyEditEd != nil {
		col = col.Child(renderKVEditOverlay(ws, buf, st, t, update, w, availW))
	}

	if st.textScroll == nil {
		st.textScroll = elements.NewScrollHandle()
	}
	persistScroll(st.textScroll, &st.textTop)
	body := elements.NewDiv().ID(elements.ButtonID("db-key-body-" + buf.Name)).
		Flex().FlexCol().FlexGrow(1).MinH_0().OverflowYScroll().TrackScroll(st.textScroll)

	switch typ {
	case "none":
		body = body.Child(elements.NewDiv().Px(ui.DefPx(10)).Py(ui.DefPx(8)).Child(
			elements.NewText("Key does not exist — it may have expired or been deleted.").WithTextColor(t.Dim)))
	case "string":
		text := ""
		if len(st.rows) > 0 && len(st.rows[0]) > 0 {
			text = database.FormatValue(st.rows[0][0])
		}
		pretty := text
		var v any
		if json.Unmarshal([]byte(text), &v) == nil {
			if b, err := json.MarshalIndent(v, "", "  "); err == nil {
				pretty = string(b)
			}
		}
		body = body.Child(elements.NewDiv().Px(ui.DefPx(10)).Py(ui.DefPx(8)).FlexShrink(1).MinW_0().Child(
			elements.NewText(pretty).WithTextColor(t.Text)))
	case "stream":
		body = renderKVStreamBody(body, ws, buf, st, t, update, w, filteredIdx, availW)
	default:
		body = renderKVRowsBody(body, ws, buf, st, t, update, w, typ, filteredIdx, availW)
	}
	col = col.Child(body)
	return col
}

func kvRowCells(r []database.Value, ncols int) []string {
	cells := make([]string, ncols)
	for i := range cells {
		if i < len(r) {
			cells[i] = database.FormatValue(r[i])
		}
	}
	return cells
}

func kvColWidths(typ string, headers []string, availW float32) []float32 {
	switch typ {
	case "hash":
		return []float32{availW * 0.35, availW * 0.65}
	case "zset":
		return []float32{availW * 0.75, availW * 0.25}
	case "list":
		return []float32{64, max(80, availW-64)}
	}
	if len(headers) == 0 {
		return []float32{availW}
	}
	wd := availW / float32(len(headers))
	out := make([]float32, len(headers))
	for i := range out {
		out[i] = wd
	}
	return out
}

func renderKVRowsBody(body *elements.Div, ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window, typ string, idxs []int, availW float32) *elements.Div {
	headers := make([]string, len(st.columns))
	for i, c := range st.columns {
		headers[i] = c.Name
	}
	if len(headers) == 0 {
		headers = []string{"value"}
	}
	widths := kvColWidths(typ, headers, availW)
	rowEl := func(cells []string, header bool, ix int) gpui.Element {
		r := elements.NewDiv().Flex().ItemsCenter().FlexShrink(0).MinH(ui.Px(26)).
			Px(ui.DefPx(8)).BorderB_1().BorderColor(t.Surface1)
		textCol := t.Text
		if header {
			r = r.BgColor(t.Surface)
			textCol = t.Dim
		} else {
			r = r.ID(elements.ButtonID(fmt.Sprintf("db-key-row-%s-%d", buf.Name, ix))).
				CursorPointer().
				Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) })
			full := strings.Join(cells, "  ")
			r = r.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
				switch typ {
				case "hash":
					openKVEdit(update, buf, &kvEditCtx{kind: "hash", field: cells[0], orig: cells[1], label: fmt.Sprintf("field %q", cells[0])}, cells[1])
				case "list":
					openKVEdit(update, buf, &kvEditCtx{kind: "list", index: ix, orig: cells[1], label: fmt.Sprintf("list element #%d", ix)}, cells[1])
				case "set":
					openKVEdit(update, buf, &kvEditCtx{kind: "set", orig: cells[0], label: "member"}, cells[0])
				case "zset":
					openKVEdit(update, buf, &kvEditCtx{kind: "zset", field: cells[0], score: cells[1], orig: cells[0], label: fmt.Sprintf("member %q", cells[0])}, cells[0])
				default:
					update(func(s *Workspace) {
						if cur := s.dbTabFor(buf); cur != nil {
							cur.viewText = full
							cur.viewOpen = true
						}
					})
				}
				win.Refresh()
			})
		}
		for ci, txt := range cells {
			wd := widths[ci]
			disp := truncateToWidth(txt, max(20, wd-12), ws.CharAdvance)
			r = r.Child(elements.NewDiv().W(ui.Px(wd)).FlexShrink(0).MinW_0().OverflowHidden().WhitespaceNowrap().
				Child(elements.NewText(disp).WithTextColor(textCol)))
		}
		return r
	}
	body = body.Child(rowEl(headers, true, -1))
	if len(idxs) == 0 {
		body = body.Child(elements.NewDiv().Px(ui.DefPx(10)).Py(ui.DefPx(6)).Child(
			elements.NewText("Empty — no values.").WithTextColor(t.Dim)))
		return body
	}
	for _, rIdx := range idxs {
		body = body.Child(rowEl(kvRowCells(st.rows[rIdx], len(headers)), false, rIdx))
	}
	return body
}

func renderKVStreamBody(body *elements.Div, ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window, idxs []int, availW float32) *elements.Div {
	type entry struct {
		id     string
		fields [][2]string
	}
	var entries []entry
	if len(st.columns) >= 3 {
		for _, rIdx := range idxs {
			r := st.rows[rIdx]
			cells := kvRowCells(r, 3)
			if len(entries) == 0 || entries[len(entries)-1].id != cells[0] {
				entries = append(entries, entry{id: cells[0]})
			}
			entries[len(entries)-1].fields = append(entries[len(entries)-1].fields, [2]string{cells[1], cells[2]})
		}
	} else {
		for _, rIdx := range idxs {
			r := st.rows[rIdx]
			entries = append(entries, entry{id: "", fields: [][2]string{{"", database.FormatValue(firstCell(r))}}})
		}
	}
	if len(entries) == 0 {
		body = body.Child(elements.NewDiv().Px(ui.DefPx(10)).Py(ui.DefPx(6)).Child(
			elements.NewText("Empty stream — no entries.").WithTextColor(t.Dim)))
		return body
	}
	fieldW := float32(180)
	valW := max(80, availW-fieldW-24)
	for ei, e := range entries {
		if e.id != "" {
			body = body.Child(elements.NewDiv().FlexShrink(0).Px(ui.DefPx(10)).Pt(ui.DefPx(8)).Pb(ui.DefPx(2)).FontWeight(600).Child(
				elements.NewText(e.id).WithTextColor(t.Accent)))
		}
		for fi, f := range e.fields {
			fv := f[1]
			row := elements.NewDiv().ID(elements.ButtonID(fmt.Sprintf("db-key-stream-%s-%d-%d", buf.Name, ei, fi))).
				Flex().ItemsCenter().FlexShrink(0).MinH(ui.Px(24)).Px(ui.DefPx(10)).
				CursorPointer().
				Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
				OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
					update(func(s *Workspace) {
						if cur := s.dbTabFor(buf); cur != nil {
							cur.viewText = fv
							cur.viewOpen = true
						}
					})
					win.Refresh()
				})
			row = row.Child(elements.NewDiv().W(ui.Px(fieldW)).FlexShrink(0).MinW_0().OverflowHidden().WhitespaceNowrap().Child(
				elements.NewText(truncateToWidth(f[0], fieldW-12, ws.CharAdvance)).WithTextColor(t.Dim)))
			row = row.Child(elements.NewDiv().W(ui.Px(valW)).FlexShrink(0).MinW_0().OverflowHidden().WhitespaceNowrap().Child(
				elements.NewText(truncateToWidth(fv, valW-12, ws.CharAdvance)).WithTextColor(t.Text)))
			body = body.Child(row)
		}
	}
	return body
}

func firstCell(r []database.Value) database.Value {
	if len(r) > 0 {
		return r[0]
	}
	return nil
}

// kvEditCtx describes one in-flight element edit in the key viewer.
type kvEditCtx struct {
	kind  string // hash|list|set|zset
	field string // hash field name / zset member
	index int    // list element index
	score string // zset current score (pre-filled in the score input)
	orig  string // original value/member text (set replacement source)
	label string // overlay heading
}

var kvFormats = []struct{ id, label string }{
	{"auto", "Auto"},
	{"text", "Plain Text"},
	{"json", "JSON"},
	{"yaml", "YAML"},
	{"toml", "TOML"},
	{"xml", "XML"},
}

func kvFormatOf(st *dbTabState) string {
	if st.keyFormat == "" {
		return "auto"
	}
	return st.keyFormat
}

// resolveKVLang maps a format selection to an editor language. Auto
// sniffs JSON/XML from the content, everything else is plain text.
func resolveKVLang(format, text string) string {
	switch format {
	case "text", "json", "yaml", "toml", "xml":
		return format
	}
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		return "json"
	}
	if strings.HasPrefix(t, "<") {
		return "xml"
	}
	return "text"
}

func validateKVFormat(format, text string) error {
	switch resolveKVLang(format, text) {
	case "json":
		var v any
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			return err
		}
	case "yaml":
		var v any
		if err := yaml.Unmarshal([]byte(text), &v); err != nil {
			return err
		}
	}
	return nil
}

func formatKVText(format, text string) (string, error) {
	switch resolveKVLang(format, text) {
	case "json":
		return formatBodyText(text, "application/json")
	case "xml":
		return formatBodyText(text, "application/xml")
	}
	if err := validateKVFormat(format, text); err != nil {
		return "", err
	}
	return text, nil
}

// redisQuoteArg quotes one inline-command argument the way the
// driver's command splitter expects (double quotes, backslash escapes).
func redisQuoteArg(s string) string {
	needsQuote := s == ""
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '"' || r == '\'' || r == '\\' {
			needsQuote = true
			break
		}
	}
	if !needsQuote {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteByte('\\')
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
			b.WriteByte('\\')
		case '\n':
			b.WriteByte('\\')
			b.WriteByte('n')
		case '\t':
			b.WriteByte('\\')
			b.WriteByte('t')
		case '\r':
			b.WriteByte('\\')
			b.WriteByte('r')
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// escapeRedisGlob escapes pattern metacharacters in a literal key prefix.
func escapeRedisGlob(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '*', '?', '[', ']', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// renderKVEditorPane renders an embedded highlighted editor for KV
// values (the shared editor pane, without the API tab's save/send
// wiring — edits apply to the buffer unconditionally).
func renderKVEditorPane(ws *Workspace, pes *bodyEditorState, t ui.Theme, update updateFn, w *gpui.Window, viewportW, viewportH float32, onSave func()) gpui.Element {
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
	clampScroll := func(v float32) float32 {
		m := float32(pes.buf.LineCount()) - 1
		if m < 0 {
			return 0
		}
		if v > m {
			return m
		}
		if v < 0 {
			return 0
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
				s.NoteCaretActivity()
				f(pes.buf)
				scrollIntoView()
			})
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
		OnSave: func() {
			if onSave != nil {
				onSave()
			}
		},
	})
}

// renderKVFormatSelector renders the content-format button row shared
// by the string editor and the element-edit overlay.
func renderKVFormatSelector(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window) gpui.Element {
	row := elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(2)).FlexShrink(0)
	for _, f := range kvFormats {
		idF := f.id
		active := kvFormatOf(st) == idF
		labelCol := t.Dim
		if active {
			labelCol = t.Text
		}
		btn := elements.NewDiv().ID(elements.ButtonID("db-key-format-" + idF + "-" + buf.Name)).Flex().ItemsCenter().FlexShrink(0).
			H(ui.Px(24)).Px(ui.DefPx(8)).Rounded(ui.AbsPx(4)).CursorPointer().WhitespaceNowrap().
			TextSize(ui.AbsPx(11)).
			Child(elements.NewText(f.label).WithTextColor(labelCol))
		if active {
			btn = btn.BgColor(t.Surface2)
		} else {
			btn = btn.Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) })
		}
		btn = btn.OnClick(func(_ gpui.ClickEvent, win *gpui.Window) {
			update(func(s *Workspace) {
				cur := s.dbTabFor(buf)
				if cur == nil {
					return
				}
				cur.keyFormat = idF
				cur.keyErr = ""
				cur.keyEditErr = ""
				if cur.keyEd != nil {
					cur.keyEd.buf.LangOverride = resolveKVLang(idF, cur.keyEd.buf.Text())
				}
				if cur.keyEditEd != nil {
					cur.keyEditEd.buf.LangOverride = resolveKVLang(idF, cur.keyEditEd.buf.Text())
				}
			})
			win.Refresh()
		})
		row = row.Child(btn)
	}
	return row
}

func openKVEdit(update updateFn, buf *editor.Buffer, ctx *kvEditCtx, initial string) {
	update(func(s *Workspace) {
		cur := s.dbTabFor(buf)
		if cur == nil {
			return
		}
		cur.keyEdit = ctx
		cur.keyEditEd = newBodyEditorState("value", initial, resolveKVLang(kvFormatOf(cur), initial))
		cur.keyEditScore.Set(ctx.score)
		cur.keyEditErr = ""
		cur.viewOpen = false
	})
}

func (ws *Workspace) formatKVEditor(buf *editor.Buffer, update updateFn, w *gpui.Window, overlay bool) {
	st := ws.dbTabFor(buf)
	if st == nil {
		return
	}
	pes := st.keyEd
	if overlay {
		pes = st.keyEditEd
	}
	if pes == nil {
		return
	}
	formatted, err := formatKVText(kvFormatOf(st), pes.text())
	update(func(s *Workspace) {
		cur := s.dbTabFor(buf)
		if cur == nil {
			return
		}
		if err != nil {
			cur.keyErr = err.Error()
			cur.keyEditErr = err.Error()
			return
		}
		pes.buf.SelectAll()
		pes.buf.Insert(formatted)
		if overlay {
			cur.keyEditErr = ""
		} else {
			cur.keyErr = ""
		}
	})
	if w != nil {
		w.Refresh()
	}
}

// execKVWrite runs write commands for a key tab (sync when there is no
// dispatch, goroutine otherwise), then reloads the key on success.
func (ws *Workspace) execKVWrite(buf *editor.Buffer, update updateFn, w *gpui.Window, cmds []string, okMsg string) {
	st := ws.dbTabFor(buf)
	if st == nil {
		return
	}
	sess := ws.dbSession(st.profileID)
	if sess == nil {
		ws.db.status = "Not connected"
		return
	}
	run := func(ctx context.Context) error {
		for _, c := range cmds {
			if _, err := sess.Exec(ctx, c); err != nil {
				return err
			}
		}
		return nil
	}
	fail := func(err error) {
		update(func(s *Workspace) {
			if cur := s.dbTabFor(buf); cur != nil {
				cur.keyErr = err.Error()
				cur.keyEditErr = err.Error()
			}
		})
	}
	succeed := func(s *Workspace) {
		if cur := s.dbTabFor(buf); cur != nil {
			cur.keyEdit = nil
			cur.keyEditEd = nil
			cur.keyErr = ""
			cur.keyEditErr = ""
		}
		s.db.status = okMsg
	}
	if ws.dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := run(ctx)
		cancel()
		if err != nil {
			fail(err)
			return
		}
		update(succeed)
		ws.loadDBData(buf, update, w)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := run(ctx)
		cancel()
		ws.dispatch(func() {
			defer func() { _ = recover() }()
			if err != nil {
				fail(err)
			} else {
				update(succeed)
				update(func(s *Workspace) { s.loadDBData(buf, update, w) })
			}
			if w != nil {
				w.Refresh()
			}
		})
	}()
}

func (ws *Workspace) saveKVStringValue(buf *editor.Buffer, update updateFn, w *gpui.Window) {
	st := ws.dbTabFor(buf)
	if st == nil || st.keyEd == nil {
		return
	}
	text := st.keyEd.text()
	if err := validateKVFormat(kvFormatOf(st), text); err != nil {
		msg := "Invalid " + resolveKVLang(kvFormatOf(st), text) + ": " + err.Error()
		update(func(s *Workspace) {
			if cur := s.dbTabFor(buf); cur != nil {
				cur.keyErr = msg
			}
		})
		if w != nil {
			w.Refresh()
		}
		return
	}
	cmd := "SET " + redisQuoteArg(st.object) + " " + redisQuoteArg(text)
	ws.execKVWrite(buf, update, w, []string{cmd}, "Saved value")
}

func (ws *Workspace) saveKVElementEdit(buf *editor.Buffer, update updateFn, w *gpui.Window) {
	st := ws.dbTabFor(buf)
	if st == nil || st.keyEdit == nil || st.keyEditEd == nil {
		return
	}
	ed := st.keyEdit
	val := st.keyEditEd.text()
	setErr := func(msg string) {
		update(func(s *Workspace) {
			if cur := s.dbTabFor(buf); cur != nil {
				cur.keyEditErr = msg
			}
		})
		if w != nil {
			w.Refresh()
		}
	}
	if err := validateKVFormat(kvFormatOf(st), val); err != nil {
		setErr("Invalid " + resolveKVLang(kvFormatOf(st), val) + ": " + err.Error())
		return
	}
	q := redisQuoteArg
	var cmds []string
	switch ed.kind {
	case "hash":
		cmds = []string{"HSET " + q(st.object) + " " + q(ed.field) + " " + q(val)}
	case "list":
		cmds = []string{"LSET " + q(st.object) + " " + strconv.Itoa(ed.index) + " " + q(val)}
	case "set":
		if val == ed.orig {
			return
		}
		cmds = []string{"SREM " + q(st.object) + " " + q(ed.orig), "SADD " + q(st.object) + " " + q(val)}
	case "zset":
		scoreStr := strings.TrimSpace(st.keyEditScore.String())
		if scoreStr == "" {
			scoreStr = ed.score
		}
		f, err := strconv.ParseFloat(scoreStr, 64)
		if err != nil {
			setErr("Invalid score: " + err.Error())
			return
		}
		scoreStr = strconv.FormatFloat(f, 'f', -1, 64)
		if val == ed.field {
			cmds = []string{"ZADD " + q(st.object) + " " + q(scoreStr) + " " + q(val)}
		} else {
			cmds = []string{"ZREM " + q(st.object) + " " + q(ed.field), "ZADD " + q(st.object) + " " + q(scoreStr) + " " + q(val)}
		}
	default:
		return
	}
	ws.execKVWrite(buf, update, w, cmds, "Saved")
}

func renderKVEditOverlay(ws *Workspace, buf *editor.Buffer, st *dbTabState, t ui.Theme, update updateFn, w *gpui.Window, availW float32) gpui.Element {
	ed := st.keyEdit
	col := elements.NewDiv().Flex().FlexCol().FlexShrink(0).BorderB_1().BorderColor(t.Surface1).BgColor(t.Surface)
	head := elements.NewDiv().Flex().ItemsCenter().FlexWrap().Gap(ui.DefPx(8)).FlexShrink(0).Px(ui.DefPx(10)).Py(ui.DefPx(6))
	head = head.Child(elements.NewDiv().FlexShrink(0).WhitespaceNowrap().FontWeight(600).Child(
		elements.NewText("Edit " + ed.label).WithTextColor(t.Text)))
	head = head.Child(renderKVFormatSelector(ws, buf, st, t, update, w))
	if lang := resolveKVLang(kvFormatOf(st), st.keyEditEd.text()); lang == "json" || lang == "xml" {
		head = head.Child(ui.Button("db-key-edit-formatbtn-"+buf.Name, "Format", t, false, func(win *gpui.Window) {
			ws.formatKVEditor(buf, update, win, true)
		}))
	}
	head = head.Child(elements.NewDiv().FlexGrow(1).MinW_0())
	head = head.Child(ui.Button("db-key-edit-save-"+buf.Name, "Save", t, true, func(win *gpui.Window) {
		ws.saveKVElementEdit(buf, update, win)
	}))
	head = head.Child(ui.Button("db-key-edit-cancel-"+buf.Name, "Cancel", t, false, func(win *gpui.Window) {
		update(func(s *Workspace) {
			if cur := s.dbTabFor(buf); cur != nil {
				cur.keyEdit = nil
				cur.keyEditEd = nil
				cur.keyEditErr = ""
			}
		})
		win.Refresh()
	}))
	col = col.Child(head)
	if ed.kind == "zset" {
		srow := elements.NewDiv().Flex().ItemsCenter().Gap(ui.DefPx(8)).FlexShrink(0).Px(ui.DefPx(10)).Pb(ui.DefPx(6))
		srow = srow.Child(elements.NewDiv().FlexShrink(0).Child(elements.NewText("Score").WithTextColor(t.Dim)))
		srow = srow.Child(elements.NewDiv().W(ui.Px(140)).FlexShrink(0).Child(ui.RenderInput(ui.InputConfig{
			ID:    "db-key-edit-score-" + buf.Name,
			State: &st.keyEditScore,
			Theme: t,
			Focus: st.keyScoreFocus,
			Update: func(f func(*ui.InputState)) {
				update(func(s *Workspace) {
					if cur := s.dbTabFor(buf); cur != nil {
						f(&cur.keyEditScore)
					}
				})
			},
		})))
		col = col.Child(srow)
	}
	if st.keyEditErr != "" {
		col = col.Child(elements.NewDiv().Px(ui.DefPx(10)).Pb(ui.DefPx(6)).Child(
			elements.NewText(st.keyEditErr).WithTextColor(t.Red)))
	}
	col = col.Child(elements.NewDiv().FlexShrink(0).Child(
		renderKVEditorPane(ws, st.keyEditEd, t, update, w, availW, 150, func() {
			ws.saveKVElementEdit(buf, update, w)
		})))
	return col
}

// deleteKVKeys deletes keys (DEL in batches of 100), closes any open
// key tabs for them, and reloads the schema tree.
func (ws *Workspace) deleteKVKeys(p database.Profile, schema string, keys []string, update updateFn, w *gpui.Window) {
	if len(keys) == 0 {
		return
	}
	sess := ws.dbSession(p.ID)
	if sess == nil {
		ws.db.status = "Not connected"
		return
	}
	var cmds []string
	for i := 0; i < len(keys); i += 100 {
		end := min(i+100, len(keys))
		parts := []string{"DEL"}
		for _, k := range keys[i:end] {
			parts = append(parts, redisQuoteArg(k))
		}
		cmds = append(cmds, strings.Join(parts, " "))
	}
	run := func(ctx context.Context) error {
		for _, c := range cmds {
			if _, err := sess.Exec(ctx, c); err != nil {
				return err
		}
		}
		return nil
	}
	fail := func(err error) {
		update(func(s *Workspace) { s.db.status = "Delete failed: " + err.Error() })
	}
	if ws.dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := run(ctx)
		cancel()
		if err != nil {
			fail(err)
			return
		}
		update(func(s *Workspace) { s.afterKVDelete(p, schema, keys, update, w) })
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := run(ctx)
		cancel()
		ws.dispatch(func() {
			defer func() { _ = recover() }()
			if err != nil {
				fail(err)
			} else {
				update(func(s *Workspace) { s.afterKVDelete(p, schema, keys, update, w) })
			}
			if w != nil {
				w.Refresh()
			}
		})
	}()
}

// deleteKVGroup deletes the key named exactly prefix (when present)
// plus every key under prefix + ":" (SCAN pattern match), mirroring
// "delete this folder" in the keyspace tree.
func (ws *Workspace) deleteKVGroup(p database.Profile, schema, prefix string, update updateFn, w *gpui.Window) {
	sess := ws.dbSession(p.ID)
	if sess == nil {
		ws.db.status = "Not connected"
		return
	}
	run := func(ctx context.Context) ([]string, error) {
		keys := []string{prefix}
		pattern := redisQuoteArg(escapeRedisGlob(prefix) + kvKeySeparator + "*")
		cursor := "0"
		for {
			res, err := sess.Query(ctx, "SCAN "+cursor+" MATCH "+pattern+" COUNT 200", 1000)
			if err != nil {
				return nil, err
			}
			if len(res.Rows) == 0 {
				break
			}
			next := database.FormatValue(res.Rows[0][0])
			for _, r := range res.Rows[1:] {
				if len(r) > 0 {
					keys = append(keys, database.FormatValue(r[0]))
				}
			}
			if next == "0" || next == "" {
				break
			}
			cursor = next
		}
		return keys, nil
	}
	finish := func(keys []string, err error) {
		if err != nil {
			update(func(s *Workspace) { s.db.status = "Delete failed: " + err.Error() })
			if w != nil {
				w.Refresh()
			}
			return
		}
		ws.deleteKVKeys(p, schema, keys, update, w)
	}
	if ws.dispatch == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		keys, err := run(ctx)
		cancel()
		finish(keys, err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		keys, err := run(ctx)
		cancel()
		ws.dispatch(func() {
			defer func() { _ = recover() }()
			finish(keys, err)
		})
	}()
}

func (ws *Workspace) afterKVDelete(p database.Profile, schema string, keys []string, update updateFn, w *gpui.Window) {
	deleted := make(map[string]bool, len(keys))
	for _, k := range keys {
		deleted[k] = true
	}
	for i := len(ws.Buffers) - 1; i >= 0; i-- {
		st := ws.dbTabs[ws.Buffers[i]]
		if st != nil && st.mode == "key" && st.profileID == p.ID && st.schema == schema && deleted[st.object] {
			ws.closeBufferAt(i)
		}
	}
	delete(ws.db.schemaCache, p.ID+"|"+schema)
	ws.db.status = fmt.Sprintf("Deleted %d key(s)", len(keys))
	ws.loadDBSchemaAsync(p.ID, schema, update, w)
}
