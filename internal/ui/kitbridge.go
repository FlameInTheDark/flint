package ui

import (
	gc "github.com/FlameInTheDark/go-gpui/color"

	kittheme "github.com/FlameInTheDark/go-gpui-kit/theme"
	"github.com/FlameInTheDark/go-gpui/app"
)

// KitThemeOf converts a Flint Theme into a go-gpui-kit theme so kit
// components (Table, Tree, Tabs, dialogs…) render in Flint's palette and
// dense IDE metrics instead of the kit's web-ish defaults. Every token is
// set explicitly; Resolve() (called by theme.Set/SetForApp) is only a
// safety net. The conversion is the single "restyle the kit in Flint's
// style" point: changing a Flint palette restyles every kit widget.
func KitThemeOf(name string, t Theme) *kittheme.Theme {
	white := gc.RGB(0xFFFFFF).Hsla()
	black := gc.RGB(0x000000).Hsla()
	accentHover := shiftLightness(t.Accent, 0.06)
	accentActive := shiftLightness(t.Accent, 0.12)

	kt := &kittheme.Theme{
		Name: name,
		Mode: modeOf(t),

		Background: t.EditorBg, Foreground: t.Text,
		Border: t.Surface1, Ring: t.Accent,
		Overlay:   black.Alpha(0.45),
		Caret:     t.Text,
		Selection: t.Selection,

		TitleBarBackground: t.Crust, TitleBarBorder: t.Surface1,
		StatusBarBackground: t.Surface, StatusBarBorder: t.Surface1,
		PanelBackground: t.Surface, GroupBoxBackground: t.Surface,
		GroupBoxForeground: t.Text, AccordionBackground: t.Surface,
		WindowBorder: t.Surface1, DragBorder: t.Accent,

		PrimaryBackground: t.Accent, PrimaryForeground: white,
		PrimaryHover: accentHover, PrimaryActive: accentActive,
		SecondaryBackground: t.Surface1, SecondaryForeground: t.Text,
		SecondaryHover: t.Surface2, SecondaryActive: t.Surface2,
		AccentBackground: t.Surface1, AccentForeground: t.Text,
		MutedBackground: t.Surface1, MutedForeground: t.Dim,

		DangerBackground: t.Red, DangerForeground: white,
		DangerHover: shiftLightness(t.Red, 0.06), DangerActive: shiftLightness(t.Red, 0.12),
		SuccessBackground: t.Green, SuccessForeground: white,
		SuccessHover: shiftLightness(t.Green, 0.06), SuccessActive: shiftLightness(t.Green, 0.12),
		WarningBackground: t.Yellow, WarningForeground: black,
		WarningHover: shiftLightness(t.Yellow, 0.06), WarningActive: shiftLightness(t.Yellow, 0.12),
		InfoBackground: t.Sky, InfoForeground: white,
		InfoHover: shiftLightness(t.Sky, 0.06), InfoActive: shiftLightness(t.Sky, 0.12),

		ButtonBackground: t.Surface1, ButtonForeground: t.Text,
		ButtonHover: t.Surface2, ButtonActive: t.Surface2.Alpha(0.85),
		ButtonPrimary: t.Accent, ButtonPrimaryForeground: white,
		ButtonPrimaryHover: accentHover, ButtonPrimaryActive: accentActive,
		ButtonSecondary: t.Surface1, ButtonSecondaryForeground: t.Text,
		ButtonSecondaryHover: t.Surface2, ButtonSecondaryActive: t.Surface2,
		ButtonDanger: t.Red.Opacity(0.22), ButtonDangerForeground: t.Red,
		ButtonDangerHover: t.Red.Opacity(0.32), ButtonDangerActive: t.Red.Opacity(0.42),
		ButtonSuccess: t.Green.Opacity(0.22), ButtonSuccessForeground: t.Green,
		ButtonSuccessHover: t.Green.Opacity(0.32), ButtonSuccessActive: t.Green.Opacity(0.42),
		ButtonWarning: t.Yellow.Opacity(0.22), ButtonWarningForeground: t.Yellow,
		ButtonWarningHover: t.Yellow.Opacity(0.32), ButtonWarningActive: t.Yellow.Opacity(0.42),
		ButtonInfo: t.Sky.Opacity(0.22), ButtonInfoForeground: t.Sky,
		ButtonInfoHover: t.Sky.Opacity(0.32), ButtonInfoActive: t.Sky.Opacity(0.42),

		InputBorder: t.Surface2,
		Link:        t.Accent, LinkHover: accentHover, LinkActive: accentActive,

		ListBackground: t.Surface, ListEvenBackground: t.Surface,
		ListHeadBackground: t.Surface1, ListActiveBackground: t.Selection,
		ListActiveBorder: t.Accent, ListHoverBackground: t.Surface1,
		ListHighlightForeground: t.Accent,

		TableBackground: t.EditorBg, TableEvenBackground: t.EditorBg,
		TableHeadBackground: t.Surface, TableHeadForeground: t.Text,
		TableFootBackground: t.Surface1, TableFootForeground: t.Dim,
		TableActiveBackground: t.Selection, TableActiveBorder: t.Accent,
		TableHoverBackground: t.Surface1, TableRowBorder: t.Surface2,

		TabBackground: t.Crust, TabForeground: t.Dim,
		TabActiveBackground: t.EditorBg, TabActiveForeground: t.Text,
		TabBarBackground: t.Crust, TabBarSegmentedBackground: t.Surface1,

		PopoverBackground: t.Crust, PopoverForeground: t.Text,

		ScrollbarThumbBackground: t.Overlay.Alpha(0.55),
		ScrollbarThumbHover:      t.Overlay,

		SidebarBackground: t.Surface, SidebarForeground: t.Text,
		SidebarBorder: t.Surface1, SidebarAccentBackground: t.Surface1,
		SidebarAccentForeground: t.Text, SidebarPrimaryBackground: t.Accent,
		SidebarPrimaryForeground: white,

		SwitchBackground: t.Surface2, SwitchThumbBackground: white,
		SkeletonBackground: t.Surface1, ProgressBarBackground: t.Accent,
		SliderBarBackground: t.Accent, SliderThumbBackground: white,
		DropTargetBackground:           t.Accent.Opacity(0.25),
		DescriptionListLabelBackground: t.Surface1,
		DescriptionListLabelForeground: t.Dim,

		Chart1: t.Accent, Chart2: t.Sky, Chart3: t.Green,
		Chart4: t.Yellow, Chart5: t.Mauve,
		ChartBullish: t.Green, ChartBearish: t.Red, ChartGrid: t.Surface1,

		EditorForeground: t.Text, EditorBackground: t.EditorBg,
		EditorActiveLineBackground: t.Surface,
		EditorLineNumber:           t.Dim, EditorActiveLineNumber: t.Text,
		EditorInvisible: t.Overlay.Alpha(0.4),

		Red: t.Red, RedLight: t.Red,
		Green: t.Green, GreenLight: t.Green,
		Yellow: t.Yellow, YellowLight: t.Yellow,
		Blue: t.Accent, BlueLight: t.Sky,
		Magenta: t.Mauve, MagentaLight: t.Mauve,
		Cyan: t.Teal, CyanLight: t.Teal,
		Orange: t.Orange,

		// Dense IDE metrics: kit defaults (radii 4–12, fonts 12–20) read
		// as a web UI next to Flint's 11–13px panels and 4px radii.
		Radius: 4, RadiusSm: 3, RadiusMd: 4, RadiusLg: 6, RadiusXl: 8,
		FontSizeXs: 11, FontSizeSm: 12, FontSizeBase: 13, FontSizeLg: 14, FontSizeXl: 16,
	}
	kt.Syntax = syntaxMapOf(t)
	return kt
}

