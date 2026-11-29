package workspace

import (
        "fmt"
        "os"
        "strings"
        "testing"

        "github.com/FlameInTheDark/go-gpui/app"
        "github.com/FlameInTheDark/go-gpui/geometry"
        "github.com/FlameInTheDark/go-gpui/gpui"
        "github.com/FlameInTheDark/go-gpui/platform"
        "github.com/FlameInTheDark/go-gpui/platform/headless"
        "github.com/FlameInTheDark/go-gpui/render"

        "github.com/FlameInTheDark/flint/internal/editor"
)

// TestScenePrimitiveCensus renders the lag scenario (expanded huge tree
// with git marks + a big buffer with the minimap) at production size and
// reports the scene's primitive counts. The GPU frame cost scales with
// these counts (BuildGpuFrame + per-frame buffer uploads), so the census
// is the renderer-independent performance contract: stroked PATHS are the
// expensive pipeline (per-pixel tile raster), atlas SPRITES are the
// cheapest one.
func TestScenePrimitiveCensus(t *testing.T) {
        if os.Getenv("FLINT_PROFILE") == "" {
                t.Skip("set FLINT_PROFILE=1 to run the scene census")
        }
        buf := editor.NewBuffer("", "bench.go", strings.Repeat("abcdefgh // comment\n", 300))
        hp := headless.New(geometry.SizePixels(1920, 1080))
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
        st := handle.View.Read(appl.App)
        st.Tree, st.ShowTree = root, true
        st.tools.left = ""

        tg := &treeGitState{repo: repo, tried: true,
                files: map[string]gitFileState{}, dirs: map[string]gitFileState{}}
        for i := 0; i < 1000; i++ {
                p := fmt.Sprintf(repo+"/pkg%d/file%04d.go", i%2, i/2)
                tg.files[p] = gitModified
        }
        st.treeGit = tg

        // Warm every cache (flatten, measures, icon bakes, minimap ring).
        for i := 0; i < 30; i++ {
                handle.Window.Draw()
        }
        var counts sceneCounts
        handle.Window.SetAfterDraw(func(scene *render.Scene) {
                counts = sceneCounts{
                        quads: len(scene.Quads), shadows: len(scene.Shadows), paths: len(scene.Paths),
                        underlines: len(scene.Underlines), mono: len(scene.MonoSprites),
                        sub: len(scene.SubpixelSprites), poly: len(scene.PolySprites),
                }
        })
        handle.Window.Draw()
        total := counts.quads + counts.shadows + counts.paths + counts.underlines + counts.mono + counts.sub + counts.poly
        t.Logf("steady state: quads=%d shadows=%d paths=%d underlines=%d mono=%d sub=%d poly=%d total=%d",
                counts.quads, counts.shadows, counts.paths, counts.underlines, counts.mono, counts.sub, counts.poly, total)
        if counts.paths > 600 {
                t.Errorf("scene carries %d stroked paths — the per-pixel path pipeline should stay small (icons are sprites now)", counts.paths)
        }
}

// sceneCounts is the primitive census of one rendered frame.
type sceneCounts struct {
        quads, shadows, paths, underlines, mono, sub, poly int
}
