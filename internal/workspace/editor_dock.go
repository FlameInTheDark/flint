package workspace

import (
	"fmt"
	"math"
	"time"

	"github.com/FlameInTheDark/go-gpui-kit/component"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/style"

	"github.com/FlameInTheDark/flint/internal/debugger"
	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/ui"
)

// ---------------------------------------------------------------------------
// Editor dock: every open buffer is a panel in a go-gpui-kit DockArea
// center tree. The kit supplies the tab bars, tab dragging, split/merge
// drops, pane splitters and group zoom; Flint keeps owning the buffers:
// ws.Buffers/Active remain the source of truth for activation (status
// bar, find, language), and the dock tree only decides where each tab
// lives and which panels are visible side by side.
//
// Sync model (syncEditorDock, once per Render before the dock element is
// built):
//   - buffers without a panel get one and join the first tab group;
//   - panels whose buffer closed (by any path: Ctrl+W, context menus,
//     tree delete, ...) leave the tree;
//   - every panel's Content/Title/Icon/OnActivate closure is refreshed
//     with the current frame's locals, because DockPanel.Content is
//     called by the kit during layout, not by Render;
//   - the active buffer is made the displayed tab of its group, so
//     programmatic activation (OpenFile, goto-definition, problems)
//     moves the dock too.
//
// Reverse direction: the kit calls OnActivate when a panel becomes the
// displayed one (tab click, drop into a new split, programmatic
// SetActive). That sets ws.Active directly — it runs during the dock's
// RequestLayout on the UI thread, the same direct-mutation pattern
// Render itself uses — and focuses the editor. Closing a tab with the
// kit's close button lands in OnPanelRemoved, which closes the buffer
// through the normal update path.
//
// Left/right/bottom tool windows (project tree, terminal, DB panel)
// intentionally stay OUTSIDE this dock for now; only the editor center
// is docked, so the existing panel sizing/persistence is untouched.
// ---------------------------------------------------------------------------

// editorFrame bundles the per-Render locals panel content needs. Panels
// are re-registered with a fresh frame every Render (see syncEditorDock),
// so captures never outlive the frame they were built in.
type editorFrame struct {
	theme       ui.Theme
	update      updateFn
	winW, winH  float32
	openContext func([]ui.MenuItem, geometry.Point[geometry.Pixels])
	debugSnap   debugger.Snapshot
}

// bufferIndex returns the index of b in Buffers, or -1.
func (ws *Workspace) bufferIndex(b *editor.Buffer) int {
	for i, x := range ws.Buffers {
		if x == b {
			return i
		}
	}
	return -1
}

// activateBufferAt makes Buffers[idx] the active buffer with the same
// side effects as a tab click (language overlays dropped). fromPane marks
// activation by clicking inside the pane: lastActiveBuf is pre-set so
// Render's focus-on-activation edge does not steal focus back (e.g. to
// the API URL field when the user clicked the body editor).
func (ws *Workspace) activateBufferAt(idx int, fromPane bool) {
	if idx < 0 || idx >= len(ws.Buffers) {
		return
	}
	if ws.Active != idx {
		ws.completion = nil
		ws.documentation = nil
		ws.languageRequest++
		ws.Active = idx
	}
	if fromPane {
		ws.lastActiveBuf = ws.Buf()
	}
	// Remember the interacted group for newly opened files.
	ws.editorLastBuf = ws.Buffers[idx]
	if ws.editorDock != nil {
		ws.editorLastFocusSeen = ws.editorDock.FocusedNode()
		if tree := ws.editorDock.Center(); tree != nil {
			if id, ok := ws.editorPanels[ws.Buffers[idx]]; ok {
				if node := tree.FindPanelNode(id); node != nil {
					ws.editorLastGroup = node.ID
				}
			}
		}
	}
}

// editorFocusFor returns the focus handle a buffer's main pane should
// track: the shared FocusEditor for the active buffer (so every existing
// "focus the editor" path — tab clicks, tests, menus — lands in the
// visible pane), and a per-buffer handle for inactive split panes, so
// only the clicked pane receives keys.
func (ws *Workspace) editorFocusFor(b *editor.Buffer) gpui.FocusHandle {
	if b != nil && b == ws.Buf() && ws.FocusEditor.IsValid() {
		return ws.FocusEditor
	}
	if ws.editorFocus == nil {
		ws.editorFocus = map[*editor.Buffer]gpui.FocusHandle{}
	}
	if h, ok := ws.editorFocus[b]; ok {
		return h
	}
	h := gpui.NewFocusHandle()
	ws.editorFocus[b] = h
	return h
}

// ensureEditorDock creates the editor DockArea on first use. The
// OnPanelRemoved captured update is the creating frame's; the window
// handle and app behind it are stable for the window's lifetime.
func (ws *Workspace) ensureEditorDock(update updateFn) *component.DockArea {
	if ws.editorDock != nil {
		return ws.editorDock
	}
	dock := component.NewDockArea()
	// No side/bottom docks in the editor area: hide the kit's dock
	// toggle affordances entirely.
	dock.SetToggleButtonVisible(false)
	// Editors close the last tab into the empty state: show its close button.
	dock.SetCloseLoneTab(true)
	dock.OnPanelRemoved(func(panel component.PanelID, w *gpui.Window) {
		ws.onEditorPanelRemoved(panel, update)
	})
	ws.editorDock = dock
	return dock
}

