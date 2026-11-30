package ui

import (
        "fmt"
        "image"
        "math"
        "strconv"
        "strings"
        "sync"

        gc "github.com/FlameInTheDark/go-gpui/color"
        "github.com/FlameInTheDark/go-gpui/elements"
        "github.com/FlameInTheDark/go-gpui/geometry"
        "github.com/FlameInTheDark/go-gpui/gpui"
        "github.com/FlameInTheDark/go-gpui/render"
        "github.com/FlameInTheDark/go-gpui/style"
)

// Prebaked icon sprites.
//
// Icons used to be Svg elements, and go-gpui's Svg.Paint re-parses the
// SVG source string and rebuilds the stroke geometry on EVERY paint of
// EVERY icon, every frame. The project tree alone repaints ~200 icons
// per frame (chevrons, folder glyphs, file-type logos — each a dozen-plus
// path segments, stroke-outlined and uploaded through the GPU path-tile
// pipeline); a large expanded folder spent more of the frame budget on
// icon parsing than on everything else combined, which is why scrolling
// got jittery and the FPS readout collapsed the moment a big folder
// opened.
//
// Each icon is now baked ONCE per (source, size, scale factor) into an
// *image.RGBA through the render package's own rasterizer — the same
// path-coverage math the Svg element paints with, so the pixels match —
// and painted every frame as a single atlas-cached polychrome sprite:
// one instanced quad, zero parsing, zero stroke outlining, zero
// per-frame uploads after the first paint. Sources outside the supported
// SVG subset fall back to the Svg element, so nothing renders blank.

// ---------------------------------------------------------------------------
// Element
// ---------------------------------------------------------------------------

// IconSprite paints a prebaked icon raster through the image atlas. It
// mirrors elements.Svg's element contract with the builder surface the
// icon call sites chain (W/H/FlexShrink).
type IconSprite struct {
        st   *style.StyleRefinement
        slot *iconSlot
        size float32 // logical px (the baked variant is keyed on it)
}

// NewIconSprite wraps a parsed icon slot at a logical size.
func NewIconSprite(slot *iconSlot, size float32) *IconSprite {
        return &IconSprite{st: style.NewStyleRefinement(), slot: slot, size: size}
}

// StyleRef returns the refinement.
func (e *IconSprite) StyleRef() *style.StyleRefinement { return e.st }

// ElementID implements Element.
func (e *IconSprite) ElementID() gpui.ElementId { return gpui.ElementId{} }

// RequestLayout implements Element.
func (e *IconSprite) RequestLayout(w *gpui.Window) {
        st := style.DefaultStyle()
        st.Refine(e.st)
        w.RequestLayout(st, nil)
}

// Prepaint implements Element.
func (e *IconSprite) Prepaint(w *gpui.Window, bounds geometry.Bounds[geometry.Pixels]) {}

// Paint implements Element: one atlas-cached polychrome sprite.
//
// The quad is snapped to whole device pixels and sized to the baked tile
// exactly (tile 18 → quad 18 device px). A fractional quad (14 logical at
// 1.25× = 17.5 px) would bilinearly resample the tile, softening every
// thin stroke; 1:1 sampling keeps the bake's crisp pixels AND keeps the
// raster stable for color-exact verification.
func (e *IconSprite) Paint(w *gpui.Window) {
        bounds := w.ElementBounds(e)
        if bounds.Size.Width.AsF32() <= 0 || bounds.Size.Height.AsF32() <= 0 {
                return
        }
        s := w.ScaleFactor()
        img := e.slot.image(e.size, s)
        if img == nil {
                return
        }
        b := img.Bounds()
        ox := float32(math.Floor(float64(bounds.Origin.X.AsF32()*s))) / s
        oy := float32(math.Floor(float64(bounds.Origin.Y.AsF32()*s))) / s
        quad := geometry.Bounds[geometry.Pixels]{
                Origin: geometry.Point[geometry.Pixels]{X: geometry.Px(ox), Y: geometry.Px(oy)},
                Size: geometry.Size[geometry.Pixels]{
                        Width:  geometry.Px(float32(b.Dx()) / s),
                        Height: geometry.Px(float32(b.Dy()) / s),
                },
        }
        w.PaintImage(quad, geometry.ZeroCornersAbsolute().ToPixels(w.RemSize()), img, false)
}

// W sets the width (builder surface).
func (e *IconSprite) W(l geometry.Length) *IconSprite { e.st.W(l); return e }

// H sets the height (builder surface).
func (e *IconSprite) H(l geometry.Length) *IconSprite { e.st.H(l); return e }

// FlexShrink sets flex shrink (builder surface).
func (e *IconSprite) FlexShrink(v float32) *IconSprite { e.st.SetFlexShrink(v); return e }

// ---------------------------------------------------------------------------
// Slot cache
// ---------------------------------------------------------------------------

// iconVariant quantizes a bake request: sizes to half pixels, scale
// factors to eighths, so float noise cannot fan out the cache.
type iconVariant struct {
        size  uint32
        scale uint32
}

func iconVariantOf(size, scale float32) iconVariant {
        if size < 1 {
                size = 1
        }
        if scale < 1 {
                scale = 1
        }
        return iconVariant{size: uint32(size*2 + 0.5), scale: uint32(scale*8 + 0.5)}
}