// ApplyKitTheme installs the converted theme for an app (per-app override
// when a is non-nil, otherwise the kit global default) and returns it.
// Workspace calls it when the theme selection changes so live switching
// restyles kit widgets in the same frame as Flint's own chrome.
func ApplyKitTheme(a *app.App, name string, t Theme) *kittheme.Theme {
	kt := KitThemeOf(name, t)
	if a != nil {
		kittheme.SetForApp(a, kt)
	} else {
		kittheme.Set(kt)
	}
	return kt
}

// modeOf guesses light/dark from the editor background luminance. Flint
// themes carry no mode flag; every shipped palette is unambiguous.
func modeOf(t Theme) kittheme.Mode {
	c := t.EditorBg.ToRgb()
	if 0.299*float64(c.R)+0.587*float64(c.G)+0.114*float64(c.B) > 0.5 {
		return kittheme.ModeLight
	}
	return kittheme.ModeDark
}

func shiftLightness(c gc.Hsla, delta float32) gc.Hsla {
	out := c
	if c.L < 0.5 {
		out.L = min(1, c.L+delta)
	} else {
		out.L = max(0, c.L-delta)
	}
	return out
}

// syntaxMapOf forwards explicit Flint syntax tokens to the kit editor
// dialect, falling back to the same semantic derivation paletteOf uses.
func syntaxMapOf(t Theme) map[string]kittheme.SyntaxStyle {
	s := t.Syntax
	pick := func(override, fallback gc.Hsla) gc.Hsla {
		if !override.IsTransparent() {
			return override
		}
		return fallback
	}
	style := func(c gc.Hsla) kittheme.SyntaxStyle {
		return kittheme.SyntaxStyle{Color: c, HasColor: true}
	}
	return map[string]kittheme.SyntaxStyle{
		"keyword":          style(pick(s.Keyword, t.Mauve)),
		"string":           style(pick(s.String, t.Green)),
		"string.escape":    style(pick(s.String, t.Green)),
		"number":           style(pick(s.Number, t.Peach)),
		"comment":          style(pick(s.Comment, t.Overlay)),
		"comment.doc":      style(pick(s.Comment, t.Overlay)),
		"function":         style(pick(s.Function, t.Sky)),
		"type":             style(pick(s.Type, t.Peach)),
		"property":         style(pick(s.Field, t.Teal)),
		"variable":         style(pick(s.Field, t.Text)),
		"variable.special": style(pick(s.Constant, t.Sky)),
		"constant":         style(pick(s.Constant, t.Mauve)),
		"boolean":          style(pick(s.Constant, t.Mauve)),
		"tag":              style(pick(s.Tag, t.Yellow)),
		"attribute":        style(pick(s.Attribute, t.Teal)),
		"operator":         style(pick(s.Operator, t.Text)),
		"punctuation":      style(pick(s.Punctuation, t.Text)),
		"embedded":         {Color: t.Text, HasColor: true},
		"constructor":      style(pick(s.Function, t.Sky)),
		"text.literal":     style(pick(s.String, t.Green)),
		"text.code.span":   style(pick(s.String, t.Green)),
		"link_text":        style(pick(s.Tag, t.Accent)),
		"link_uri":         style(pick(s.Comment, t.Overlay)),
		"title":            {Color: t.Accent, HasColor: true, Bold: true},
	}
}
