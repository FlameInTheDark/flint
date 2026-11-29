package ui

import (
	"image"
	"math"
	"sync"

	gc "github.com/FlameInTheDark/go-gpui/color"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/render"
)

// Application icon — exact artwork renderer.
//
// Why not the Svg element: go-gpui v1.1.1 silently drops linear gradients
// with more than two stops. In elements/svg.go, mapGradientPoints assigns
// the paint a gc.LinearGradient only for exactly two stops, and
// paintGradient returns before painting anything when that field is nil and
// the shape is not radial — so a three-stop gradient fill paints nothing at
// all. The flint artwork (assets/appicon.svg) uses three-stop gradients on
// three of its four background shards, and the Svg element rendered the
// icon with those shards missing (only the two-stop shard survived).
//
// This file therefore renders the same artwork exactly:
//   - every polygon is rasterized through go-gpui's own Rasterizer (the
//     same coverage math the Svg element uses — the pixels match);
//   - linear gradients follow SVG 1.1: userSpaceOnUse vectors, pad spread,
//     exact multi-stop interpolation, evaluated per device pixel;
//   - layers composite source-over into one premultiplied RGBA that is
//     cached per device-pixel size, so the icon is rasterized once per
//     (size, scale factor) and painted as a single atlas sprite.
//
// The geometry below is extracted programmatically from assets/appicon.svg
// (the design source of truth); keep the two in sync when the mark changes.

// iconViewBox is the artwork's SVG viewBox edge (square).
const iconViewBox = 1254

type iconStop struct {
	offset     float32
	r, g, b, a float32
}

type iconShape struct {
	pts [][2]float32 // polygon outline in viewBox units
	// fill is the straight RGBA (0..255) used when stops is empty.
	fill [3]uint8
	// grad is the userSpaceOnUse linear-gradient vector (viewBox units);
	// stops must be sorted by offset.
	grad  [4]float32
	stops []iconStop
}

func iconStopAt(offset float32, hex uint32) iconStop {
	return iconStop{offset: offset,
		r: float32(hex>>16&0xFF) / 255, g: float32(hex>>8&0xFF) / 255,
		b: float32(hex&0xFF) / 255, a: 1}
}

// iconArtwork is the flint mark: four gradient shards pinwheeling around the
// dark slanted plate with the white F-and-cursor bar (paint order matters).
var iconArtwork = []iconShape{
	{ // bottom-left shard (gD: #3F50F6 -> #2A27A8)
		pts:  [][2]float32{{268, 688}, {116, 885}, {247, 1110}, {630, 978}, {480, 900}},
		grad: [4]float32{116, 885, 560, 1000},
		stops: []iconStop{
			iconStopAt(0, 0x3F50F6),
			iconStopAt(0.7, 0x2A27A8),
			iconStopAt(1, 0x2A27A8),
		},
	},
	{ // bottom-right shard (gC: mint -> teal -> deep blue)
		pts:  [][2]float32{{1062, 583}, {1121, 894}, {719, 1116}, {553, 1005}, {930, 645}},
		grad: [4]float32{1121, 894, 640, 640},
		stops: []iconStop{
			iconStopAt(0, 0x55F8B0),
			iconStopAt(0.6, 0x2AB09A),
			iconStopAt(1, 0x1485B8),
		},
	},
	{ // top-left shard (gA: violet -> blue)
		pts:  [][2]float32{{367, 122}, {872, 175}, {900, 300}, {560, 600}, {268, 688}, {119, 510}},
		grad: [4]float32{150, 120, 600, 650},
		stops: []iconStop{
			iconStopAt(0.1, 0xB948F2),
			iconStopAt(0.75, 0x2F4BFF),
		},
	},
	{ // top-right shard (gB: cyan -> azure -> blue)
		pts:  [][2]float32{{962, 122}, {1161, 526}, {930, 645}, {800, 400}, {730, 258}},
		grad: [4]float32{980, 122, 1020, 640},
		stops: []iconStop{
			iconStopAt(0, 0x1FE3FF),
			iconStopAt(0.55, 0x2A9CFF),
			iconStopAt(1, 0x2A5BFF),
		},
	},
	{ // slanted dark plate
		pts:  [][2]float32{{378, 257}, {1006, 257}, {872, 977}, {200, 977}},
		fill: [3]uint8{0x0B, 0x0C, 0x10},
	},
	{ // the white F mark
		pts:  [][2]float32{{471, 368}, {874, 368}, {849, 469}, {578, 469}, {560, 557}, {826, 557}, {734, 659}, {540, 659}, {518, 769}, {359, 888}},
		fill: [3]uint8{0xED, 0xED, 0xF3},
	},
	{ // the cursor bar under the F
		pts:  [][2]float32{{549, 846}, {808, 846}, {808, 893}, {549, 893}},
		fill: [3]uint8{0xED, 0xED, 0xF3},
	},
}

