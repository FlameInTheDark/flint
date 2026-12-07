// Package ui holds the editor example's shared widgets: the Catppuccin
// Mocha theme, dropdown/context menus, modal dialogs and a text input.
//
// These components mirror the upstream editor's ui crate layer (above gpui, below the app):
// gpui itself stays a primitive element library, while reusable composite
// widgets live in the application.
package ui

import (
	gc "github.com/FlameInTheDark/go-gpui/color"
	"github.com/FlameInTheDark/go-gpui/elements"
	"github.com/FlameInTheDark/go-gpui/font"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/text"
)

// Theme is the Catppuccin Mocha palette (the upstream editor's default dark theme).
type Theme struct {
	EditorBg gc.Hsla // base
	Surface  gc.Hsla // mantle
	Surface1 gc.Hsla // surface0
	Surface2 gc.Hsla // surface1
	Crust    gc.Hsla // crust (menus, modals)
	Overlay  gc.Hsla // overlay0 (disabled text)
	Text     gc.Hsla
	Dim      gc.Hsla
	Accent   gc.Hsla // blue
	Green    gc.Hsla
	Peach    gc.Hsla
	Yellow   gc.Hsla
	Mauve    gc.Hsla
	Teal     gc.Hsla
	Red      gc.Hsla
	Orange   gc.Hsla
	Sky      gc.Hsla

	// Selection is the editor selection background.
	Selection gc.Hsla
	// Match is the find-match background.
	Match gc.Hsla

	// Syntax carries explicit editor token colors (the IntelliJ themes).
	// A zero (transparent) field falls back to the color derived from the
	// semantic fields above, so older themes keep their current look.
	// The struct is a plain value of comparable fields: Theme values are
	// compared with == in tests and must stay comparable.
	Syntax SyntaxPalette
}

// SyntaxPalette is the explicit syntax-token palette of a theme variant.
// Fields mirror editor.Palette roles plus tokens the editor does not paint
// yet (constant/tag/attribute), kept here so a theme is complete in one
// place and the kit bridge can forward them.
type SyntaxPalette struct {
	Keyword     gc.Hsla
	String      gc.Hsla
	Number      gc.Hsla
	Comment     gc.Hsla
	Function    gc.Hsla
	Type        gc.Hsla
	Field       gc.Hsla
	Constant    gc.Hsla
	Tag         gc.Hsla
	Attribute   gc.Hsla
	Operator    gc.Hsla
	Punctuation gc.Hsla
	Todo        gc.Hsla
	// Brackets colors bracket pairs by nesting depth (rainbow brackets);
	// an all-zero array keeps the semantic derivation.
	Brackets     [6]gc.Hsla
	BracketMatch gc.Hsla
}

// DefaultTheme returns the standard palette.
func DefaultTheme() Theme {
	return Theme{
		EditorBg:  gc.RGB(0x1e1e2e).Hsla(),
		Surface:   gc.RGB(0x181825).Hsla(),
		Surface1:  gc.RGB(0x313244).Hsla(),
		Surface2:  gc.RGB(0x45475a).Hsla(),
		Crust:     gc.RGB(0x11111b).Hsla(),
		Overlay:   gc.RGB(0x6c7086).Hsla(),
		Text:      gc.RGB(0xcdd6f4).Hsla(),
		Dim:       gc.RGB(0x7f849c).Hsla(),
		Accent:    gc.RGB(0x89b4fa).Hsla(),
		Green:     gc.RGB(0xa6e3a1).Hsla(),
		Peach:     gc.RGB(0xfab387).Hsla(),
		Yellow:    gc.RGB(0xf9e2af).Hsla(),
		Mauve:     gc.RGB(0xcba6f7).Hsla(),
		Teal:      gc.RGB(0x94e2d5).Hsla(),
		Red:       gc.RGB(0xf38ba8).Hsla(),
		Orange:    gc.RGB(0xfab387).Hsla(),
		Sky:       gc.RGB(0x89dceb).Hsla(),
		Selection: gc.RGB(0x585b70).Hsla().Alpha(0.55),
		Match:     gc.RGB(0xf9e2af).Hsla().Alpha(0.30),
	}
}

// Px is a helper for pixel lengths (widths, margins, offsets).
func Px(v float32) geometry.Length { return geometry.LengthFromPixels(geometry.Px(v)) }