// iconSlot is one icon source (color baked in): parsed once, rasterized
// once per variant, then served from memory forever.
type iconSlot struct {
        src string // the full SVG source (parse input and Svg-fallback payload)

        once   sync.Once
        specs  []iconPaintSpec // nil when unsupported → the Svg element fallback
        vbW    float32
        vbH    float32
        broken bool

        mu   sync.Mutex
        imgs map[iconVariant]*image.RGBA
}

var iconSlots sync.Map // string -> *iconSlot

// iconSlotFor interns the slot for a cache key, building and parsing the
// SVG source on first use. build must be deterministic for the key.
func iconSlotFor(key string, build func() string) *iconSlot {
        if v, ok := iconSlots.Load(key); ok {
                return v.(*iconSlot)
        }
        stored, loaded := iconSlots.LoadOrStore(key, &iconSlot{imgs: map[iconVariant]*image.RGBA{}})
        s := stored.(*iconSlot)
        if !loaded {
                s.src = build()
                s.once.Do(func() { s.parse() })
        }
        return s
}

// image returns the baked raster for a (size, scale) request, baking it
// on first use. nil when the source is unsupported (callers fall back to
// the Svg element) or bakes nothing.
func (s *iconSlot) image(size, scale float32) *image.RGBA {
        if s.broken {
                return nil
        }
        v := iconVariantOf(size, scale)
        s.mu.Lock()
        img, ok := s.imgs[v]
        s.mu.Unlock()
        if ok {
                return img
        }
        img = s.bake(v)
        if img == nil {
                return nil
        }
        s.mu.Lock()
        if existing, ok := s.imgs[v]; ok {
                img = existing // concurrent bake: first writer wins
        } else {
                s.imgs[v] = img
        }
        s.mu.Unlock()
        return img
}

// ---------------------------------------------------------------------------
// Parsed representation
// ---------------------------------------------------------------------------

// iconOp is one path command in viewBox space (absolute; relative forms
// are resolved during parsing).
type iconOp struct {
        cmd byte // 'M','L','C','Q','A','Z','O'(circle),'E'(ellipse)
        f   [7]float32
}

// iconPaintSpec is one paintable shape: geometry in viewBox units, its
// color, and whether it strokes (vs fills).
type iconPaintSpec struct {
        ops     []iconOp
        color   gc.Hsla
        stroke  bool
        width   float32 // stroke width in viewBox units
        evenOdd bool
}

// parseIconAttrs carries inheritable presentation attributes through the
// element walk (the root <svg> attrs seed the defaults).
type parseIconAttrs struct {
        fill       string
        stroke     string
        strokeW    string
        opacity    string
        strokeOpac string
        fillOpac   string
        fillRule   string
        tx, ty     float32 // accumulated translate()
}

// parse materializes specs from the source. Any unsupported construct
// marks the slot broken; the caller then renders the Svg element instead.
func (s *iconSlot) parse() {
        nodes := scanIconTags(s.src)
        if len(nodes) != 1 || nodes[0].name != "svg" {
                s.broken = true
                return
        }
        root := nodes[0]
        vb := parseIconFloats(root.attrs["viewBox"])
        if len(vb) != 4 || vb[2] <= 0 || vb[3] <= 0 {
                s.broken = true
                return
        }
        s.vbW, s.vbH = vb[2], vb[3]

        attrs := parseIconAttrs{fill: "none"}
        if v, ok := root.attrs["fill"]; ok {
                attrs.fill = v
        }
        if v, ok := root.attrs["stroke"]; ok {
                attrs.stroke = v
        }
        if v, ok := root.attrs["stroke-width"]; ok {
                attrs.strokeW = v
        }
        if v, ok := root.attrs["stroke-opacity"]; ok {
                attrs.strokeOpac = v
        }
        if v, ok := root.attrs["opacity"]; ok {
                attrs.opacity = v
        }
        if v, ok := root.attrs["fill-rule"]; ok {
                attrs.fillRule = v
        }

        var walk func(n *iconTag, attrs parseIconAttrs)
        walk = func(n *iconTag, attrs parseIconAttrs) {
                child := attrs
                if v, ok := n.attrs["fill"]; ok {
                        child.fill = v
                }
                if v, ok := n.attrs["stroke"]; ok {
                        child.stroke = v
                }
                if v, ok := n.attrs["stroke-width"]; ok {
                        child.strokeW = v
                }
                if v, ok := n.attrs["stroke-opacity"]; ok {
                        child.strokeOpac = v
                }
                if v, ok := n.attrs["fill-opacity"]; ok {
                        child.fillOpac = v
                }
                if v, ok := n.attrs["opacity"]; ok {
                        child.opacity = v
                }
                if v, ok := n.attrs["fill-rule"]; ok {
                        child.fillRule = v
                }
                if t, ok := n.attrs["transform"]; ok {
                        if tx, ty, ok := parseIconTranslate(t); ok {
                                child.tx += tx
                                child.ty += ty
                        } else {
                                s.broken = true // unsupported transform
                                return
                        }
                }
                switch n.name {
                case "g":
                        for _, c := range n.children {
                                walk(c, child)
                        }
                case "path":
                        parseIconPathData(n.attrs["d"], child, &s.specs)
                case "rect":
                        parseIconRect(n, child, &s.specs)
                case "circle":
                        parseIconCircle(n, child, &s.specs)
                case "ellipse":
                        parseIconEllipse(n, child, &s.specs)
                case "line":
                        parseIconLine(n, child, &s.specs)
                case "polygon":
                        parseIconPolygon(n, child, &s.specs, true)
                case "polyline":
                        parseIconPolygon(n, child, &s.specs, false)
                case "svg":
                        // nested svg is not used by the icon sources
                        s.broken = true
                default:
                        s.broken = true // unknown element → Svg fallback
                }
        }
        for _, c := range root.children {
                if s.broken {
                        break
                }
                walk(c, attrs)
        }
        if s.broken || len(s.specs) == 0 {
                s.broken = true
                s.specs = nil
        }
}

