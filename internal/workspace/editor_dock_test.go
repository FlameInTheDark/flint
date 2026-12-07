package workspace

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/FlameInTheDark/go-gpui-kit/component"
	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/keymap"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"

	"github.com/FlameInTheDark/flint/internal/editor"
)

// openDockWindow builds a workspace with the given untitled text buffers
// (active = last) in a headless window and draws one frame.
func openDockWindow(t *testing.T, names ...string) (*headless.Platform, *gpui.WindowHandle[Workspace], *app.App, *headless.Window) {
	t.Helper()
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	hp := headless.New(geometry.SizePixels(900, 650))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "dock test"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("dock test")
		for _, n := range names {
			ws.Buffers = append(ws.Buffers, editor.NewBuffer("", n, n+"\nsecond line\n"))
		}
		ws.Active = len(names) - 1
		ws.ensureScrollArrays()
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	handle.Window.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	handle.Window.Draw()
	return hp, &handle, application.App, hp.LastWindow()
}

func dockTabHitboxes(handle *gpui.WindowHandle[Workspace]) []gpui.Hitbox {
	var tabs []gpui.Hitbox
	for _, hb := range handle.Window.RenderedHitboxes() {
		if strings.Contains(hb.Key, "dock-tab-") && !strings.Contains(hb.Key, "strip") && !strings.Contains(hb.Key, "close") {
			tabs = append(tabs, hb)
		}
	}
	sort.Slice(tabs, func(i, j int) bool {
		return tabs[i].Bounds.Origin.X.AsF32() < tabs[j].Bounds.Origin.X.AsF32()
	})
	return tabs
}

func countTabGroups(n *component.PaneNode) int {
	if n == nil {
		return 0
	}
	count := 0
	if n.Kind == component.PaneTabs {
		count++
	}
	for _, c := range n.Children {
		count += countTabGroups(c)
	}
	return count
}