// onEditorPanelRemoved closes the buffer behind a dock panel the kit
// removed (tab close button, dock Ctrl+W). The panel is already out of
// the tree and registry; syncEditorDock drops the stale map entries on
// the next Render.
func (ws *Workspace) onEditorPanelRemoved(panel component.PanelID, update updateFn) {
	var buf *editor.Buffer
	for b, id := range ws.editorPanels {
		if id == panel {
			buf = b
			break
		}
	}
	if buf == nil {
		return
	}
	update(func(s *Workspace) {
		if i := s.bufferIndex(buf); i >= 0 {
			s.closeBufferAt(i)
		}
	})
}

// editorPanelName is the persisted, unique panel name (the kit matches
// panels by name on Load; the numeric payload id is session-only).
func (ws *Workspace) editorPanelName(b *editor.Buffer) string {
	if ws.editorPanelNames == nil {
		ws.editorPanelNames = map[*editor.Buffer]string{}
	}
	if n, ok := ws.editorPanelNames[b]; ok {
		return n
	}
	base := ""
	if b.Path != "" {
		base = "file:" + b.Path
	} else {
		base = fmt.Sprintf("buf:%d:%s", int(b.Kind), b.Name)
	}
	name := base
	for i := 2; ; i++ {
		taken := false
		for other, n := range ws.editorPanelNames {
			if other != b && n == name {
				taken = true
				break
			}
		}
		if !taken {
			break
		}
		name = fmt.Sprintf("%s#%d", base, i)
	}
	ws.editorPanelNames[b] = name
	return name
}

func editorPanelTitle(b *editor.Buffer) string {
	if b.Dirty {
		return b.Name + " ●"
	}
	return b.Name
}

func editorPanelIcon(b *editor.Buffer) string {
	switch b.Kind {
	case editor.KindSQLConsole, editor.KindDBExplorer:
		return "database"
	case editor.KindDBData:
		return "table"
	case editor.KindAPIRequest, editor.KindAPIExplorer:
		return "globe"
	case editor.KindText:
		switch editor.Language(b.Name) {
		case "markdown":
			return "file-text"
		case "json":
			return "braces"
		default:
			return "code"
		}
	default:
		return "file"
	}
}

// activateDockPanel is the kit OnActivate hook: a panel that becomes
// displayed (tab click, split drop, programmatic SetActive) becomes the
// workspace's active buffer and takes keyboard focus.
func (ws *Workspace) activateDockPanel(b *editor.Buffer, w *gpui.Window) {
	idx := ws.bufferIndex(b)
	if idx < 0 {
		return
	}
	// Surfacing side effect: when the displayed panel is dragged out
	// of a group into a split, the group-mate behind it becomes
	// displayed and the kit activates it — but the dragged panel (the
	// current active, still displayed in its new group) must keep
	// activation and focus. Only adopt b when the current active is
	// no longer displayed anywhere, or b lives outside the focused
	// (source) group (a drop into a new group).
	if cur := ws.Buf(); cur != nil && cur != b && ws.editorDock != nil {
		if tree := ws.editorDock.Center(); tree != nil {
			if id, ok := ws.editorPanels[cur]; ok {
				if node, ix := tree.FindPanelIndex(id); node != nil && node.ActiveIx == ix {
					if bID, ok := ws.editorPanels[b]; ok {
						if bNode := tree.FindPanelNode(bID); bNode != nil && ws.editorDock.FocusedNode() == bNode.ID {
							return
						}
					}
				}
			}
		}
	}
	ws.activateBufferAt(idx, false)
	ws.editorSyncedActive = b
	if w == nil {
		return
	}
	// First layout only: never steal focus from a non-editor handle
	// the host focused before the first frame (terminal, modals,
	// inputs); the dock's own default focus or no focus may be taken.
	if ws.editorDockSyncs <= 1 {
		switch w.Focused() {
		case ws.FocusTerminal, ws.FocusPopup, ws.FocusModal, ws.FocusFind, ws.FocusLangMenu, ws.FocusCommand, ws.FocusGoInput, ws.FocusFileSearch:
			return
		}
	}
	if b.Kind == editor.KindAPIRequest {
		if st := ws.apiTabFor(b); st != nil && st.urlFocus.IsValid() {
			w.Focus(st.urlFocus)
			return
		}
	}
	if ws.FocusEditor.IsValid() {
		w.Focus(ws.FocusEditor)
	}
}