// iconStrokeColor resolves the stroke color; false means "no stroke".
func iconStrokeColor(attrs parseIconAttrs) (gc.Hsla, bool) {
        v := attrs.stroke
        if v == "" || v == "none" {
                return gc.Hsla{}, false
        }
        c, ok := parseIconColor(v)
        if !ok {
                return gc.Hsla{}, false
        }
        if a := attrs.strokeOpac; a != "" {
                if f, err := strconv.ParseFloat(a, 32); err == nil {
                        c = c.Alpha(c.A * float32(f))
                }
        }
        return c, true
}

// iconFillColor resolves the fill color; false means "no fill".
func iconFillColor(attrs parseIconAttrs) (gc.Hsla, bool) {
        v := attrs.fill
        if v == "" || v == "none" {
                return gc.Hsla{}, false
        }
        c, ok := parseIconColor(v)
        if !ok {
                return gc.Hsla{}, false
        }
        if a := attrs.fillOpac; a != "" {
                if f, err := strconv.ParseFloat(a, 32); err == nil {
                        c = c.Alpha(c.A * float32(f))
                }
        }
        return c, true
}

// iconOpacity multiplies a color by the inherited opacity attr.
func iconOpacity(attrs parseIconAttrs, c gc.Hsla) gc.Hsla {
        if a := attrs.opacity; a != "" {
                if f, err := strconv.ParseFloat(a, 32); err == nil {
                        return c.Alpha(c.A * float32(f))
                }
        }
        return c
}

// iconStrokeWidth resolves the stroke width attr (viewBox units).
func iconStrokeWidth(attrs parseIconAttrs) float32 {
        if v := attrs.strokeW; v != "" {
                if f, err := strconv.ParseFloat(v, 32); err == nil && f > 0 {
                        return float32(f)
                }
        }
        return 1
}

// ---------------------------------------------------------------------------
// Shape parsing → ops
// ---------------------------------------------------------------------------

// appendIconSpec adds a shape spec (no-op for empty geometry).
func appendIconSpec(specs *[]iconPaintSpec, ops []iconOp, color gc.Hsla, stroke bool, width float32, evenOdd bool) {
        if len(ops) == 0 {
                return
        }
        *specs = append(*specs, iconPaintSpec{ops: ops, color: color, stroke: stroke, width: width, evenOdd: evenOdd})
}

// iconFinishShape resolves the paint (fill then stroke, the SVG paint
// order) for shape ops and appends the specs.
func iconFinishShape(ops []iconOp, attrs parseIconAttrs, specs *[]iconPaintSpec) {
        if c, ok := iconFillColor(attrs); ok {
                appendIconSpec(specs, ops, iconOpacity(attrs, c), false, 0, attrs.fillRule == "evenodd")
        }
        if c, ok := iconStrokeColor(attrs); ok {
                appendIconSpec(specs, ops, iconOpacity(attrs, c), true, iconStrokeWidth(attrs), false)
        }
}

func parseIconRect(n *iconTag, attrs parseIconAttrs, specs *[]iconPaintSpec) {
        f := parseIconAttrFloats(n.attrs, "x", "y", "width", "height")
        if len(f) != 4 || f[2] <= 0 || f[3] <= 0 {
                return
        }
        x, y, w, h := f[0]+attrs.tx, f[1]+attrs.ty, f[2], f[3]
        r := float32(0)
        if rx := parseIconFloats(n.attrs["rx"]); len(rx) == 1 {
                r = rx[0]
        }
        r = min(min(r, w/2), h/2)
        var ops []iconOp
        if r > 0 {
                ops = []iconOp{
                        {'M', [7]float32{x + r, y, 0, 0, 0, 0, 0}},
                        {'L', [7]float32{x + w - r, y, 0, 0, 0, 0, 0}},
                        {'Q', [7]float32{x + w, y, x + w, y + r, 0, 0, 0}},
                        {'L', [7]float32{x + w, y + h - r, 0, 0, 0, 0, 0}},
                        {'Q', [7]float32{x + w, y + h, x + w - r, y + h, 0, 0, 0}},
                        {'L', [7]float32{x + r, y + h, 0, 0, 0, 0, 0}},
                        {'Q', [7]float32{x, y + h, x, y + h - r, 0, 0, 0}},
                        {'L', [7]float32{x, y + r, 0, 0, 0, 0, 0}},
                        {'Q', [7]float32{x, y, x + r, y, 0, 0, 0}},
                        {'Z', [7]float32{}},
                }
        } else {
                ops = []iconOp{
                        {'M', [7]float32{x, y, 0, 0, 0, 0, 0}},
                        {'L', [7]float32{x + w, y, 0, 0, 0, 0, 0}},
                        {'L', [7]float32{x + w, y + h, 0, 0, 0, 0, 0}},
                        {'L', [7]float32{x, y + h, 0, 0, 0, 0, 0}},
                        {'Z', [7]float32{}},
                }
        }
        iconFinishShape(ops, attrs, specs)
}