// TestEditorDockDragSplitSideBySide drags the second tab onto the right
// edge of the group: the kit splits the center, both editors render and
// accept typing, and clicking the other pane activates it.
func TestEditorDockDragSplitSideBySide(t *testing.T) {
	_, handle, cx, hw := openDockWindow(t, "alpha.txt", "beta.txt")
	w := handle.Window
	ws := handle.View.Read(cx)
	if ws.editorDock == nil {
		t.Fatal("editor dock not created")
	}
	if got := len(ws.editorDock.Center().Panels()); got != 2 {
		t.Fatalf("dock panels = %d, want 2", got)
	}
	tabs := dockTabHitboxes(handle)
	if len(tabs) != 2 {
		t.Fatalf("dock tab hitboxes = %d, want 2", len(tabs))
	}
	var strip *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "dock-tab-strip") {
			strip = &w.RenderedHitboxes()[i]
			break
		}
	}
	if strip == nil {
		t.Fatal("dock tab strip not rendered")
	}
	betaTab := tabs[1]
	bx := betaTab.Bounds.Origin.X.AsF32() + betaTab.Bounds.Size.Width.AsF32()/2
	by := betaTab.Bounds.Origin.Y.AsF32() + betaTab.Bounds.Size.Height.AsF32()/2
	// Right-edge drop zone (fx > 0.65), but left of the editor's
	// minimap rail (~116px at the pane's right edge), whose move
	// handler stops propagation and would swallow kit hover tracking.
	dropX := strip.Bounds.Origin.X.AsF32() + strip.Bounds.Size.Width.AsF32()*3/4
	dropY := strip.Bounds.Origin.Y.AsF32() + 140
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(bx, by), ClickCount: 1})
	hw.DispatchInput(platform.MouseMoveEvent{Position: geometry.PointPixels(bx+12, by)})
	hw.DispatchInput(platform.MouseMoveEvent{Position: geometry.PointPixels(dropX, dropY)})
	// Dragging a tab across the pane must not extend its selection.
	if ws.Buffers[1].HasSelection() {
		t.Fatalf("selection extended during tab drag: %q", ws.Buffers[1].SelectedText())
	}
	if !w.HasActiveDrag() {
		t.Fatal("tab drag did not start")
	}
	w.Draw()
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(dropX, dropY), ClickCount: 1})
	w.Draw()

	ws = handle.View.Read(cx)
	alphaPanel := ws.editorPanels[ws.Buffers[0]]
	betaPanel := ws.editorPanels[ws.Buffers[1]]
	nodeA := ws.editorDock.Center().FindPanelNode(alphaPanel)
	nodeB := ws.editorDock.Center().FindPanelNode(betaPanel)
	if nodeA == nil || nodeB == nil || nodeA.ID == nodeB.ID {
		t.Fatalf("drag did not split beta into its own group (nodes %v / %v)", nodeA, nodeB)
	}
	if got := len(ws.editorDock.Center().Panels()); got != 2 {
		t.Fatalf("dock panels after split = %d, want 2 unique", got)
	}
	if groups := countTabGroups(ws.editorDock.Center().Root); groups != 2 {
		t.Fatalf("tab groups after split = %d, want 2", groups)
	}
	// Both panes render their editor surfaces side by side.
	var panes []gpui.Hitbox
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "editor-pane") {
			panes = append(panes, hb)
		}
	}
	if len(panes) != 2 {
		t.Fatalf("rendered editor panes = %d, want 2", len(panes))
	}
	sort.Slice(panes, func(i, j int) bool {
		return panes[i].Bounds.Origin.X.AsF32() < panes[j].Bounds.Origin.X.AsF32()
	})
	if panes[0].Bounds.Origin.X.AsF32() == panes[1].Bounds.Origin.X.AsF32() {
		t.Fatal("split panes overlap horizontally")
	}
	// Typing lands in beta (the active buffer after the drop). The
	// marker must not occur in the fixture text ("z" vs ".txt").
	hw.DispatchInput(platform.KeyDownEvent{Keystroke: keymap.Keystroke{Key: "z", KeyChar: "z"}})
	w.Draw()
	if !strings.Contains(ws.Buffers[1].Text(), "z") {
		t.Fatalf("typing did not land in beta: %q", ws.Buffers[1].Text())
	}
	if strings.Contains(ws.Buffers[0].Text(), "z") {
		t.Fatalf("typing leaked into alpha: %q", ws.Buffers[0].Text())
	}
	// Clicking the alpha pane activates it; typing then lands there.
	pa := panes[0]
	px := pa.Bounds.Origin.X.AsF32() + 90
	py := pa.Bounds.Origin.Y.AsF32() + 40
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(px, py), ClickCount: 1})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(px, py), ClickCount: 1})
	w.Draw()
	ws = handle.View.Read(cx)
	if ws.Buf() == nil || ws.Buf().Name != "alpha.txt" {
		t.Fatalf("clicking alpha pane did not activate it (active=%v)", ws.Buf())
	}
	hw.DispatchInput(platform.KeyDownEvent{Keystroke: keymap.Keystroke{Key: "y", KeyChar: "y"}})
	w.Draw()
	if !strings.Contains(ws.Buffers[0].Text(), "y") {
		t.Fatalf("typing did not land in alpha after pane click: %q", ws.Buffers[0].Text())
	}
	// Clicking back into the right pane activates it and typing lands
	// there (not in the previously active left pane).
	pb := panes[1]
	px2 := pb.Bounds.Origin.X.AsF32() + 90
	py2 := pb.Bounds.Origin.Y.AsF32() + 40
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(px2, py2), ClickCount: 1})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: geometry.PointPixels(px2, py2), ClickCount: 1})
	w.Draw()
	ws = handle.View.Read(cx)
	if ws.Buf() == nil || ws.Buf().Name != "beta.txt" {
		t.Fatalf("clicking beta pane did not activate it (active=%v)", ws.Buf())
	}
	hw.DispatchInput(platform.KeyDownEvent{Keystroke: keymap.Keystroke{Key: "q", KeyChar: "q"}})
	w.Draw()
	if !strings.Contains(ws.Buffers[1].Text(), "q") {
		t.Fatalf("typing did not land in beta after pane click: %q", ws.Buffers[1].Text())
	}
	if strings.Contains(ws.Buffers[0].Text(), "q") {
		t.Fatalf("typing leaked into alpha after beta pane click: %q", ws.Buffers[0].Text())
	}
	if dir := os.Getenv("FLINT_SHOT_DIR"); dir != "" {
		if png, err := hw.PNG(); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "editor_dock_split.png"), png, 0o644)
		}
	}
}