// syncEditorDock reconciles the dock with ws.Buffers and refreshes every
// panel's frame-bound closures. Called once per Render with the current
// frame; the dock element itself is laid out later by the window walk.
func (ws *Workspace) syncEditorDock(fr editorFrame) {
	dock := ws.ensureEditorDock(fr.update)
	ws.editorDockSyncs++
	// Empty-area clicks only move the kit's FocusedNode (no buffer
	// activation); adopt a changed one as the last interacted group.
	if fn := dock.FocusedNode(); fn != 0 && fn != ws.editorLastFocusSeen {
		ws.editorLastFocusSeen = fn
		ws.editorLastGroup = fn
	}
	if ws.editorPanels == nil {
		ws.editorPanels = map[*editor.Buffer]component.PanelID{}
	}
	present := make(map[*editor.Buffer]bool, len(ws.Buffers))
	for _, b := range ws.Buffers {
		present[b] = true
	}
	// Panels whose buffers closed leave the tree. RemovePanel on the
	// tree directly (not dock.ClosePanel) so OnPanelRemoved does not
	// fire for closes Flint initiated itself.
	for b, id := range ws.editorPanels {
		if present[b] {
			continue
		}
		if tree := dock.Center(); tree != nil {
			tree.RemovePanel(id)
		}
		dock.UnregisterPanel(id)
		delete(ws.editorPanels, b)
		delete(ws.editorPanelNames, b)
		delete(ws.editorFocus, b)
	}
	for _, b := range ws.Buffers {
		buf := b
		id, ok := ws.editorPanels[buf]
		var p *component.DockPanel
		if ok {
			p = dock.Panel(id)
		}
		if p == nil {
			if ok {
				delete(ws.editorPanels, buf)
			}
			p = &component.DockPanel{Name: ws.editorPanelName(buf), Closable: true}
			id = dock.RegisterPanel(p)
			ws.editorPanels[buf] = id
			ws.insertEditorPanel(dock, id)
		}
		p.Title = editorPanelTitle(buf)
		p.Icon = editorPanelIcon(buf)
		p.Closable = true
		p.OnDeactivate = nil
		p.OnActivate = func(win *gpui.Window) { ws.activateDockPanel(buf, win) }
		p.Content = func(win *gpui.Window) gpui.Element {
			return ws.renderEditorBuffer(buf, win, fr)
		}
	}
	ws.rescaleEditorSplits()
	// Workspace-driven activation: show the active buffer in its group,
	// but only when the workspace side actually changed it since the
	// last sync — the kit side changes the tree first on tab clicks
	// and adopts it via OnActivate during layout (Render runs before
	// layout, so pushing unconditionally would revert those clicks).
	if b := ws.Buf(); b != nil && b != ws.editorSyncedActive {
		ws.editorSyncedActive = b
		if id, ok := ws.editorPanels[b]; ok {
			if tree := dock.Center(); tree != nil {
				if node, ix := tree.FindPanelIndex(id); node != nil && node.ActiveIx != ix {
					tree.SetActive(node.ID, ix)
				}
			}
		}
	}
}

// insertEditorPanel places a freshly registered panel in the last
// interacted tab group (pane click, tab click, drop, or empty-area
// click — tracked via editorLastGroup), falling back to the first
// group. New files must open where the user is working.
func (ws *Workspace) insertEditorPanel(dock *component.DockArea, id component.PanelID) {
	tree := dock.Center()
	if tree != nil {
		insertInto := func(nodeID component.NodeID) bool {
			node := tree.FindNode(nodeID)
			if node == nil || node.Kind != component.PaneTabs {
				return false
			}
			tree.InsertPanel(id, component.TabsTarget(nodeID, -1, true))
			return true
		}
		if ws.editorLastGroup != 0 && insertInto(ws.editorLastGroup) {
			return
		}
		if ws.editorLastBuf != nil {
			if pid, ok := ws.editorPanels[ws.editorLastBuf]; ok {
				if node := tree.FindPanelNode(pid); node != nil && insertInto(node.ID) {
					return
				}
			}
		}
		if fn := dock.FocusedNode(); fn != 0 && insertInto(fn) {
			return
		}
	}
	dock.AddPanelToCenter(id, nil)
}


// rescaleEditorSplits rewrites every split's slot sizes as pixels
// proportional to its container. The kit renders positive sizes as
// fixed pixels, and its measured-size adoption turns flex slots into
// pixels after the first layout; without rescaling, closing a group
// leaves the survivor at its old pixel width (half the window). Ratios
// are preserved, so splitter drags and window resizes stay smooth.
func (ws *Workspace) rescaleEditorSplits() {
	if ws.editorDock == nil {
		return
	}
	tree := ws.editorDock.Center()
	if tree == nil || tree.Root == nil {
		return
	}
	totalW := ws.paneWidth()
	totalH := ws.paneHeight()
	if ws.editorUtilityRowVisible() {
		totalH += ui.TabBarHeight
	}
	if ws.Find != nil {
		totalH += ui.FindBarHeight
	}
	var walk func(n *component.PaneNode, aw, ah float32)
	walk = func(n *component.PaneNode, aw, ah float32) {
		if n == nil || n.Kind != component.PaneSplit || len(n.Children) == 0 {
			return
		}
		horizontal := n.Axis == component.Horizontal
		alloc := aw
		if !horizontal {
			alloc = ah
		}
		if alloc <= 0 {
			return
		}
		weights := make([]float32, len(n.Children))
		var posSum float32
		posCount := 0
		for _, s := range n.Sizes {
			if s > 0 {
				posSum += s
				posCount++
			}
		}
		flexW := float32(1)
		if posCount > 0 {
			flexW = posSum / float32(posCount)
		}
		total := float32(0)
		for i := range n.Children {
			wgt := flexW
			if i < len(n.Sizes) && n.Sizes[i] > 0 {
				wgt = n.Sizes[i]
			}
			weights[i] = wgt
			total += wgt
		}
		if total <= 0 {
			return
		}
		sizes := make([]float32, len(n.Children))
		for i, child := range n.Children {
			frac := weights[i] / total
			sizes[i] = alloc * frac
			cw, ch := aw, ah
			if horizontal {
				cw = alloc * frac
			} else {
				ch = alloc * frac
			}
			walk(child, cw, ch)
		}
		tree.SetSizes(n.ID, sizes)
	}
	walk(tree.Root, totalW, totalH)
}