func parseIconCircle(n *iconTag, attrs parseIconAttrs, specs *[]iconPaintSpec) {
        f := parseIconAttrFloats(n.attrs, "cx", "cy", "r")
        if len(f) != 3 || f[2] <= 0 {
                return
        }
        ops := []iconOp{{'O', [7]float32{f[0] + attrs.tx, f[1] + attrs.ty, f[2], 0, 0, 0, 0}}}
        iconFinishShape(ops, attrs, specs)
}

func parseIconEllipse(n *iconTag, attrs parseIconAttrs, specs *[]iconPaintSpec) {
        f := parseIconAttrFloats(n.attrs, "cx", "cy", "rx", "ry")
        if len(f) != 4 || f[2] <= 0 || f[3] <= 0 {
                return
        }
        ops := []iconOp{{'E', [7]float32{f[0] + attrs.tx, f[1] + attrs.ty, f[2], f[3], 0, 0, 0}}}
        iconFinishShape(ops, attrs, specs)
}

func parseIconLine(n *iconTag, attrs parseIconAttrs, specs *[]iconPaintSpec) {
        f := parseIconAttrFloats(n.attrs, "x1", "y1", "x2", "y2")
        if len(f) != 4 {
                return
        }
        ops := []iconOp{
                {'M', [7]float32{f[0] + attrs.tx, f[1] + attrs.ty, 0, 0, 0, 0, 0}},
                {'L', [7]float32{f[2] + attrs.tx, f[3] + attrs.ty, 0, 0, 0, 0, 0}},
        }
        iconFinishShape(ops, attrs, specs)
}

func parseIconPolygon(n *iconTag, attrs parseIconAttrs, specs *[]iconPaintSpec, closed bool) {
        pts := parseIconFloats(n.attrs["points"])
        if len(pts) < 4 {
                return
        }
        ops := make([]iconOp, 0, len(pts)/2+1)
        ops = append(ops, iconOp{'M', [7]float32{pts[0] + attrs.tx, pts[1] + attrs.ty, 0, 0, 0, 0, 0}})
        for i := 2; i+1 < len(pts); i += 2 {
                ops = append(ops, iconOp{'L', [7]float32{pts[i] + attrs.tx, pts[i+1] + attrs.ty, 0, 0, 0, 0, 0}})
        }
        if closed {
                ops = append(ops, iconOp{'Z', [7]float32{}})
        }
        iconFinishShape(ops, attrs, specs)
}

// parseIconPathData parses the SVG path grammar subset (M/L/H/V/C/S/Q/T/
// A/Z in both cases, implicit command repetition, glued numbers) into
// absolute ops in viewBox space, then appends the shape's specs.
func parseIconPathData(d string, attrs parseIconAttrs, specs *[]iconPaintSpec) {
        if strings.TrimSpace(d) == "" {
                return
        }
        p := &iconPathParser{d: d, tx: attrs.tx, ty: attrs.ty}
        ops := p.parse()
        if ops == nil {
                return
        }
        iconFinishShape(ops, attrs, specs)
}

// iconPathParser turns one path's `d` attribute into absolute ops.
type iconPathParser struct {
        d      string
        i      int
        tx, ty float32

        cur   [2]float32 // current point (absolute user units)
        start [2]float32 // current subpath start

        ops  []iconOp
        prev [2]float32 // previous cubic/quad control point (for S/T)
}

func (p *iconPathParser) skipSpace() {
        for p.i < len(p.d) {
                c := p.d[p.i]
                if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' {
                        p.i++
                        continue
                }
                return
        }
}

// nextNumber parses one SVG number (handles glued forms like "2-2" and
// "1.5.5"); ok=false at a non-number position.
func (p *iconPathParser) nextNumber() (float32, bool) {
        p.skipSpace()
        if p.i >= len(p.d) {
                return 0, false
        }
        start := p.i
        if p.d[p.i] == '+' || p.d[p.i] == '-' {
                p.i++
        }
        digits := false
        for p.i < len(p.d) && p.d[p.i] >= '0' && p.d[p.i] <= '9' {
                p.i++
                digits = true
        }
        if p.i < len(p.d) && p.d[p.i] == '.' {
                p.i++
                for p.i < len(p.d) && p.d[p.i] >= '0' && p.d[p.i] <= '9' {
                        p.i++
                        digits = true
                }
        }
        if !digits {
                p.i = start
                return 0, false
        }
        f, err := strconv.ParseFloat(p.d[start:p.i], 32)
        if err != nil {
                p.i = start
                return 0, false
        }
        return float32(f), true
}

// nextFlag parses an arc flag (0 or 1).
func (p *iconPathParser) nextFlag() (bool, bool) {
        p.skipSpace()
        if p.i >= len(p.d) {
                return false, false
        }
        switch p.d[p.i] {
        case '0':
                p.i++
                return false, true
        case '1':
                p.i++
                return true, true
        }
        return false, false
}