// TestEditorDockTabCloseClosesBuffer clicks the kit close button on the
// first tab: the buffer must close through Flint's normal cleanup and
// the dock must drop its panel.
func TestEditorDockTabCloseClosesBuffer(t *testing.T) {
	_, handle, cx, hw := openDockWindow(t, "alpha.txt", "beta.txt")
	w := handle.Window
	var closes []gpui.Hitbox
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "dock-tab-close") {
			closes = append(closes, hb)
		}
	}
	if len(closes) != 2 {
		t.Fatalf("close buttons = %d, want 2", len(closes))
	}
	sort.Slice(closes, func(i, j int) bool {
		return closes[i].Bounds.Origin.X.AsF32() < closes[j].Bounds.Origin.X.AsF32()
	})
	p := geometry.PointPixels(
		closes[0].Bounds.Origin.X.AsF32()+closes[0].Bounds.Size.Width.AsF32()/2,
		closes[0].Bounds.Origin.Y.AsF32()+closes[0].Bounds.Size.Height.AsF32()/2)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	w.Draw()
	ws := handle.View.Read(cx)
	if len(ws.Buffers) != 1 || ws.Buffers[0].Name != "beta.txt" {
		t.Fatalf("buffers after tab close = %v, want [beta.txt]", ws.Buffers)
	}
	if ws.Buf() == nil || ws.Buf().Name != "beta.txt" {
		t.Fatalf("active after close = %v, want beta.txt", ws.Buf())
	}
	if got := len(ws.editorDock.Center().Panels()); got != 1 {
		t.Fatalf("dock panels after close = %d, want 1", got)
	}
}