// editorUtilityRowVisible reports whether the slim row above the dock is
// shown (transient status error only; the markdown preview toggle
// floats over the pane instead). paneHeight mirrors
// this so the visible-line math matches the real layout.
// (The last-tab close affordance is structural: syncEditorDock keeps
// a hidden dummy sibling group while one buffer is open so the kit
// renders the tab's own close button — see editorDummy.)

func (ws *Workspace) editorUtilityRowVisible() bool {
	if ws.StatusError != "" {
		return true
	}
	return false
}

// editorDockFractions returns the fraction of the editor area the
// buffer's tab group occupies (1x1 when unsplit).
func (ws *Workspace) editorDockFractions(buf *editor.Buffer) (float32, float32) {
	dock := ws.editorDock
	if dock == nil {
		return 1, 1
	}
	tree := dock.Center()
	if tree == nil || tree.Root == nil {
		return 1, 1
	}
	id, ok := ws.editorPanels[buf]
	if !ok {
		return 1, 1
	}
	groups := 0
	var count func(n *component.PaneNode)
	count = func(n *component.PaneNode) {
		if n == nil {
			return
		}
		if n.Kind == component.PaneTabs {
			groups++
		}
		for _, c := range n.Children {
			count(c)
		}
	}
	count(tree.Root)
	if groups <= 1 {
		return 1, 1
	}
	var walk func(n *component.PaneNode, wf, hf float32) (float32, float32, bool)
	walk = func(n *component.PaneNode, wf, hf float32) (float32, float32, bool) {
		if n == nil {
			return wf, hf, false
		}
		if n.Kind == component.PaneTabs {
			for _, p := range n.Panels {
				if p == id {
					return wf, hf, true
				}
			}
			return wf, hf, false
		}
		weights := make([]float32, len(n.Children))
		var posSum float32
		posCount := 0
		for _, s := range n.Sizes {
			if s > 0 {
				posSum += s
				posCount++
			}
		}
		posMean := float32(1)
		if posCount > 0 {
			posMean = posSum / float32(posCount)
		}
		total := float32(0)
		for i := range n.Children {
			wgt := posMean
			if i < len(n.Sizes) && n.Sizes[i] > 0 {
				wgt = n.Sizes[i]
			}
			weights[i] = wgt
			total += wgt
		}
		if total <= 0 {
			total = 1
		}
		for i, c := range n.Children {
			cw, ch := wf, hf
			if n.Axis == component.Horizontal {
				cw = wf * weights[i] / total
			} else {
				ch = hf * weights[i] / total
			}
			if ow, oh, found := walk(c, cw, ch); found {
				return ow, oh, true
			}
		}
		return wf, hf, false
	}
	if ow, oh, found := walk(tree.Root, 1, 1); found {
		return ow, oh
	}
	return 1, 1
}

// editorViewport estimates one pane's pixel size inside its dock group:
// the full editor metrics when unsplit (exact historical behavior), the
// group's fraction of them when split.
func (ws *Workspace) editorViewport(buf *editor.Buffer) (float32, float32) {
	wf, hf := ws.editorDockFractions(buf)
	if wf >= 1 && hf >= 1 {
		return ws.paneWidth(), ws.paneHeight()
	}
	vpW := ws.paneWidth() * wf
	vpH := (ws.paneHeight()+ui.TabBarHeight)*hf - 36 // dock tab bar
	if vpW < 120 {
		vpW = 120
	}
	if vpH < 40 {
		vpH = 40
	}
	return vpW, vpH
}

// ---------------------------------------------------------------------------
// Per-buffer scroll state for split panes. The active-buffer helpers in
// workspace.go (scroll/setScroll/...) keep their exact behavior; these
// indexed variants power panes that are visible but not active.
// ---------------------------------------------------------------------------

func (ws *Workspace) scrollAt(i int) int {
	ws.ensureScrollArrays()
	if i >= 0 && i < len(ws.scrolls) {
		return int(math.Round(float64(ws.scrolls[i])))
	}
	return 0
}

func (ws *Workspace) scrollFAt(i int) float32 {
	ws.ensureScrollArrays()
	if i >= 0 && i < len(ws.scrollAnimRuns) && ws.scrollAnimRuns[i] && i < len(ws.scrollAnims) {
		return ws.scrollAnims[i]
	}
	if i >= 0 && i < len(ws.scrolls) {
		return ws.scrolls[i]
	}
	return 0
}