// parse runs the command loop. nil means the grammar left the subset.
func (p *iconPathParser) parse() []iconOp {
        cmd := byte(0)
        for {
                p.skipSpace()
                if p.i >= len(p.d) {
                        break
                }
                c := p.d[p.i]
                if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' {
                        cmd = c
                        p.i++
                } else if cmd == 0 {
                        return nil // numbers before any command
                }
                rel := cmd >= 'a' && cmd <= 'z'
                switch cmd | 0x20 {
                case 'm':
                        if !p.moveTo(rel) {
                                return nil
                        }
                        // Implicit repetition: coordinate pairs after the first are
                        // line-tos with the moveto's relativity.
                        if rel {
                                cmd = 'l'
                        } else {
                                cmd = 'L'
                        }
                case 'l':
                        if !p.lineTo(rel) {
                                return nil
                        }
                case 'h':
                        if !p.hLineTo(rel) {
                                return nil
                        }
                case 'v':
                        if !p.vLineTo(rel) {
                                return nil
                        }
                case 'c':
                        if !p.cubicTo(rel) {
                                return nil
                        }
                case 's':
                        if !p.shortCubic(rel) {
                                return nil
                        }
                case 'q':
                        if !p.quadTo(rel) {
                                return nil
                        }
                case 't':
                        if !p.shortQuad(rel) {
                                return nil
                        }
                case 'a':
                        if !p.arcTo(rel) {
                                return nil
                        }
                case 'z':
                        p.closeSubpath()
                default:
                        return nil
                }
        }
        if len(p.ops) == 0 {
                return nil
        }
        return p.ops
}

func (p *iconPathParser) moveTo(rel bool) bool {
        x, ok := p.nextNumber()
        if !ok {
                return false
        }
        y, ok := p.nextNumber()
        if !ok {
                return false
        }
        if rel {
                x += p.cur[0]
                y += p.cur[1]
        }
        p.cur = [2]float32{x, y}
        p.start = p.cur
        p.ops = append(p.ops, iconOp{'M', [7]float32{x + p.tx, y + p.ty, 0, 0, 0, 0, 0}})
        return true
}

func (p *iconPathParser) lineTo(rel bool) bool {
        x, ok := p.nextNumber()
        if !ok {
                return false
        }
        y, ok := p.nextNumber()
        if !ok {
                return false
        }
        if rel {
                x += p.cur[0]
                y += p.cur[1]
        }
        p.cur = [2]float32{x, y}
        p.ops = append(p.ops, iconOp{'L', [7]float32{x + p.tx, y + p.ty, 0, 0, 0, 0, 0}})
        return true
}

func (p *iconPathParser) hLineTo(rel bool) bool {
        x, ok := p.nextNumber()
        if !ok {
                return false
        }
        if rel {
                x += p.cur[0]
        }
        p.cur = [2]float32{x, p.cur[1]}
        p.ops = append(p.ops, iconOp{'L', [7]float32{x + p.tx, p.cur[1] + p.ty, 0, 0, 0, 0, 0}})
        return true
}

func (p *iconPathParser) vLineTo(rel bool) bool {
        y, ok := p.nextNumber()
        if !ok {
                return false
        }
        if rel {
                y += p.cur[1]
        }
        p.cur = [2]float32{p.cur[0], y}
        p.ops = append(p.ops, iconOp{'L', [7]float32{p.cur[0] + p.tx, y + p.ty, 0, 0, 0, 0, 0}})
        return true
}

func (p *iconPathParser) cubicTo(rel bool) bool {
        var f [6]float32
        for i := 0; i < 6; i++ {
                v, ok := p.nextNumber()
                if !ok {
                        return false
                }
                f[i] = v
        }
        if rel {
                f[0] += p.cur[0]
                f[1] += p.cur[1]
                f[2] += p.cur[0]
                f[3] += p.cur[1]
                f[4] += p.cur[0]
                f[5] += p.cur[1]
        }
        p.prev = [2]float32{f[2], f[3]}
        p.cur = [2]float32{f[4], f[5]}
        p.ops = append(p.ops, iconOp{'C', [7]float32{
                f[0] + p.tx, f[1] + p.ty, f[2] + p.tx, f[3] + p.ty, f[4] + p.tx, f[5] + p.ty, 0}})
        return true
}

func (p *iconPathParser) shortCubic(rel bool) bool {
        var f [4]float32
        for i := 0; i < 4; i++ {
                v, ok := p.nextNumber()
                if !ok {
                        return false
                }
                f[i] = v
        }
        // Reflected control: mirror the previous cubic's second control.
        c1x, c1y := 2*p.cur[0]-p.prev[0], 2*p.cur[1]-p.prev[1]
        if rel {
                f[0] += p.cur[0]
                f[1] += p.cur[1]
                f[2] += p.cur[0]
                f[3] += p.cur[1]
        }
        p.prev = [2]float32{c1x, c1y}
        p.cur = [2]float32{f[2], f[3]}
        p.ops = append(p.ops, iconOp{'C', [7]float32{
                c1x + p.tx, c1y + p.ty, f[0] + p.tx, f[1] + p.ty, f[2] + p.tx, f[3] + p.ty, 0}})
        return true
}

