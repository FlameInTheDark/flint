package ui

import (
        "strings"
        "testing"

        "github.com/FlameInTheDark/go-gpui/app"
        "github.com/FlameInTheDark/go-gpui/elements"
        "github.com/FlameInTheDark/go-gpui/geometry"
        "github.com/FlameInTheDark/go-gpui/gpui"
        "github.com/FlameInTheDark/go-gpui/platform"
        "github.com/FlameInTheDark/go-gpui/platform/headless"
)

// TestIconSpritesBakeWithInk guards the prebaked-icon pipeline: every
// embedded icon source (Lucide glyphs, file-type shapes, devicon logos)
// must parse into sprites — NOT fall back to the Svg element — and its
// baked raster must contain real ink. The tree repaints one icon per
// file row per frame; a silently blank or unsupported icon would either
// vanish or put the SVG re-parse back on the hot path.
func TestIconSpritesBakeWithInk(t *testing.T) {
        t.Run("lucide", func(t *testing.T) {
                seen := map[string]bool{}
                for _, name := range toolbarIconNames {
                        if seen[name] {
                                continue
                        }
                        seen[name] = true
                        el := Icon(name, DefaultTheme().Text, 16)
                        assertSpriteInk(t, "lucide/"+name, el, 16)
                }
        })
        t.Run("file-shapes", func(t *testing.T) {
                seen := map[string]bool{}
                collect := func(m map[string]fileIconSpec) {
                        for _, spec := range m {
                                if !strings.HasPrefix(spec.shape, "logo:") {
                                        seen[spec.shape] = true
                                }
                        }
                }
                collect(fileTypeNames)
                collect(fileTypeExts)
                for key := range seen {
                        el := fileTypeSvgSize(fileIconSpec{shape: key, color: "#c678dd"}, 14)
                        assertSpriteInk(t, "shape/"+key, el, 14)
                }
        })
        t.Run("logos", func(t *testing.T) {
                for key := range logoSvg {
                        el := fileTypeSvgSize(fileIconSpec{shape: "logo:" + key}, 14)
                        assertSpriteInk(t, "logo/"+key, el, 14)
                }
        })
}

// assertSpriteInk checks that the element is a sprite (not the Svg
// fallback) whose baked raster carries visible pixels.
func assertSpriteInk(t *testing.T, name string, el interface{ }, size float32) {
        t.Helper()
        sprite, ok := el.(*IconSprite)
        if !ok {
                t.Errorf("%s: fell back to Svg (unsupported source)", name)
                return
        }
        img := sprite.slot.image(size, 1)
        if img == nil {
                t.Errorf("%s: bake returned nil", name)
                return
        }
        ink := 0
        b := img.Bounds()
        for y := b.Min.Y; y < b.Max.Y; y++ {
                for x := b.Min.X; x < b.Max.X; x++ {
                        if _, _, _, a := img.At(x, y).RGBA(); a > 0 {
                                ink++
                        }
                }
        }
        if ink < 4 {
                t.Errorf("%s: baked image has only %d ink pixels", name, ink)
        }
}

// TestIconSpritePaintsOnePolySprite renders a toolbar icon and asserts
// the scene carries exactly one polychrome sprite — the O(1) paint cost
// that replaced per-frame SVG parsing (the old Svg element painted N
// stroked paths per icon per frame).
func TestIconSpritePaintsOnePolySprite(t *testing.T) {
        a := gpui.NewApplication(headless.New(geometry.SizePixels(48, 48)))
        h, err := gpui.OpenWindow[struct{}](a, platform.WindowOptions{}, func(*gpui.Window, *app.Context[struct{}]) struct{} {
                return struct{}{}
        })
        if err != nil {
                t.Fatal(err)
        }
        w := h.Window
        for _, name := range []string{"search", "refresh-cw", "settings", "x", "folder", "play", "git-branch", "grip"} {
                icon := name
                w.SetRootView(h.View.ID(), func(*gpui.Window, *app.App) gpui.Element {
                        return elements.NewDiv().Flex().ItemsCenter().JustifyCenter().Child(Icon(icon, DefaultTheme().Text, 16))
                })
                w.Draw()
                scene := w.RenderedScene()
                if len(scene.PolySprites) != 1 {
                        t.Errorf("%s: painted %d poly sprites, want 1", icon, len(scene.PolySprites))
                }
                if len(scene.Paths) != 0 {
                        t.Errorf("%s: painted %d paths (should be zero on the sprite path)", icon, len(scene.Paths))
                }
        }
}

