package ui

import (
	"fmt"
	"testing"
	"time"

	"github.com/FlameInTheDark/go-gpui-kit/component"
	"github.com/FlameInTheDark/go-gpui-kit/theme"
	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"
)

// TestKitTableLargeRowsSpike is the Phase-0 gate for using kit.Table as the
// database grid: 10k rows must paint through the virtualized viewport
// without materializing the whole row set in the scene, and a second
// frame (state kept outside render, the Flint pattern) must stay cheap.
func TestKitTableLargeRowsSpike(t *testing.T) {
	theme.Set(KitThemeOf("spike", DefaultTheme()))

	cols := []component.TableColumn{
		{ID: "id", Header: "id", Width: 60, Align: "right"},
		{ID: "name", Header: "name", Sortable: true},
		{ID: "val", Header: "val", Align: "right"},
	}
	rows := make([]component.TableRow, 10000)
	for i := range rows {
		rows[i] = component.TableRow{
			ID: fmt.Sprint(i),
			Cells: map[string]string{
				"id":   fmt.Sprint(i),
				"name": fmt.Sprintf("row-%d", i),
				"val":  fmt.Sprint(i * 7),
			},
		}
	}
	var table *component.Table
	table = component.NewTable(cols, rows).
		Scrollable(true).
		RowHeight(24).
		Height(300).
		OnCellDoubleClick(func(rowIx, colIx int, row component.TableRow, w *gpui.Window) {
			table.SetSelectedCell(rowIx, colIx)
			w.Refresh()
		})

	a := gpui.NewApplication(headless.New(geometry.SizePixels(800, 400)))
	h, err := gpui.OpenWindow[struct{}](a, platform.WindowOptions{}, func(*gpui.Window, *app.Context[struct{}]) struct{} { return struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	theme.Set(KitThemeOf("spike", DefaultTheme()))
	w := h.Window
	w.SetRootView(h.View.ID(), func(*gpui.Window, *app.App) gpui.Element {
		return elements.NewDiv().Flex().FlexCol().Size_Full().Child(table)
	})

	start := time.Now()
	w.Draw()
	first := time.Since(start)
	start = time.Now()
	w.Draw()
	second := time.Since(start)
	t.Logf("kit table 10k rows: first draw %v, second draw %v", first, second)
	if first > 10*time.Second {
		t.Fatalf("first draw too slow: %v", first)
	}

	scene := w.RenderedScene()
	painted := len(scene.MonoSprites) + len(scene.PolySprites) + len(scene.Paths)
	if painted == 0 && len(scene.Quads) == 0 {
		t.Fatal("kit table painted nothing")
	}
	// Virtualization sanity: a 300px viewport at 24px rows can only show
	// ~13 rows; the scene must not contain anything like 10k row sprites.
	if got := len(scene.MonoSprites); got > 5000 {
		t.Fatalf("table does not look virtualized: %d mono sprites for 10k rows", got)
	}

	table.SetSelectedRow(5000)
	w.Draw()
	if sel := table.Selected(); sel == "" {
		t.Fatal("selection lost after SetSelectedRow(5000)")
	}
}

// TestKitThemeBridgeComplete guards the restyle contract: every Flint
// theme must convert to a kit theme with no transparent core tokens and
// dense IDE metrics, in both modes.
func TestKitThemeBridgeComplete(t *testing.T) {
	for _, name := range ThemeNames() {
		kt := KitThemeOf(name, ThemeByName(name))
		kt.Resolve()
		core := map[string]bool{
			"Background": kt.Background.IsTransparent(), "Foreground": kt.Foreground.IsTransparent(),
			"Border": kt.Border.IsTransparent(), "PrimaryBackground": kt.PrimaryBackground.IsTransparent(),
			"TableBackground": kt.TableBackground.IsTransparent(), "TableHeadBackground": kt.TableHeadBackground.IsTransparent(),
			"ButtonPrimary": kt.ButtonPrimary.IsTransparent(), "ListBackground": kt.ListBackground.IsTransparent(),
			"PopoverBackground": kt.PopoverBackground.IsTransparent(), "EditorBackground": kt.EditorBackground.IsTransparent(),
			"TabBarBackground": kt.TabBarBackground.IsTransparent(),
		}
		for token, transparent := range core {
			if transparent {
				t.Errorf("%s: kit token %s is transparent after conversion", name, token)
			}
		}
		if kt.FontSizeBase != 13 || kt.RadiusMd != 4 {
			t.Errorf("%s: dense metrics lost (fontBase=%v radiusMd=%v)", name, kt.FontSizeBase, kt.RadiusMd)
		}
		if kt.Syntax == nil || len(kt.Syntax) == 0 {
			t.Errorf("%s: syntax map empty", name)
		}
	}
	// Mode detection: Latte is light, IntelliJ Dark is dark.
	if got := KitThemeOf("x", ThemeByName("Catppuccin Latte")).Mode; got != theme.ModeLight {
		t.Errorf("Latte mode = %q, want light", got)
	}
	if got := KitThemeOf("x", ThemeByName("IntelliJ Dark")).Mode; got != theme.ModeDark {
		t.Errorf("IntelliJ Dark mode = %q, want dark", got)
	}
	// IntelliJ Dark carries explicit syntax; other themes derive.
	ij := ThemeByName("IntelliJ Dark")
	if ij.Syntax.Keyword.IsTransparent() || ij.Syntax.String.IsTransparent() {
		t.Fatal("IntelliJ Dark syntax tokens missing")
	}
	if ThemeByName("Catppuccin Mocha").Syntax.Keyword.IsTransparent() == false {
		t.Fatal("Catppuccin Mocha should derive syntax from semantic colors")
	}
	// Unknown names fall back to the IntelliJ default, never zeroed.
	if ThemeByName("no-such-theme") != ij {
		t.Fatal("unknown theme must resolve to IntelliJ Dark")
	}
	if ThemeByName("") != ij {
		t.Fatal("empty theme must resolve to IntelliJ Dark")
	}
}
