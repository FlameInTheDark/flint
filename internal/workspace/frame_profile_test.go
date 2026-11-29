package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"

	"github.com/FlameInTheDark/flint/internal/editor"
)

// TestFrameCPUProfile writes a CPU profile of steady-state frame draws
// (editor + expanded tree + git marks) for off-line pprof analysis.
func TestFrameCPUProfile(t *testing.T) {
	if os.Getenv("FLINT_PROFILE") == "" {
		t.Skip("set FLINT_PROFILE=1 to run the frame CPU profile")
	}
	buf := editor.NewBuffer("", "bench.go", strings.Repeat("abcdefgh // comment\n", 300))
	hp := headless.New(geometry.SizePixels(1600, 1000))
	appl := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](appl, platform.WindowOptions{Title: "prof"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("prof")
		ws.Measure(w)
		ws.Buffers = []*editor.Buffer{buf}
		ws.Active = 0
		ws.ShowLineNumbers = true
		ws.ensureScrollArrays()
		return *ws
	})
	if err != nil {
		t.Fatal(err)
	}
	handle.Window.SetRootView(handle.View.ID(), func(w *gpui.Window, cx *app.App) gpui.Element {
		return handle.View.Read(cx).Render(&handle, cx, w)
	})
	var ap *app.App = appl.App
	_ = ap
	_ = hp

	repo := "/bench/flint"
	root := &TreeNode{Name: "flint", Path: repo, IsDir: true, Loaded: true, Expanded: true}
	for i := 0; i < 200; i++ {
		root.Children = append(root.Children, &TreeNode{
			Name: fmt.Sprintf("top%03d.go", i), Path: fmt.Sprintf(repo+"/top%03d.go", i), Parent: root,
		})
	}
	for d := 0; d < 2; d++ {
		sub := &TreeNode{Name: fmt.Sprintf("pkg%d", d), Path: fmt.Sprintf(repo+"/pkg%d", d), IsDir: true, Loaded: true, Expanded: true, Parent: root}
		for i := 0; i < 4000; i++ {
			sub.Children = append(sub.Children, &TreeNode{
				Name: fmt.Sprintf("file%04d.go", i), Path: fmt.Sprintf(repo+"/pkg%d/file%04d.go", d, i), Parent: sub,
			})
		}
		root.Children = append(root.Children, sub)
	}
	st := handle.View.Read(ap)
	st.Tree, st.ShowTree = root, true
	st.tools.left = ""

	tg := &treeGitState{repo: repo, tried: true,
		files: map[string]gitFileState{}, dirs: map[string]gitFileState{}}
	for i := 0; i < 1000; i++ {
		p := fmt.Sprintf(repo+"/pkg%d/file%04d.go", i%2, i/2)
		tg.files[p] = gitModified
		colorDirs(tg.dirs, repo, filepath.Dir(p), gitModified)
	}
	st.treeGit = tg

	for i := 0; i < 60; i++ {
		handle.Window.Draw()
	}
	f, err := os.Create("/tmp/flint_frame2.out")
	if err != nil {
		t.Fatal(err)
	}
	if err := StartFrameProfile(f); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 120; i++ {
		handle.Window.Draw()
	}
	StopFrameProfile()
	_ = f.Close()
	t.Log("written")
}
