package ui

import (
        "testing"

        "github.com/FlameInTheDark/go-gpui/app"
        "github.com/FlameInTheDark/go-gpui/elements"
        "github.com/FlameInTheDark/go-gpui/geometry"
        "github.com/FlameInTheDark/go-gpui/gpui"
        "github.com/FlameInTheDark/go-gpui/platform"
        "github.com/FlameInTheDark/go-gpui/platform/headless"

        kiticons "github.com/FlameInTheDark/go-gpui-kit/icons"
)

func TestLucideToolbarIconsPaint(t *testing.T) {
        a := gpui.NewApplication(headless.New(geometry.SizePixels(48, 48)))
        h, err := gpui.OpenWindow[struct{}](a, platform.WindowOptions{}, func(*gpui.Window, *app.Context[struct{}]) struct{} { return struct{}{} })
        if err != nil {
                t.Fatal(err)
        }
        name := ""
        w := h.Window
        w.SetRootView(h.View.ID(), func(*gpui.Window, *app.App) gpui.Element {
                return elements.NewDiv().Flex().ItemsCenter().JustifyCenter().Child(ToolbarIcon(name, DefaultTheme().Text))
        })
        for name = range toolbarIconNames {
                w.Draw()
                scene := w.RenderedScene()
                // Prebaked icons paint ONE atlas-cached polychrome sprite
                // (iconsprite.go); the per-icon stroked paths are gone.
                if got := len(scene.PolySprites); got != 1 {
                        t.Errorf("%s painted %d poly sprites, want 1", name, got)
                }
                if got := len(scene.Paths); got != 0 {
                        t.Errorf("%s painted %d stroked paths (SVG re-parse leaked back to the hot path)", name, got)
                }
        }
}

// TestToolbarIconNamesResolve guards the "invisible button" failure mode:
// every toolbar icon id must exist in the map AND resolve to a Lucide
// geometry — a missing entry used to render an empty <svg>, i.e. the
// Profiler's open-file button painted as a blank gray square.
func TestToolbarIconNamesResolve(t *testing.T) {
        for name, lucide := range toolbarIconNames {
                if !kiticons.Exists(kiticons.IconName(lucide)) {
                        t.Errorf("toolbarIconNames[%q] -> %q has no Lucide geometry", name, lucide)
                }
        }
        // The ids the panels pass to ToolbarIcon today.
        for _, id := range []string{"upload", "run", "stop", "close", "search",
		// DB/API panel ids: a missing mapping renders an empty glyph
		// (the blank gray square in the Database/API headers).
		"plus", "folder", "history", "database", "api", "table", "delete", "globe", "settings", "refresh"} {
                if _, ok := toolbarIconNames[id]; !ok {
                        t.Errorf("toolbar id %q is not mapped", id)
                }
        }
}