// DefPx is a helper for definite pixel lengths (padding, gaps).
func DefPx(v float32) geometry.DefiniteLength { return geometry.PixelsDefinite(geometry.Px(v)) }

// AbsPx is a helper for absolute pixel lengths (borders, radii, font size).
func AbsPx(v float32) geometry.AbsoluteLength { return geometry.PixelsLength(geometry.Px(v)) }

// SelectionBackground is a text-run background for selected code.
func (t Theme) SelectionBackground() *gc.Hsla { c := t.Selection; return &c }

// MatchBackground is a text-run background for find matches.
func (t Theme) MatchBackground() *gc.Hsla { c := t.Match; return &c }

// MenuMetrics are the fixed sizes of menu chrome. Untyped constants: use
// them in float32 expressions directly, or wrap with ui.F(px).
const (
	MenuBarHeight  = 28.0
	MenuItemHeight = 26.0
	MenuPadY       = 6.0
	MenuWidth      = 260.0
	MenuItemPadX   = 10.0
	ContextPad     = 8.0
	ModalWidth     = 560.0
	ModalHeight    = 380.0
	TabBarHeight   = 36.0
	StatusHeight   = 26.0
	TreeWidth      = 240.0
	TerminalHeight = 220.0
	FindBarHeight  = 34.0

	// Dock chrome (the upstream editor's bottom dock): a slim resize strip rides the top
	// edge of the terminal panel; the header row below it is part of the
	// grab area too (the whole top part resizes the dock).
	TermResizeStrip = 5.0
	TermHeaderH     = 26.0
	TermInputH      = 26.0

	// Custom window decorations: the in-app title bar's height and
	// the window button boxes (close/minimize/maximize).
	TitleBarHeight  = 34.0
	TitleBarButtonW = 46.0
	LangMenuWidth   = 320.0
	LangMenuRowH    = 24.0
	LangMenuVisible = 10.0 // visible rows before scrolling
	// LangMenuScrollbarW is the scrollbar's hit area inside the picker's
	// list: the thumb paints 5px inside it, the rest is grab margin —
	// a 4px thumb alone is nearly impossible to catch with the pointer.
	LangMenuScrollbarW = 10.0

	// Panel resize limits: the user drags the dock edges, but the docks
	// never starve the editor (or the window chrome) below a working size.
	TermMinHeight      = 120.0
	TreeMinWidth       = 160.0
	MinEditorHeight    = 140.0
	MinEditorWidth     = 320.0
	TreeResizeGrip     = 6.0 // width of the left dock's edge grab strip
	TreeHeaderH        = 30.0
	TreeScrollbarW     = 10.0
	TreeScrollbarInset = 4.0
)

// MonoText renders text in the monospace family with explicit runs.
func MonoText(s string, c gc.Hsla) *elements.Text {
	return elements.NewText(s).WithRuns([]text.TextRun{
		{Len: len(s), Font: font.Font{Family: "Monospace", Weight: font.WeightNormal}, Color: c},
	})
}

// EdgeStrip returns a 1px solid strip anchored to one edge of the parent
// ("l"|"r"|"t"|"b"): a hairline divider drawn as its own solid quad.
//
// Element borders are NOT rasterized like the rest of the quad: any quad
// carrying a border walks the per-pixel signed-distance path over its
// WHOLE area, so a bordered full-height panel (the project tree, the
// editor rail) paid the most expensive raster path for one line of
// pixels. Drawing the hairline as its own 1px strip keeps the parent on
// the solid fast path; the strip itself is a 1px solid quad. The parent
// must be position:Relative (or have a positioned ancestor) and the strip
// is appended last so it paints over sibling content exactly where the
// border sat (inside the element bounds).
func EdgeStrip(edge string, c gc.Hsla) gpui.Element {
	switch edge {
	case "l":
		return elements.NewDiv().Absolute().Left(Px(0)).Top(Px(0)).Bottom(Px(0)).
			W(Px(1)).BgColor(c)
	case "r":
		return elements.NewDiv().Absolute().Right(Px(0)).Top(Px(0)).Bottom(Px(0)).
			W(Px(1)).BgColor(c)
	case "t":
		return elements.NewDiv().Absolute().Top(Px(0)).Left(Px(0)).Right(Px(0)).
			H(Px(1)).BgColor(c)
	default: // "b"
		return elements.NewDiv().Absolute().Bottom(Px(0)).Left(Px(0)).Right(Px(0)).
			H(Px(1)).BgColor(c)
	}
}