// TestEditorDockProgrammaticCloseInSplit splits via the tree API, then
// closes the active editor with CloseEditor (Ctrl+W path): the panel
// must leave the dock and the other pane stay active.
func TestEditorDockProgrammaticCloseInSplit(t *testing.T) {
	_, handle, cx, _ := openDockWindow(t, "alpha.txt", "beta.txt")
	w := handle.Window
	ws := handle.View.Read(cx)
	alphaPanel := ws.editorPanels[ws.Buffers[0]]
	betaPanel := ws.editorPanels[ws.Buffers[1]]
	nodeA := ws.editorDock.Center().FindPanelNode(alphaPanel)
	if nodeA == nil {
		t.Fatal("alpha panel not in tree")
	}
	ws.editorDock.MovePanel(betaPanel, component.SplitTarget(nodeA.ID, component.PlacementRight, 0), nil)
	w.Draw()
	ws = handle.View.Read(cx)
	if groups := countTabGroups(ws.editorDock.Center().Root); groups != 2 {
		t.Fatalf("tab groups after programmatic split = %d, want 2", groups)
	}
	update := func(f func(*Workspace)) {
		handle.View.Update(cx, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	// Splitting beta out surfaces alpha in the source group and the
	// kit activates it; explicitly activate beta so CloseEditor closes
	// the right-hand pane.
	update(func(s *Workspace) { s.Active = 1 })
	w.Draw()
	update(func(s *Workspace) { s.CloseEditor() })
	w.Draw()
	ws = handle.View.Read(cx)
	if len(ws.Buffers) != 1 || ws.Buffers[0].Name != "alpha.txt" {
		t.Fatalf("buffers after CloseEditor = %v, want [alpha.txt]", ws.Buffers)
	}
	if got := len(ws.editorDock.Center().Panels()); got != 1 {
		t.Fatalf("dock panels after CloseEditor = %d, want 1", got)
	}
	if ws.Buf() == nil || ws.Buf().Name != "alpha.txt" {
		t.Fatalf("active after CloseEditor = %v, want alpha.txt", ws.Buf())
	}
}

// TestEditorDockLastTabCloseButton: with a single tab left in the only
// group the kit renders the tab's own close button (kit opt-in
// SetCloseLoneTab, enabled by Flint: lone groups show close even
// though they still cannot drag).
func TestEditorDockLastTabCloseButton(t *testing.T) {
	_, handle, cx, hw := openDockWindow(t, "only.txt")
	w := handle.Window
	ws := handle.View.Read(cx)
	// The kit's own close button must render ON the sole tab.
	tabs := dockTabHitboxes(handle)
	if len(tabs) != 1 {
		t.Fatalf("dock tabs = %d, want 1", len(tabs))
	}
	var btn *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "dock-tab-close") {
			btn = &w.RenderedHitboxes()[i]
			break
		}
	}
	if btn == nil {
		t.Fatal("kit close button not rendered on the last tab")
	}
	tab := tabs[0]
	bcx := btn.Bounds.Origin.X.AsF32() + btn.Bounds.Size.Width.AsF32()/2
	bcy := btn.Bounds.Origin.Y.AsF32() + btn.Bounds.Size.Height.AsF32()/2
	if bcx < tab.Bounds.Origin.X.AsF32() || bcx > tab.Bounds.Origin.X.AsF32()+tab.Bounds.Size.Width.AsF32() || bcy < tab.Bounds.Origin.Y.AsF32() || bcy > tab.Bounds.Origin.Y.AsF32()+tab.Bounds.Size.Height.AsF32() {
		t.Fatalf("close button (%.0f,%.0f) not on the tab", bcx, bcy)
	}
	p := geometry.PointPixels(
		btn.Bounds.Origin.X.AsF32()+btn.Bounds.Size.Width.AsF32()/2,
		btn.Bounds.Origin.Y.AsF32()+btn.Bounds.Size.Height.AsF32()/2)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	w.Draw()
	ws = handle.View.Read(cx)
	if len(ws.Buffers) != 0 {
		t.Fatalf("buffers after last-tab close = %d, want 0", len(ws.Buffers))
	}
	if ws.Buf() != nil {
		t.Fatalf("active buffer after last-tab close = %v, want nil", ws.Buf())
	}
}

// splitBetaRight splits beta into its own group right of alpha via the
// tree API and draws a frame (sizes adopted as pixels, like real use).
func splitBetaRight(t *testing.T, handle *gpui.WindowHandle[Workspace], cx *app.App) (*Workspace, component.PanelID, component.PanelID) {
	t.Helper()
	ws := handle.View.Read(cx)
	alphaPanel := ws.editorPanels[ws.Buffers[0]]
	betaPanel := ws.editorPanels[ws.Buffers[1]]
	nodeA := ws.editorDock.Center().FindPanelNode(alphaPanel)
	if nodeA == nil {
		t.Fatal("alpha panel not in tree")
	}
	ws.editorDock.MovePanel(betaPanel, component.SplitTarget(nodeA.ID, component.PlacementRight, 0), nil)
	handle.Window.Draw()
	return handle.View.Read(cx), alphaPanel, betaPanel
}

