package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"

	"github.com/FlameInTheDark/flint/internal/editor"
)

// bigFolderProject writes a project with one folder holding `files` files.
func bigFolderProject(t *testing.T, files int) string {
	t.Helper()
	dir := t.TempDir()
	sub := filepath.Join(dir, "huge")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < files; i++ {
		name := filepath.Join(sub, fmt.Sprintf("f%04d.go", i))
		if err := os.WriteFile(name, []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestTreeRowsCacheMatchesFlatten pins the cached flatten: the rows the
// render cache returns equal a fresh flatten, and every mutation
// (expansion, collapse, reload) invalidates the cache.
func TestTreeRowsCacheMatchesFlatten(t *testing.T) {
	dir := bigFolderProject(t, 50)
	root := NewTree(dir)
	sub := root.Find(filepath.Join(dir, "huge"))
	if sub == nil {
		t.Fatal("huge folder missing")
	}
	ws := New("tree-cache")
	ws.Buffers = []*editor.Buffer{editor.NewBuffer("", "main.go", "package main\n")}

	rows := ws.treeRowsFor(root)
	if len(rows) != len(root.Children) {
		t.Fatalf("cached flatten: %d rows, want %d", len(rows), len(root.Children))
	}
	// No mutation: a second read returns the same snapshot without a rebuild.
	again := ws.treeRowsFor(root)
	if &again[0] != &rows[0] {
		t.Fatal("cache rebuilt without a mutation")
	}
	// Expanding the folder mutates the visible set: the cache must follow.
	sub.Expanded = true
	sub.EnsureLoaded()
	rows = ws.treeRowsFor(root)
	var fresh []treeRow
	flattenVisible(root, 0, &fresh)
	if len(rows) != len(fresh) {
		t.Fatalf("expanded flatten: cache %d rows, fresh flatten %d", len(rows), len(fresh))
	}
	for i := range fresh {
		if rows[i].node != fresh[i].node || rows[i].depth != fresh[i].depth {
			t.Fatalf("row %d mismatch: cache %s/%d, fresh %s/%d", i, rows[i].node.Name, rows[i].depth, fresh[i].node.Name, fresh[i].depth)
		}
	}
	// Collapse all: the cache must shrink back.
	collapseTree(root)
	rows = ws.treeRowsFor(root)
	if len(rows) != len(root.Children) {
		t.Fatalf("collapsed flatten: %d rows, want %d", len(rows), len(root.Children))
	}
}

// TestTreeExpandAsyncWithDispatcher expands a folder through the async
// path (a live dispatcher) and asserts the children land with a refresh
// and the row cache invalidates.
func TestTreeExpandAsyncWithDispatcher(t *testing.T) {
	const files = 300
	dir := bigFolderProject(t, files)
	hp := headless.New(geometry.SizePixels(1000, 650))
	a := gpui.NewApplication(hp)
	dispatch := make(chan func(), 16)
	handle, err := gpui.OpenWindow[Workspace](a, platform.WindowOptions{Title: "tree-async"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("tree-async")
		ws.Root = dir
		ws.ShowTree = false
		ws.Measure(w)
		ws.SetEnv(nil, func(f func()) { dispatch <- f }, nil)
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	handle.Window.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	handle.Window.Draw()
	ws := handle.View.Read(a.App)
	if err := ws.OpenFolder(dir); err != nil {
		t.Fatal(err)
	}
	ws.ShowTree = true
	ws.tools.left = ""
	handle.Window.Draw()
	st := handle.View.Read(a.App)
	sub := st.Tree.Find(filepath.Join(dir, "huge"))
	if sub == nil {
		t.Fatal("huge folder missing")
	}

	// Expand through the async path (the Toggle callback's flow).
	handle.View.Update(a.App, func(s *Workspace, c *app.Context[Workspace]) any {
		s.Tree = st.Tree
		sub.Expanded = true
		sub.touch()
		s.expandTreeAsync(sub, handle.Window)
		c.Notify()
		return nil
	})
	// Pump the dispatch channel until the listing applies.
	deadline := time.After(10 * time.Second)
	for sub.Loaded != true || len(sub.Children) != files {
		select {
		case f := <-dispatch:
			f()
		case <-deadline:
			t.Fatalf("async listing never applied: loaded=%v children=%d", sub.Loaded, len(sub.Children))
		}
	}
	handle.Window.Draw()
	if got := len(handle.View.Read(a.App).treeRowsFor(handle.View.Read(a.App).Tree)); got != files+1 {
		t.Fatalf("row cache after async expand: %d rows, want %d", got, files+1)
	}
	_ = hp
}
