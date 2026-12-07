package ui

import (
        "fmt"
        "strings"

        kiticons "github.com/FlameInTheDark/go-gpui-kit/icons"

        gc "github.com/FlameInTheDark/go-gpui/color"
        "github.com/FlameInTheDark/go-gpui/gpui"
)

// lucideInner returns the inner SVG markup for a Lucide icon from the
// go-gpui-kit registry — the full official Lucide pack, generated from
// the upstream set and embedded in the kit module. No hand-maintained
// path copies: unknown names yield "" (blank, as before).
func lucideInner(name string) string {
	if !kiticons.Exists(kiticons.IconName(name)) {
		return ""
	}
	doc := kiticons.Inner(kiticons.IconName(name), 24)
	i := strings.Index(doc, ">")
	if i < 0 || !strings.HasSuffix(doc, "</svg>") {
		return ""
	}
	return doc[i+1 : len(doc)-len("</svg>")]
}

// Icon renders a Lucide icon at the given size in logical pixels. The
// source string is built once per (icon, color) and the raster is baked
// once per (size, scale factor) into an atlas-cached sprite (see
// iconsprite.go); painting costs one instanced quad, not an SVG parse —
// the tree and toolbars repaint hundreds of icons per frame.
func Icon(name string, c gc.Hsla, size float32) gpui.Element {
        slot := iconSlotFor("lu:"+name+":"+iconColorKey(c), func() string {
                rgb := c.ToRgb()
                svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="rgb(%d,%d,%d)" stroke-opacity="%g" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">%s</svg>`,
                        int(rgb.R*255), int(rgb.G*255), int(rgb.B*255), rgb.A, lucideInner(name))
                return svg
        })
        return iconSpriteOrSvg(slot, size)
}

func CheckIcon(c gc.Hsla) gpui.Element { return Icon("check", c, 13) }

func ChevronIcon(c gc.Hsla, expanded bool) gpui.Element {
        if expanded {
                return Icon("chevron-down", c, 12)
        }
        return Icon("chevron-right", c, 12)
}

func FolderIcon(c gc.Hsla, open bool) gpui.Element {
        if open {
                return Icon("folder-open", c, 14)
        }
        return Icon("folder", c, 14)
}

func FileIcon(c gc.Hsla) gpui.Element { return Icon("file", c, 14) }

// toolbarIconNames maps toolbar button ids to Lucide icon names. Every
// name passed to ToolbarIcon must exist here AND in the kit Lucide
// registry (kiticons.Exists): a missing
// entry used to render an empty <svg>, i.e. the Profiler's open-file
// button painted as a blank gray square with no glyph at all.
var toolbarIconNames = map[string]string{
        "project": "folder", "search": "search", "terminal": "square-terminal", "settings": "settings",
        "refresh": "refresh-cw", "collapse": "list-collapse", "run": "play", "stop": "square", "build": "hammer",
        "test": "flask-conical", "vet": "shield-check", "debug": "bug", "structure": "list-tree",
        "git": "git-branch", "problems": "triangle-alert", "todo": "list-todo", "output": "file-text", "close": "x",
        "vulns": "shield-alert", "profile": "activity", "upload": "upload",
        "gitlog": "rotate-ccw",
	"database": "database", "api": "send", "table": "table", "eye": "eye",
	"delete": "trash", "download": "download", "execute": "zap",
	"key": "key-round", "filecode": "file-code", "lock": "lock", "globe": "globe",
	// The DB/API panels address these by their Lucide names directly.
	"plus": "plus", "folder": "folder", "history": "rotate-ccw",
	"undo": "corner-up-left", "chevron-left": "chevron-left", "chevron-right": "chevron-right",
	"chevrons-left": "chevrons-left", "chevrons-right": "chevrons-right", "hash": "hash",
	"check": "check", "copy": "copy",
	"columns-2": "columns-2", "rows-2": "rows-2", "column": "columns-3",
	"folder-plus": "folder-plus", "clipboard": "clipboard", "link": "external-link",
	"list": "list", "index": "list",
	"edit": "pencil",
}

func ToolbarIcon(name string, c gc.Hsla) gpui.Element { return Icon(toolbarIconNames[name], c, 16) }