// TestEditorDockNewFileOpensInFocusedGroup: a file opened while the
// left group is focused must land in that group, not the first group
// in tree order when a split exists.
func TestEditorDockNewFileOpensInFocusedGroup(t *testing.T) {
	dir := t.TempDir()
	gammaPath := filepath.Join(dir, "gamma.txt")
	if err := os.WriteFile(gammaPath, []byte("gamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, handle, cx, hw := openDockWindow(t, "alpha.txt", "beta.txt")
	w := handle.Window
	_, alphaPanel, _ := splitBetaRight(t, handle, cx)
	// Click the alpha tab (left group) to focus that group.
	tabs := dockTabHitboxes(handle)
	if len(tabs) != 2 {
		t.Fatalf("dock tabs = %d, want 2", len(tabs))
	}
	first := tabs[0]
	p := geometry.PointPixels(first.Bounds.Origin.X.AsF32()+10, first.Bounds.Origin.Y.AsF32()+first.Bounds.Size.Height.AsF32()/2)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	w.Draw()
	update := func(f func(*Workspace)) {
		handle.View.Update(cx, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	update(func(s *Workspace) { s.OpenFile(gammaPath) })
	w.Draw()
	ws := handle.View.Read(cx)
	var gamma *editor.Buffer
	for _, b := range ws.Buffers {
		if b.Name == "gamma.txt" {
			gamma = b
		}
	}
	if gamma == nil {
		t.Fatal("gamma buffer not opened")
	}
	gNode := ws.editorDock.Center().FindPanelNode(ws.editorPanels[gamma])
	aNode := ws.editorDock.Center().FindPanelNode(alphaPanel)
	if gNode == nil || aNode == nil || gNode.ID != aNode.ID {
		t.Fatalf("gamma opened in wrong group (gamma=%v alpha=%v)", gNode, aNode)
	}
}

// TestEditorDockGroupCloseRescalesToFullWidth: closing the last tab of
// the left group must stretch the survivor to the full editor width
// (kit sizes are pixels; stale sizes would leave it at half width).
func TestEditorDockGroupCloseRescalesToFullWidth(t *testing.T) {
	_, handle, cx, hw := openDockWindow(t, "alpha.txt", "beta.txt")
	w := handle.Window
	splitBetaRight(t, handle, cx)
	var closes []gpui.Hitbox
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "dock-tab-close") {
			closes = append(closes, hb)
		}
	}
	if len(closes) != 2 {
		t.Fatalf("close buttons = %d, want 2", len(closes))
	}
	sort.Slice(closes, func(i, j int) bool {
		return closes[i].Bounds.Origin.X.AsF32() < closes[j].Bounds.Origin.X.AsF32()
	})
	p := geometry.PointPixels(closes[0].Bounds.Origin.X.AsF32()+closes[0].Bounds.Size.Width.AsF32()/2, closes[0].Bounds.Origin.Y.AsF32()+closes[0].Bounds.Size.Height.AsF32()/2)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	w.Draw()
	ws := handle.View.Read(cx)
	if len(ws.Buffers) != 1 || ws.Buffers[0].Name != "beta.txt" {
		t.Fatalf("buffers after group close = %d, want [beta.txt]", len(ws.Buffers))
	}
	var pane *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "editor-pane") {
			pane = &w.RenderedHitboxes()[i]
		}
	}
	if pane == nil {
		t.Fatal("beta editor pane not rendered after group close")
	}
	if pane.Bounds.Size.Width.AsF32() < 800 {
		t.Fatalf("beta pane width after group close = %.0f, want full width (>800)", pane.Bounds.Size.Width.AsF32())
	}
}