func (ws *Workspace) scrollXAt(i int) float32 {
	if i >= 0 && i < len(ws.scrollXs) {
		return ws.scrollXs[i]
	}
	return 0
}

func (ws *Workspace) maxScrollRowsFor(b *editor.Buffer, vpH float32) int {
	if b == nil {
		return 0
	}
	visible := editor.Metrics{LineHeight: ws.LineHeight}.VisibleLines(vpH)
	max := b.LineCount() - visible
	if max < 0 {
		max = 0
	}
	return max
}

func (ws *Workspace) maxScrollRowsFFor(b *editor.Buffer, vpH float32) float32 {
	if b == nil {
		return 0
	}
	visible := editor.Metrics{LineHeight: ws.LineHeight}.VisibleLines(vpH)
	return editor.MaxScrollF(b.LineCount(), visible, vpH, ws.LineHeight)
}

func (ws *Workspace) setScrollAt(i, v int, vpH float32) {
	ws.ensureScrollArrays()
	if i < 0 || i >= len(ws.Buffers) {
		return
	}
	max := ws.maxScrollRowsFor(ws.Buffers[i], vpH)
	if v < 0 {
		v = 0
	}
	if v > max {
		v = max
	}
	ws.scrolls[i] = float32(v)
	ws.scrollAnims[i] = float32(v)
	ws.scrollAnimRuns[i] = false
}

func (ws *Workspace) addScrollDeltaAt(i int, df float32, vpH float32) {
	ws.ensureScrollArrays()
	if i < 0 || i >= len(ws.Buffers) {
		return
	}
	maxF := ws.maxScrollRowsFFor(ws.Buffers[i], vpH)
	prev := ws.scrollFAt(i)
	target := ws.scrolls[i] + df
	if target < 0 {
		target = 0
	}
	if target > maxF {
		target = maxF
	}
	ws.scrolls[i] = target
	if !ws.scrollAnimRuns[i] {
		ws.scrollAnims[i] = prev
		ws.scrollAnimRuns[i] = true
		ws.lastScrollFrame = time.Now()
	}
}

func (ws *Workspace) codeViewportWidthFor(b *editor.Buffer, vpW float32) float32 {
	return editor.CodeViewportWidth(vpW, b.LineCount(), ws.CharAdvance, ws.ShowLineNumbers, ws.Cfg.Editor.ShowMinimap, editor.Foldable(b.LanguageOf()))
}

func (ws *Workspace) maxScrollXFor(b *editor.Buffer, vpW float32) float32 {
	if b == nil {
		return 0
	}
	_, width := ws.codeShaper.CaretMetrics(b, ws.Theme())
	return max(0, editor.CodeContentWidth(b, ws.CharAdvance, width)-ws.codeViewportWidthFor(b, vpW))
}

func (ws *Workspace) addScrollXAt(i int, delta float32, vpW float32) {
	if i < 0 || i >= len(ws.Buffers) {
		return
	}
	for len(ws.scrollXs) < len(ws.Buffers) {
		ws.scrollXs = append(ws.scrollXs, 0)
	}
	v := ws.scrollXAt(i) + delta
	if v < 0 {
		v = 0
	}
	if m := ws.maxScrollXFor(ws.Buffers[i], vpW); v > m {
		v = m
	}
	ws.scrollXs[i] = v
}

func (ws *Workspace) scrollCaretIntoViewXAt(i int, vpW float32) {
	if i < 0 || i >= len(ws.Buffers) {
		return
	}
	b := ws.Buffers[i]
	for len(ws.scrollXs) < len(ws.Buffers) {
		ws.scrollXs = append(ws.scrollXs, 0)
	}
	caretX, width := ws.codeShaper.CaretMetrics(b, ws.Theme())
	code := ws.codeViewportWidthFor(b, vpW)
	scroll := ws.scrollXAt(i)
	if caretX < scroll {
		scroll = caretX
	}
	if caretX > scroll+code-8 {
		scroll = caretX - code + 8
	}
	limit := max(0, editor.CodeContentWidth(b, ws.CharAdvance, width)-code)
	ws.scrollXs[i] = clampF(scroll, 0, limit)
}

func (ws *Workspace) setImgZoomAt(i int, z float32) {
	ws.growImgArrays()
	if i >= 0 && i < len(ws.imgZooms) {
		ws.imgZooms[i] = z
	}
}

func (ws *Workspace) setImgPanAt(i int, x, y float32) {
	ws.growImgArrays()
	if i >= 0 && i < len(ws.imgPans) {
		ws.imgPans[i] = [2]float32{x, y}
	}
}

func (ws *Workspace) setImgFitAt(i int, f bool) {
	ws.growImgArrays()
	if i >= 0 && i < len(ws.imgFits) {
		ws.imgFits[i] = f
	}
}

func (ws *Workspace) toggleImgFitAt(i int) {
	ws.setImgFitAt(i, !ws.imgFit(i))
	if ws.imgFit(i) {
		ws.setImgPanAt(i, 0, 0)
	} else if z := ws.imgZoom(i); z == 0 {
		ws.setImgZoomAt(i, 1)
	}
}