func (p *iconPathParser) quadTo(rel bool) bool {
        var f [4]float32
        for i := 0; i < 4; i++ {
                v, ok := p.nextNumber()
                if !ok {
                        return false
                }
                f[i] = v
        }
        if rel {
                f[0] += p.cur[0]
                f[1] += p.cur[1]
                f[2] += p.cur[0]
                f[3] += p.cur[1]
        }
        p.prev = [2]float32{f[0], f[1]}
        p.cur = [2]float32{f[2], f[3]}
        p.ops = append(p.ops, iconOp{'Q', [7]float32{
                f[0] + p.tx, f[1] + p.ty, f[2] + p.tx, f[3] + p.ty, 0, 0, 0}})
        return true
}

func (p *iconPathParser) shortQuad(rel bool) bool {
        var f [2]float32
        for i := 0; i < 2; i++ {
                v, ok := p.nextNumber()
                if !ok {
                        return false
                }
                f[i] = v
        }
        cx, cy := 2*p.cur[0]-p.prev[0], 2*p.cur[1]-p.prev[1]
        if rel {
                f[0] += p.cur[0]
                f[1] += p.cur[1]
        }
        p.prev = [2]float32{cx, cy}
        p.cur = [2]float32{f[0], f[1]}
        p.ops = append(p.ops, iconOp{'Q', [7]float32{cx + p.tx, cy + p.ty, f[0] + p.tx, f[1] + p.ty, 0, 0, 0}})
        return true
}

// arcTo parses "rx ry xRot largeArc sweep x y" — three numbers, two
// flags, then the endpoint. The radii never translate; only the
// endpoint does.
func (p *iconPathParser) arcTo(rel bool) bool {
        var f [7]float32
        for i := 0; i < 3; i++ { // rx, ry, x-axis-rotation
                v, ok := p.nextNumber()
                if !ok {
                        return false
                }
                f[i] = v
        }
        large, ok1 := p.nextFlag()
        sweep, ok2 := p.nextFlag()
        if !ok1 || !ok2 {
                return false
        }
        x, ok := p.nextNumber()
        if !ok {
                return false
        }
        y, ok := p.nextNumber()
        if !ok {
                return false
        }
        if rel {
                x += p.cur[0]
                y += p.cur[1]
        }
        p.cur = [2]float32{x, y}
        if large {
                f[3] = 1
        }
        if sweep {
                f[4] = 1
        }
        f[5] = x + p.tx
        f[6] = y + p.ty
        p.ops = append(p.ops, iconOp{'A', f})
        return true
}

func (p *iconPathParser) closeSubpath() {
        p.cur = p.start
        p.ops = append(p.ops, iconOp{'Z', [7]float32{}})
}

// ---------------------------------------------------------------------------
// Bake
// ---------------------------------------------------------------------------

// bake rasterizes the parsed specs into a device-pixel RGBA for one
// variant, mapping the viewBox onto the full square image exactly like
// the Svg element maps it onto its bounds.
func (s *iconSlot) bake(v iconVariant) *image.RGBA {
        size := float32(v.size) / 2
        scale := float32(v.scale) / 8
        dim := int(math.Round(float64(size * scale)))
        if dim < 1 {
                dim = 1
        }
        if dim > 512 {
                return nil // paranoia: never bake absurd sizes
        }
        sx := float32(dim) / s.vbW
        sy := float32(dim) / s.vbH

        scene := &render.Scene{}
        for _, spec := range s.specs {
                b := render.NewPathBuilder()
                // The current point in baked (device) coordinates. Arcs need it:
                // an SVG endpoint arc is defined by its start and end, and the
                // builder's own current point is not readable.
                cur := geometry.Point[float32]{}
                for _, op := range spec.ops {
                        switch op.cmd {
                        case 'M':
                                cur = geometry.Point[float32]{X: op.f[0] * sx, Y: op.f[1] * sy}
                                b.MoveTo(cur)
                        case 'L':
                                cur = geometry.Point[float32]{X: op.f[0] * sx, Y: op.f[1] * sy}
                                b.LineTo(cur)
                        case 'C':
                                b.CubicTo(
                                        geometry.Point[float32]{X: op.f[0] * sx, Y: op.f[1] * sy},
                                        geometry.Point[float32]{X: op.f[2] * sx, Y: op.f[3] * sy},
                                        geometry.Point[float32]{X: op.f[4] * sx, Y: op.f[5] * sy})
                                cur = geometry.Point[float32]{X: op.f[4] * sx, Y: op.f[5] * sy}
                        case 'Q':
                                b.QuadTo(
                                        geometry.Point[float32]{X: op.f[0] * sx, Y: op.f[1] * sy},
                                        geometry.Point[float32]{X: op.f[2] * sx, Y: op.f[3] * sy})
                                cur = geometry.Point[float32]{X: op.f[2] * sx, Y: op.f[3] * sy}
                        case 'A':
                                // Feed the builder cubics, not b.ArcTo: the
                                // builder's own arc conversion over-tessellates
                                // each sweep into hundreds of tiny quads and
                                // the stroker spirals on segments that dense —
                                // every arc-bearing icon (history, git-branch,
                                // bug, gauge, refresh…) baked as a tangled
                                // knot. SVGArcCubics emits at most one cubic
                                // per 90 degrees — the same route the Svg
                                // element's painter takes, whose pixels are
                                // correct.
                                to := geometry.Point[float32]{X: op.f[5] * sx, Y: op.f[6] * sy}
                                if cur != to {
                                        render.SVGArcCubics(cur,
                                                geometry.Size[float32]{Width: op.f[0] * sx, Height: op.f[1] * sy},
                                                op.f[2], op.f[3] != 0, op.f[4] != 0, to, b.CubicTo)
                                }
                                cur = to
                        case 'Z':
                                b.Close()
                        case 'O':
                                b.AddCircle(
                                        geometry.Point[float32]{X: op.f[0] * sx, Y: op.f[1] * sy}, op.f[2]*min(sx, sy))
                        case 'E':
                                b.AddEllipse(
                                        geometry.Point[float32]{X: op.f[0] * sx, Y: op.f[1] * sy}, op.f[2]*sx, op.f[3]*sy)
                        }
                }
                var path *render.Path
                var ok bool
                if spec.stroke {
                        width := spec.width * (sx + sy) / 2
                        if width < 1 {
                                width = 1 // keep hairlines visible at small sizes
                        }
                        b.Stroke(width)
                        path, ok = b.Build()
                } else if spec.evenOdd {
                        path, ok = b.BuildEvenOdd()
                } else {
                        path, ok = b.Build()
                }
                if !ok {
                        continue
                }
                scene.InsertPath(render.PaintedPath{
                        Path: path,
                        Bounds: geometry.Bounds[geometry.ScaledPixels]{
                                Origin: geometry.Point[geometry.ScaledPixels]{X: 0, Y: 0},
                                Size: geometry.Size[geometry.ScaledPixels]{
                                        Width:  geometry.ScaledPx(float32(dim)),
                                        Height: geometry.ScaledPx(float32(dim)),
                                },
                        },
                        ContentMask: render.FullContentMask(),
                        Color:       gc.SolidBackground(spec.color),
                })
        }
        if scene.IsEmpty() {
                return nil
        }
        scene.Finish()
        raster := render.NewRasterizer(dim, dim, nil)
        raster.Clear()
        raster.PaintScene(scene)
        img := raster.Image()
        if img.Width != dim || img.Height != dim || len(img.Pixels) == 0 {
                return nil
        }
        return gpui.ImageToRGBA(img)
}