// stopColor evaluates the sorted stop list at t (SVG pad spread).
func stopColor(stops []iconStop, t float32) (r, g, b, a float32) {
	if t <= stops[0].offset {
		s := stops[0]
		return s.r, s.g, s.b, s.a
	}
	last := stops[len(stops)-1]
	if t >= last.offset {
		return last.r, last.g, last.b, last.a
	}
	for i := 0; i+1 < len(stops); i++ {
		a, b := stops[i], stops[i+1]
		if t >= a.offset && t <= b.offset {
			span := b.offset - a.offset
			if span <= 0 {
				return b.r, b.g, b.b, b.a
			}
			mix := (t - a.offset) / span
			return a.r + (b.r-a.r)*mix, a.g + (b.g-a.g)*mix, a.b + (b.b-a.b)*mix, a.a + (b.a-a.a)*mix
		}
	}
	return last.r, last.g, last.b, last.a
}

// iconRasterKey identifies one baked device-pixel size.
type iconRasterKey struct{ w, h int }

var (
	iconRasterMu    sync.Mutex
	iconRasterCache = map[iconRasterKey]*image.RGBA{}
)

// appIconImage renders the artwork at wpx x hpx device pixels (cached).
// atlas comes from the painting window and is only needed once per size.
func appIconImage(wpx, hpx int, atlas *render.Atlas) *image.RGBA {
	iconRasterMu.Lock()
	defer iconRasterMu.Unlock()
	key := iconRasterKey{wpx, hpx}
	if img, ok := iconRasterCache[key]; ok {
		return img
	}

	s := math.Min(float64(wpx), float64(hpx)) / float64(iconViewBox)
	canvas := image.NewRGBA(image.Rect(0, 0, wpx, hpx))
	ras := render.NewRasterizer(wpx, hpx, atlas)

	for _, sh := range iconArtwork {
		if len(sh.pts) < 3 {
			continue
		}
		pb := render.NewPathBuilder()
		for i, p := range sh.pts {
			pt := geometry.Point[float32]{X: float32(float64(p[0]) * s), Y: float32(float64(p[1]) * s)}
			if i == 0 {
				pb.MoveTo(pt)
			} else {
				pb.LineTo(pt)
			}
		}
		pb.Close()
		path, ok := pb.Build()
		if !ok {
			continue
		}
		ras.Clear()
		scene := &render.Scene{}
		scene.InsertPath(render.PaintedPath{
			Path: path,
			Bounds: geometry.ScaleBounds(
				geometry.BoundsPixels(0, 0, float32(wpx), float32(hpx)), 1),
			ContentMask: render.FullContentMask(),
			Color:       gc.SolidBackground(gc.White()),
		})
		ras.PaintScene(scene)
		cover := ras.Image()

		// Scaled paint parameters for this shape.
		fr, fg, fb := float32(sh.fill[0])/255, float32(sh.fill[1])/255, float32(sh.fill[2])/255
		g1x, g1y := float32(float64(sh.grad[0])*s), float32(float64(sh.grad[1])*s)
		g2x, g2y := float32(float64(sh.grad[2])*s), float32(float64(sh.grad[3])*s)
		dvx, dvy := g2x-g1x, g2y-g1y
		denom := dvx*dvx + dvy*dvy

		for y := 0; y < hpx; y++ {
			for x := 0; x < wpx; x++ {
				i := (y*wpx + x) * 4
				cov := float32(cover.Pixels[i+3]) / 255
				if cov <= 0 {
					continue
				}
				var sr, sg, sb2, sa float32
				if len(sh.stops) > 0 {
					t := float32(0)
					if denom > 0 {
						t = ((float32(x)+0.5-g1x)*dvx + (float32(y)+0.5-g1y)*dvy) / denom
						if t < 0 {
							t = 0
						} else if t > 1 {
							t = 1
						}
					}
					sr, sg, sb2, sa = stopColor(sh.stops, t)
				} else {
					sr, sg, sb2, sa = fr, fg, fb, 1
				}
				// source-over into the premultiplied canvas.
				srcA := sa * cov
				outA := float32(canvas.Pix[i+3])/255 + srcA*(1-float32(canvas.Pix[i+3])/255)
				canvas.Pix[i] = uint8((float32(canvas.Pix[i])*(1-srcA) + sr*srcA*255) + 0.5)
				canvas.Pix[i+1] = uint8((float32(canvas.Pix[i+1])*(1-srcA) + sg*srcA*255) + 0.5)
				canvas.Pix[i+2] = uint8((float32(canvas.Pix[i+2])*(1-srcA) + sb2*srcA*255) + 0.5)
				canvas.Pix[i+3] = uint8(outA*255 + 0.5)
			}
		}
	}
	iconRasterCache[key] = canvas
	return canvas
}

// AppIcon renders the application icon at the given size in logical pixels.
// It replaces the old "G" letter badge in the title bar and paints the same
// artwork the Windows executable embeds as its file/taskbar icon.
func AppIcon(size float32) gpui.Element {
	return elements.NewCanvas(nil, func(bounds geometry.Bounds[geometry.Pixels], w *gpui.Window) {
		scale := w.ScaleFactor()
		wpx := int(math.Ceil(float64(bounds.Size.Width.AsF32() * scale)))
		hpx := int(math.Ceil(float64(bounds.Size.Height.AsF32() * scale)))
		if wpx <= 0 || hpx <= 0 || wpx > 4096 || hpx > 4096 {
			return
		}
		img := appIconImage(wpx, hpx, w.Atlas())
		w.PaintImage(bounds, geometry.ZeroCornersAbsolute().ToPixels(w.RemSize()), img, false)
	}).W(Px(size)).H(Px(size)).FlexShrink(0)
}