// TestEditorDockClickRightDoesNotMoveLeftCursor pins the split-pane
// click routing bug: clicking one pane must move only that pane's
// caret (its row highlight follows), never the other pane's.
func TestEditorDockClickRightDoesNotMoveLeftCursor(t *testing.T) {
	_, handle, cx, hw := openDockWindow(t, "alpha.txt", "beta.txt")
	w := handle.Window
	_, _, _ = splitBetaRight(t, handle, cx)
	update := func(f func(*Workspace)) {
		handle.View.Update(cx, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	// Known starting carets: alpha on line 2, beta at start.
	update(func(s *Workspace) {
		s.Buffers[0].SetCursor(s.Buffers[0].LineStart(1))
		s.Buffers[1].SetCursor(0)
	})
	w.Draw()
	ws := handle.View.Read(cx)
	alphaCur, alphaAnc := ws.Buffers[0].Cursor, ws.Buffers[0].Anchor
	var panes []gpui.Hitbox
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "editor-pane") {
			panes = append(panes, hb)
		}
	}
	if len(panes) != 2 {
		t.Fatalf("editor panes = %d, want 2", len(panes))
	}
	sort.Slice(panes, func(i, j int) bool {
		return panes[i].Bounds.Origin.X.AsF32() < panes[j].Bounds.Origin.X.AsF32()
	})
	beta := panes[1]
	p := geometry.PointPixels(beta.Bounds.Origin.X.AsF32()+90, beta.Bounds.Origin.Y.AsF32()+10)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	w.Draw()
	ws = handle.View.Read(cx)
	if ws.Buffers[0].Cursor != alphaCur || ws.Buffers[0].Anchor != alphaAnc {
		t.Fatalf("clicking beta pane moved alpha caret: %d/%d -> %d/%d", alphaCur, alphaAnc, ws.Buffers[0].Cursor, ws.Buffers[0].Anchor)
	}
	if ws.Buffers[1].Cursor == 0 {
		t.Fatal("clicking beta pane did not move beta caret")
	}
	// And the reverse direction.
	betaCur, betaAnc := ws.Buffers[1].Cursor, ws.Buffers[1].Anchor
	alpha := panes[0]
	p2 := geometry.PointPixels(alpha.Bounds.Origin.X.AsF32()+90, alpha.Bounds.Origin.Y.AsF32()+10)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: p2, ClickCount: 1})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: p2, ClickCount: 1})
	w.Draw()
	ws = handle.View.Read(cx)
	if ws.Buffers[1].Cursor != betaCur || ws.Buffers[1].Anchor != betaAnc {
		t.Fatalf("clicking alpha pane moved beta caret: %d/%d -> %d/%d", betaCur, betaAnc, ws.Buffers[1].Cursor, ws.Buffers[1].Anchor)
	}
	if ws.Buffers[0].Cursor == alphaCur {
		t.Fatal("clicking alpha pane did not move alpha caret")
	}
}

// TestEditorDockNewFileOpensInClickedPaneGroup: clicking inside the
// right pane (no tab click) makes its group the target for new files.
func TestEditorDockNewFileOpensInClickedPaneGroup(t *testing.T) {
	dir := t.TempDir()
	gammaPath := filepath.Join(dir, "gamma.txt")
	if err := os.WriteFile(gammaPath, []byte("gamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, handle, cx, hw := openDockWindow(t, "alpha.txt", "beta.txt")
	w := handle.Window
	_, _, betaPanel := splitBetaRight(t, handle, cx)
	var pane *gpui.Hitbox
	for i, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "editor-pane") && hb.Bounds.Origin.X.AsF32() > 400 {
			pane = &w.RenderedHitboxes()[i]
			break
		}
	}
	if pane == nil {
		t.Fatal("beta editor pane not rendered")
	}
	p := geometry.PointPixels(pane.Bounds.Origin.X.AsF32()+90, pane.Bounds.Origin.Y.AsF32()+40)
	hw.DispatchInput(platform.MouseDownEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	hw.DispatchInput(platform.MouseUpEvent{Button: platform.ButtonLeft, Position: p, ClickCount: 1})
	w.Draw()
	update := func(f func(*Workspace)) {
		handle.View.Update(cx, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	update(func(s *Workspace) { s.OpenFile(gammaPath) })
	w.Draw()
	ws := handle.View.Read(cx)
	var gamma *editor.Buffer
	for _, b := range ws.Buffers {
		if b.Name == "gamma.txt" {
			gamma = b
		}
	}
	if gamma == nil {
		t.Fatal("gamma buffer not opened")
	}
	gNode := ws.editorDock.Center().FindPanelNode(ws.editorPanels[gamma])
	bNode := ws.editorDock.Center().FindPanelNode(betaPanel)
	if gNode == nil || bNode == nil || gNode.ID != bNode.ID {
		t.Fatalf("gamma opened in wrong group (gamma=%v beta=%v)", gNode, bNode)
	}
}