// ---------------------------------------------------------------------------
// Small scanning helpers
// ---------------------------------------------------------------------------

// iconTag is one parsed element of the tiny SVG subset.
type iconTag struct {
        name     string
        attrs    map[string]string
        children []*iconTag
}

// scanIconTags splits the source into an element tree. The icon sources
// are single-rooted <svg> documents without comments or CDATA; anything
// malformed simply fails the single-root check and falls back to Svg.
func scanIconTags(src string) []*iconTag {
        var roots []*iconTag
        var stack []*iconTag
        i := 0
        for i < len(src) {
                lt := strings.IndexByte(src[i:], '<')
                if lt < 0 {
                        break
                }
                i += lt
                gt := strings.IndexByte(src[i:], '>')
                if gt < 0 {
                        break
                }
                tag := strings.TrimSpace(src[i+1 : i+gt])
                i += gt + 1
                if tag == "" || strings.HasPrefix(tag, "?") || strings.HasPrefix(tag, "!") {
                        continue
                }
                if strings.HasPrefix(tag, "/") {
                        // Closing tag: pop the stack (well-formed sources only).
                        if len(stack) > 0 {
                                stack = stack[:len(stack)-1]
                        }
                        continue
                }
                selfClosing := strings.HasSuffix(tag, "/")
                tag = strings.TrimRight(tag, "/")
                nameEnd := strings.IndexAny(tag, " \t\n\r")
                name, attrSrc := tag, ""
                if nameEnd > 0 {
                        name, attrSrc = tag[:nameEnd], tag[nameEnd:]
                }
                node := &iconTag{name: name, attrs: map[string]string{}}
                for _, kv := range scanIconAttrs(attrSrc) {
                        node.attrs[kv[0]] = kv[1]
                }
                if len(stack) > 0 {
                        parent := stack[len(stack)-1]
                        parent.children = append(parent.children, node)
                } else {
                        roots = append(roots, node)
                }
                if !selfClosing {
                        stack = append(stack, node)
                }
        }
        return roots
}

// scanIconAttrs splits an attribute string into key/value pairs.
func scanIconAttrs(src string) [][2]string {
        var out [][2]string
        i := 0
        for i < len(src) {
                for i < len(src) && (src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r') {
                        i++
                }
                if i >= len(src) {
                        break
                }
                eq := strings.IndexByte(src[i:], '=')
                if eq < 0 {
                        break
                }
                key := strings.TrimSpace(src[i : i+eq])
                i += eq + 1
                for i < len(src) && (src[i] == ' ' || src[i] == '\t') {
                        i++
                }
                if i >= len(src) {
                        break
                }
                quote := src[i]
                if quote != '"' && quote != '\'' {
                        // Unquoted value: up to whitespace.
                        end := i
                        for end < len(src) && src[end] != ' ' && src[end] != '\t' && src[end] != '\n' && src[end] != '\r' {
                                end++
                        }
                        if key != "" {
                                out = append(out, [2]string{key, src[i:end]})
                        }
                        i = end
                        continue
                }
                end := strings.IndexByte(src[i+1:], quote)
                if end < 0 {
                        break
                }
                if key != "" {
                        out = append(out, [2]string{key, src[i+1 : i+1+end]})
                }
                i += end + 2
        }
        return out
}