// renderEditorBuffer builds one buffer's pane content (the former
// single-active-buffer editor area, parameterized by buffer). The
// wrapper activates the buffer on any press inside it and stops the
// gesture from reaching the kit group's own mouse-down focus handler
// (which would steal keyboard focus from the pane to the dock area):
// the no-op OnClick makes the div's press listener stop propagation
// after our handler, and OnRightDown guards the context-menu focus.
func (ws *Workspace) renderEditorBuffer(buf *editor.Buffer, w *gpui.Window, fr editorFrame) gpui.Element {
	t := fr.theme
	update := fr.update
	winW, winH := fr.winW, fr.winH
	idx := ws.bufferIndex(buf)
	active := idx >= 0 && idx == ws.Active
	focusH := ws.editorFocusFor(buf)
	vpW, vpH := ws.editorViewport(buf)

	area := elements.NewDiv().Flex().FlexBasis(ui.Px(0)).FlexGrow(1).FlexShrink(1).
		OverflowHidden().BgColor(t.EditorBg)
	if state := ws.markdownPreview[buf]; state != nil && state.enabled && buf.Kind == editor.KindText && editor.Language(buf.Name) == "markdown" {
		if state.view == nil {
			state.view = newMarkdownView(buf.Text())
			state.revision = buf.Revision
			w.OnNextFrame(func(nw *gpui.Window) { nw.Refresh() })
		} else if state.revision != buf.Revision {
			state.view.setSource(buf.Text())
			state.revision = buf.Revision
		}
		state.view.measureCode = func(s string) float32 { return measureTextWidth(w, s, true) }
		previewW := max(float32(1), vpW)
		documentW := max(float32(1), min(float32(900), previewW-72))
		content := elements.NewDiv().Flex().FlexCol().ItemsCenter().W(ui.Px(previewW)).MinW_0().Py(ui.DefPx(24)).Child(renderMarkdownBlocks(state.view.root, state.view.source, t, true, buf.Path, markdownLinkHandler(ws, buf.Path, update, w), documentW, state.view))
		area = area.Child(markdownScroll(state.view, content, t, "markdown-preview-"+buf.Name, focusH, func() { update(func(s *Workspace) { s.saveBuffer(buf) }) }))
	} else if buf.Kind == editor.KindAPIExplorer {
		area = area.Child(renderAPIExplorerTab(ws, t, update, w, fr.openContext))
	} else if buf.Kind == editor.KindSQLConsole {
		if st := ws.dbTabFor(buf); st != nil {
			area = area.Child(renderDBConsoleTab(ws, buf, st, t, update, w, winW))
		}
	} else if buf.Kind == editor.KindDBData {
		if st := ws.dbTabFor(buf); st != nil {
			if st.mode == "ddl" {
				area = area.Child(renderDBDDLTab(ws, buf, st, t, update, w))
			} else {
				area = area.Child(renderDBDataTab(ws, buf, st, t, update, w, winW, winH, fr.openContext))
			}
		}
	} else if buf.Kind == editor.KindAPIRequest {
		if st := ws.apiTabFor(buf); st != nil {
			area = area.Child(renderAPIRequestTab(ws, buf, st, t, update, w, winW, winH, fr.openContext))
		}
	} else {
		switch buf.Kind {
		case editor.KindDiff:
			area = area.Child(renderGitDiff(ws, buf, t, update))
		case editor.KindHex:
			// Binary files open as a read-only hex dump (opening big
			// binaries as text was the app-killer).
			area = area.Child(editor.RenderHexPane(editor.HexConfig{
				Buf:         buf,
				Theme:       t,
				CharAdvance: ws.CharAdvance,
				LineHeight:  ws.LineHeight,
				Scroll:      ws.scrollAt(idx),
				ScrollF:     ws.scrollFAt(idx),
				ViewportH:   vpH,
				ViewportW:   vpW,
				FontSizePx:  float32(ws.Cfg.Editor.FontSize),
				Focus:       focusH,
				OnWheelScroll: func(deltaF float32) {
					update(func(state *Workspace) { state.addScrollDeltaAt(state.bufferIndex(buf), deltaF, vpH) })
				},
				OnScroll: func(delta int) {
					update(func(state *Workspace) {
						i := state.bufferIndex(buf)
						state.setScrollAt(i, state.scrollAt(i)+delta, vpH)
					})
				},
			}))
		case editor.KindImage:
			// Supported images open in the zoomable/pannable viewer.
			area = area.Child(editor.RenderImagePane(editor.ImageConfig{
				Buf:       buf,
				Theme:     t,
				ViewportW: vpW,
				ViewportH: vpH,
				Zoom:      ws.imgZoom(idx),
				PanX:      ws.imgPan(idx)[0],
				PanY:      ws.imgPan(idx)[1],
				Fit:       ws.imgFit(idx),
				Focus:     focusH,
				OnZoomAt: func(zoom, panX, panY float32) {
					update(func(state *Workspace) {
						i := state.bufferIndex(buf)
						state.setImgZoomAt(i, zoom)
						state.setImgPanAt(i, panX, panY)
						state.setImgFitAt(i, false)
					})
				},
				OnDragStart: func(x, y float32) {
					update(func(state *Workspace) { state.imgDragX, state.imgDragY = x, y })
				},
				OnDragMove: func(x, y float32) {
					update(func(state *Workspace) {
						i := state.bufferIndex(buf)
						if i < 0 {
							return
						}
						dx, dy := x-state.imgDragX, y-state.imgDragY
						state.imgDragX, state.imgDragY = x, y
						p := state.imgPan(i)
						state.setImgPanAt(i, p[0]+dx, p[1]+dy)
						state.setImgFitAt(i, false)
					})
				},
				OnPan: func(dx, dy float32) {
					update(func(state *Workspace) {
						i := state.bufferIndex(buf)
						if i < 0 {
							return
						}
						p := state.imgPan(i)
						state.setImgPanAt(i, p[0]+dx, p[1]+dy)
						state.setImgFitAt(i, false)
					})
				},
				OnToggleFit: func() {
					update(func(state *Workspace) { state.toggleImgFitAt(state.bufferIndex(buf)) })
				},
			}))
		default:
			marks, execution := ws.debugMarkers(buf, fr.debugSnap)
			var toggleBreakpoint func(int)
			if canBreakpoint(buf) {
				toggleBreakpoint = func(line int) {
					update(func(s *Workspace) { s.toggleBreakpoint(buf, line) })
					w.Focus(focusH)
				}
			}
			_, caretLineWidth := ws.codeShaper.CaretMetrics(buf, t)
			var findState *editor.FindState
			if active {
				findState = ws.Find
			}
			area = area.Child(editor.RenderPane(editor.PaneConfig{
				Buf:              buf,
				Theme:            t,
				Metrics:          editor.Metrics{CharAdvance: ws.CharAdvance, LineHeight: ws.LineHeight},
				Shaper:           ws.codeShaper,
				CaretLineWidth:   caretLineWidth,
				Scroll:           ws.scrollAt(idx),
				ScrollF:          ws.scrollFAt(idx),
				ScrollX:          ws.scrollXAt(idx),
				ViewportH:        vpH,
				ViewportW:        vpW,
				ShowGutter:       ws.ShowLineNumbers,
				Breakpoints:      marks,
				ExecutionLine:    execution,
				OnBreakpoint:     toggleBreakpoint,
				ShowMinimap:      ws.Cfg.Editor.ShowMinimap,
				ShowIndentGuides: ws.Cfg.Editor.IndentGuidesEnabled(),
				FontSizePx:       float32(ws.Cfg.Editor.FontSize),
				AutoClosePairs:   ws.Cfg.Editor.AutoCloseEnabled(),
				RainbowBrackets:  ws.Cfg.Editor.RainbowEnabled(),
				DiffLines:        ws.editorDiffLines(buf),
				DiffSegments:     ws.editorDiffSegments(buf),
				MinimapDrag:      ws.mmDrag,
				Find:             findState,
				Focus:            focusH,
				CaretVisible:     ws.CaretVisible && active,
				OnScrollX: func(dx float32) {
					update(func(state *Workspace) { state.addScrollXAt(state.bufferIndex(buf), dx, vpW) })
				},
				OnEdit: func(f func(*editor.Buffer)) {
					update(func(state *Workspace) {
						state.NoteCaretActivity()
						revision, cursor := buf.Revision, buf.Cursor
						f(buf)
						state.changedLanguage(buf, revision, cursor)
						// Keep the caret visible when edits
						// or cursor moves run past the
						// right edge (horizontal pan).
						state.scrollCaretIntoViewXAt(state.bufferIndex(buf), vpW)
					})
				},
				OnKey: func(ev platform.KeyDownEvent) bool {
					k := ev.Keystroke
					if (k.Modifiers.Control || k.Modifiers.Platform) && !k.Modifiers.Alt && !k.Modifiers.Shift && k.Key == "q" {
						update(func(s *Workspace) { s.showCaretDocumentation() })
						return true
					}
					if (k.Modifiers.Control || k.Modifiers.Platform) && (k.Key == "space" || k.Key == " ") {
						update(func(s *Workspace) {
							s.completion = nil
							s.documentation = nil
							s.requestLanguage(buf, "completion", buf.Cursor, 0, 0)
						})
						return true
					}
					if k.Key == "escape" {
						visible := (ws.completion != nil && ws.completion.buffer == buf) || (ws.documentation != nil && ws.documentation.buffer == buf)
						update(func(s *Workspace) { s.completion = nil; s.documentation = nil; s.languageRequest++ })
						return visible
					}
					if c := ws.completion; c != nil && c.buffer == buf {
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
						}
					}
					return false
				},
				OnDefinition: func(offset int) {
					update(func(s *Workspace) {
						s.completion = nil
						s.documentation = nil
						s.requestLanguage(buf, "definition", offset, 0, 0)
					})
				},
				OnScroll: func(delta int) {
					update(func(state *Workspace) {
						i := state.bufferIndex(buf)
						state.setScrollAt(i, state.scrollAt(i)+delta, vpH)
					})
				},
				// Absolute seeks: drag listeners can belong to an older
				// frame (see editor.PaneConfig.OnScrollTo), so the rail
				// seeks land exactly instead of compounding relative
				// deltas against a stale scroll.
				OnScrollTo: func(target int) {
					update(func(state *Workspace) { state.setScrollAt(state.bufferIndex(buf), target, vpH) })
				},
				OnWheelScroll: func(deltaF float32) {
					update(func(state *Workspace) { state.addScrollDeltaAt(state.bufferIndex(buf), deltaF, vpH) })
				},
				OnContext: func(pos geometry.Point[geometry.Pixels]) {
					// Context actions target the active buffer; make
					// this pane active first (the press already placed
					// the cursor in buf through OnEdit).
					update(func(s *Workspace) { s.activateBufferAt(s.bufferIndex(buf), true) })
					fr.openContext(EditorContextItems(update, w, ws), pos)
				},
				OnSave: func() { update(func(s *Workspace) { s.saveBuffer(buf) }); w.Refresh() },
				OnFind: func() {
					update(func(s *Workspace) { s.activateBufferAt(s.bufferIndex(buf), true); s.OpenFind() })
					w.Focus(ws.FocusFind)
					w.Refresh()
				},
				OnTerminalToggle: func() {
					update(func(s *Workspace) { s.ToggleTerminal(w) })
					w.Refresh()
				},
			}))
		}
	}

	root := elements.NewDiv().W_Full().H_Full().Flex().FlexCol().MinW_0().MinH_0().Relative().
		Child(area).
		// Capture-phase activation must run before the pane's own
		// mouse-down handler: the code column captures the pointer at
		// press, and capture exclusivity then filters out every later
		// bubble listener (this wrapper included). The shared editor
		// focus is applied next frame, once this pane is the active
		// one and tracks FocusEditor.
		OnMouseDownCapture(func(ev platform.MouseDownEvent, win *gpui.Window) {
			if ev.Button != platform.ButtonLeft {
				return
			}
			update(func(s *Workspace) { s.activateBufferAt(s.bufferIndex(buf), true) })
			switch buf.Kind {
			case editor.KindText, editor.KindHex, editor.KindImage, editor.KindDiff, editor.KindSQLConsole:
				if ws.FocusEditor.IsValid() {
					focusH := ws.FocusEditor
					win.OnNextFrame(func(nw *gpui.Window) { nw.Focus(focusH) })
				}
			}
		}).
		OnMouseDown(func(ev platform.MouseDownEvent, win *gpui.Window) {
			if ev.Button != platform.ButtonLeft {
				return
			}
			update(func(s *Workspace) { s.activateBufferAt(s.bufferIndex(buf), true) })
			// Panes that track the shared editor focus when active
			// take it now (activation above makes this buffer the
			// active one). Feature tabs with their own focus handles
			// (API inputs/body panes, DB grids) keep the focus their
			// inner handlers just took.
			switch buf.Kind {
			case editor.KindText, editor.KindHex, editor.KindImage, editor.KindDiff, editor.KindSQLConsole:
				if ws.FocusEditor.IsValid() {
					win.Focus(ws.FocusEditor)
				}
			}
		}).
		OnClick(func(gpui.ClickEvent, *gpui.Window) {}).
		OnRightDown(func(ev platform.MouseDownEvent, win *gpui.Window) {
			// The pane's context handler already ran (inner first)
			// and focused the popup; stop the press here so the kit
			// group's mouse-down cannot steal focus to the dock.
			win.StopPropagation()
		})
	// Markdown source/preview toggle floats over the pane's top-right
	// corner (clear of the minimap rail when shown) instead of taking
	// a full utility row above the dock.
	if buf.Kind == editor.KindText && editor.Language(buf.Name) == "markdown" {
		label := "Preview"
		if state := ws.markdownPreview[buf]; state != nil && state.enabled {
			label = "Source"
		}
		rightOff := float32(8)
		if ws.Cfg.Editor.ShowMinimap {
			rightOff = editor.RailWidth + 8
		}
		root = root.Child(elements.NewDiv().ID(elements.ButtonID("markdown-preview-toggle")).Absolute().Top(ui.Px(8)).Right(ui.Px(rightOff)).Flex().ItemsCenter().H(ui.Px(24)).Px(ui.DefPx(8)).Gap(ui.DefPx(6)).Rounded(ui.AbsPx(4)).BgColor(t.Surface2).CursorPointer().
			Hover(func(s *style.StyleRefinement) { s.BgColor(t.Surface1) }).
			// Capture-phase toggle: the code column beneath captures the
			// pointer on press, which would filter this button's bubble
			// click out entirely; toggle on press and stop the gesture.
			OnMouseDownCapture(func(ev platform.MouseDownEvent, win *gpui.Window) {
				if ev.Button != platform.ButtonLeft {
					return
				}
				update(func(s *Workspace) { s.toggleMarkdownPreview(buf) })
				win.Focus(focusH)
				win.StopPropagation()
			}).
			Child(elements.NewText("◧").WithTextColor(t.Accent)).
			Child(elements.NewText(label).WithTextColor(t.Text)))
	}
	return root
}