// TestIconSpriteFallbackKeepsSvgRendering verifies the safety valve: a
// source outside the supported subset still renders through the Svg
// element (an unsupported construct must never blank an icon).
func TestIconSpriteFallbackKeepsSvgRendering(t *testing.T) {
        src := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><defs><path id="s" d="M4 4h16v16H4Z" fill="#ff0000"/></defs><use href="#s"/></svg>`
        slot := iconSlotFor("test-fallback:"+src, func() string { return src })
        el := iconSpriteOrSvg(slot, 14)
        if _, ok := el.(*IconSprite); ok {
                t.Fatalf("use/defs source should fall back to Svg, got a sprite")
        }
        if !slot.broken {
                t.Fatalf("slot should be marked broken for unsupported source")
        }

        a := gpui.NewApplication(headless.New(geometry.SizePixels(48, 48)))
        h, err := gpui.OpenWindow[struct{}](a, platform.WindowOptions{}, func(*gpui.Window, *app.Context[struct{}]) struct{} {
                return struct{}{}
        })
        if err != nil {
                t.Fatal(err)
        }
        h.Window.SetRootView(h.View.ID(), func(*gpui.Window, *app.App) gpui.Element {
                return elements.NewDiv().Flex().ItemsCenter().JustifyCenter().Child(iconSpriteOrSvg(slot, 14))
        })
        h.Window.Draw()
        if got := len(h.Window.RenderedScene().Paths) + len(h.Window.RenderedScene().Quads); got < 1 {
                t.Fatalf("fallback painted %d primitives, want the gradient fill", got)
        }
}

// TestIconSpriteBakesPerScale guards the variant cache: the same icon at
// two scale factors bakes two distinct rasters (crisp HiDPI) and the
// second fetch hits the cache (same pointer).
func TestIconSpriteBakesPerScale(t *testing.T) {
        el := Icon("search", DefaultTheme().Text, 16)
        sprite, ok := el.(*IconSprite)
        if !ok {
                t.Fatal("fell back to Svg")
        }
        a := sprite.slot.image(16, 1)
        b := sprite.slot.image(16, 2)
        if a == nil || b == nil {
                t.Fatal("nil bake")
        }
        if a == b {
                t.Error("scale variants must bake distinct rasters")
        }
        if a.Bounds().Dx() != 16 || b.Bounds().Dx() != 32 {
                t.Errorf("bake dims: 1x=%d 2x=%d, want 16/32", a.Bounds().Dx(), b.Bounds().Dx())
        }
        if sprite.slot.image(16, 1) != a {
                t.Error("second fetch should hit the cache")
        }
}

// TestIconSlotParseTranslate guards the only transform the sources use
// (the python logo's translate) via its ops pipeline.
func TestIconSlotParseTranslate(t *testing.T) {
        if _, ty, ok := parseIconTranslate(`translate(0 10.26)`); !ok || ty != 10.26 {
                t.Errorf("translate parse: ty=%v ok=%v", ty, ok)
        }
        if _, _, ok := parseIconTranslate(`rotate(45)`); ok {
                t.Error("rotate must be rejected (falls back to Svg)")
        }
}

// TestIconColorParsing covers the color grammar of the icon sources.
func TestIconColorParsing(t *testing.T) {
        cases := map[string]bool{
                "#fff": true, "#c678dd": true, "#3776AB": true, "rgb(52,211,153)": true,
                "black": true, "white": true, "none": false, "": false, "url(#g)": false,
        }
        for in, want := range cases {
                if _, ok := parseIconColor(in); ok != want {
                        t.Errorf("parseIconColor(%q) ok=%v, want %v", in, ok, want)
                }
        }
        if c, _ := parseIconColor("#390d09"); c.ToRgb().R <= 0 {
                t.Error("#390d09 should have a red component")
        }
}

// TestIconPathDataParser exercises the path grammar corner cases the
// icon set actually contains (implicit repetition, glued negatives,
// arc flags without separators).
func TestIconPathDataParser(t *testing.T) {
        // M20 20 a(2,2)→(22,18) V8: three ops, the arc's endpoint carries the
        // glued-negative coordinates.
        ops := parseIconPathDataForTest("M20 20a2 2 0 0 0 2-2V8")
        if ops == nil {
                t.Fatal("parse failed")
        }
        if len(ops) != 3 || ops[0].cmd != 'M' || ops[1].cmd != 'A' || ops[2].cmd != 'L' {
                t.Fatalf("want M+A+L, got %d ops %v", len(ops), ops)
        }
        if ops[2].f[1] != 8 {
                t.Errorf("V8 should land y=8, got %v", ops[2].f[1])
        }
        if ops[1].f[5] != 22 || ops[1].f[6] != 18 { // 20+2, 20-2
                t.Errorf("arc endpoint = (%v,%v), want (22,18)", ops[1].f[5], ops[1].f[6])
        }
        if ops[1].f[0] != 2 || ops[1].f[1] != 2 {
                t.Errorf("arc radii = (%v,%v), want (2,2)", ops[1].f[0], ops[1].f[1])
        }

        // Relative moveto with implicit lineto: "m8 2 1.88 1.88" → M(8,2) L(9.88,3.88)
        ops = parseIconPathDataForTest("m8 2 1.88 1.88")
        if ops == nil || len(ops) != 2 || ops[0].cmd != 'M' || ops[1].cmd != 'L' {
                t.Fatalf("implicit lineto after moveto failed: %+v", ops)
        }
        if ops[1].f[0] < 9.87 || ops[1].f[0] > 9.89 {
                t.Errorf("implicit lineto x = %v, want ~9.88", ops[1].f[0])
        }

        // Unsupported command → nil (Svg fallback).
        if ops := parseIconPathDataForTest("M4 4X8 8"); ops != nil {
                t.Error("unknown command must fail the parse")
        }
}

func parseIconPathDataForTest(d string) []iconOp {
        p := &iconPathParser{d: d}
        return p.parse()
}

// TestIconSlotKeyStability guards the interning: the same (icon, color)
// pair must return the same slot across calls (the cache the whole
// system depends on).
func TestIconSlotKeyStability(t *testing.T) {
        a := Icon("folder", DefaultTheme().Sky, 14)
        b := Icon("folder", DefaultTheme().Sky, 16)
        sa, _ := a.(*IconSprite)
        sb, _ := b.(*IconSprite)
        if sa.slot != sb.slot {
                t.Error("same icon+color must share one slot")
        }
        c := Icon("folder", DefaultTheme().Red, 14)
        sc, _ := c.(*IconSprite)
        if sc.slot == sa.slot {
                t.Error("different colors must not share a slot")
        }
}

var _ = strings.TrimSpace