// parseIconFloats parses a whitespace/comma-separated float list.
func parseIconFloats(s string) []float32 {
        if s == "" {
                return nil
        }
        parts := strings.FieldsFunc(s, func(r rune) bool {
                return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ','
        })
        out := make([]float32, 0, len(parts))
        for _, p := range parts {
                if f, err := strconv.ParseFloat(p, 32); err == nil {
                        out = append(out, float32(f))
                }
        }
        return out
}

// parseIconAttrFloats reads named attributes as floats (missing → 0,
// like SVG's attribute defaults).
func parseIconAttrFloats(attrs map[string]string, names ...string) []float32 {
        out := make([]float32, len(names))
        for i, n := range names {
                if v := attrs[n]; v != "" {
                        if f, err := strconv.ParseFloat(v, 32); err == nil {
                                out[i] = float32(f)
                        }
                }
        }
        return out
}

// parseIconTranslate parses transform="translate(x[ y])" (the only
// transform flint's icon sources use).
func parseIconTranslate(s string) (float32, float32, bool) {
        s = strings.TrimSpace(s)
        if !strings.HasPrefix(s, "translate(") || !strings.HasSuffix(s, ")") {
                return 0, 0, false
        }
        f := parseIconFloats(s[len("translate(") : len(s)-1])
        switch len(f) {
        case 1:
                return f[0], 0, true
        case 2:
                return f[0], f[1], true
        }
        return 0, 0, false
}

// parseIconColor parses #RGB, #RRGGBB, #RRGGBBAA, rgb(r,g,b) and a small
// set of named colors (flint's sources use rgb() and hex).
func parseIconColor(s string) (gc.Hsla, bool) {
        s = strings.TrimSpace(s)
        if s == "" {
                return gc.Hsla{}, false
        }
        if s[0] == '#' {
                hex := s[1:]
                switch len(hex) {
                case 3:
                        v, err := strconv.ParseUint(hex, 16, 32)
                        if err != nil {
                                return gc.Hsla{}, false
                        }
                        r := uint32((v>>8&0xF)*17) << 16
                        g := uint32((v>>4&0xF)*17) << 8
                        b := uint32((v & 0xF) * 17)
                        return gc.RGB(r | g | b).Hsla(), true
                case 6:
                        v, err := strconv.ParseUint(hex, 16, 32)
                        if err != nil {
                                return gc.Hsla{}, false
                        }
                        return gc.RGB(uint32(v)).Hsla(), true
                case 8:
                        v, err := strconv.ParseUint(hex, 16, 64)
                        if err != nil {
                                return gc.Hsla{}, false
                        }
                        c := gc.RGB(uint32(v >> 32)).Hsla()
                        return c.Alpha(float32(uint32(v)&0xFF) / 255), true
                }
                return gc.Hsla{}, false
        }
        if strings.HasPrefix(s, "rgb(") && strings.HasSuffix(s, ")") {
                f := parseIconFloats(s[4 : len(s)-1])
                if len(f) != 3 {
                        return gc.Hsla{}, false
                }
                var rgb [3]uint32
                for i, v := range f {
                        if v < 0 {
                                v = 0
                        }
                        if v > 255 {
                                v = 255
                        }
                        rgb[i] = uint32(v)
                }
                return gc.RGB(rgb[0]<<16 | rgb[1]<<8 | rgb[2]).Hsla(), true
        }
        switch s {
        case "none", "transparent":
                return gc.Hsla{}, false
        case "black":
                return gc.RGB(0x000000).Hsla(), true
        case "white":
                return gc.RGB(0xFFFFFF).Hsla(), true
        case "red":
                return gc.RGB(0xFF0000).Hsla(), true
        case "green":
                return gc.RGB(0x008000).Hsla(), true
        case "blue":
                return gc.RGB(0x0000FF).Hsla(), true
        case "yellow":
                return gc.RGB(0xFFFF00).Hsla(), true
        case "orange":
                return gc.RGB(0xFFA500).Hsla(), true
        case "gray", "grey":
                return gc.RGB(0x808080).Hsla(), true
        }
        return gc.Hsla{}, false
}

// iconColorKey builds a compact, stable cache key component for a color.
func iconColorKey(c gc.Hsla) string {
        rgb := c.ToRgb()
        return fmt.Sprintf("%02x%02x%02x%02x", uint8(rgb.R*255+0.5), uint8(rgb.G*255+0.5), uint8(rgb.B*255+0.5), uint8(c.A*255+0.5))
}

// iconSpriteOrSvg returns the sprite element for a supported source, or
// the Svg element fallback for unsupported ones (identical builder
// surface at the call sites).
func iconSpriteOrSvg(slot *iconSlot, size float32) gpui.Element {
        if slot.broken {
                return elements.NewSvgFromData([]byte(slot.src)).W(Px(size)).H(Px(size)).FlexShrink(0)
        }
        return NewIconSprite(slot, size).W(Px(size)).H(Px(size)).FlexShrink(0)
}
