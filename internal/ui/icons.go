package ui

import (
        "fmt"

        gc "github.com/FlameInTheDark/go-gpui/color"
        "github.com/FlameInTheDark/go-gpui/gpui"
)

// Official SVG geometry from Lucide 0.468.0 (see NOTICE). Only the shared
// <svg> wrapper is supplied here, to set the editor's theme color and size.
// https://github.com/lucide-icons/lucide/tree/0.468.0/icons
var lucideIcons = map[string]string{
        "folder":          `<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z" />`,
        "folder-open":     `<path d="m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2" />`,
        "file":            `<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" /><path d="M14 2v4a2 2 0 0 0 2 2h4" />`,
        "check":           `<path d="M20 6 9 17l-5-5" />`,
        "loader-circle":   `<path d="M21 12a9 9 0 1 1-6.219-8.56" />`,
        "chevron-right":   `<path d="m9 18 6-6-6-6" />`,
        "chevron-down":    `<path d="m6 9 6 6 6-6" />`,
        "chevron-up":      `<path d="m18 15-6-6-6 6" />`,
        "search":          `<circle cx="11" cy="11" r="8" /><path d="m21 21-4.3-4.3" />`,
        "square-terminal": `<path d="m7 11 2-2-2-2" /><path d="M11 13h4" /><rect width="18" height="18" x="3" y="3" rx="2" ry="2" />`,
        "settings":        `<path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z" /><circle cx="12" cy="12" r="3" />`,
        "refresh-cw":      `<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" /><path d="M21 3v5h-5" /><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" /><path d="M8 16H3v5" />`,
        "list-collapse":   `<path d="m3 10 2.5-2.5L3 5" /><path d="m3 19 2.5-2.5L3 14" /><path d="M10 6h11" /><path d="M10 12h11" /><path d="M10 18h11" />`,
        "play":            `<polygon points="6 3 20 12 6 21 6 3" />`,
        "square":          `<rect x="3" y="3" width="18" height="18" rx="2" />`,
        "hammer":          `<path d="m15 12-8.373 8.373a1 1 0 1 1-3-3L12 9" /><path d="m18 15 4-4" /><path d="m21.5 11.5-1.914-1.914A2 2 0 0 1 19 8.172V7l-2.26-2.26a6 6 0 0 0-4.202-1.756L9 2.96l.92.82A6.18 6.18 0 0 1 12 8.4V10l2 2h1.172a2 2 0 0 1 1.414.586L18.5 14.5" />`,
        "flask-conical":   `<path d="M14 2v6a2 2 0 0 0 .245.96l5.51 10.08A2 2 0 0 1 18 22H6a2 2 0 0 1-1.755-2.96l5.51-10.08A2 2 0 0 0 10 8V2" /><path d="M6.453 15h11.094" /><path d="M8.5 2h7" />`,
        "shield-check":    `<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z" /><path d="m9 12 2 2 4-4" />`,
        "bug":             `<path d="m8 2 1.88 1.88" /><path d="M14.12 3.88 16 2" /><path d="M9 7.13v-1a3.003 3.003 0 1 1 6 0v1" /><path d="M12 20c-3.3 0-6-2.7-6-6v-3a4 4 0 0 1 4-4h4a4 4 0 0 1 4 4v3c0 3.3-2.7 6-6 6" /><path d="M12 20v-9" /><path d="M6.53 9C4.6 8.8 3 7.1 3 5" /><path d="M6 13H2" /><path d="M3 21c0-2.1 1.7-3.9 3.8-4" /><path d="M20.97 5c0 2.1-1.6 3.8-3.5 4" /><path d="M22 13h-4" /><path d="M17.2 17c2.1.1 3.8 1.9 3.8 4" />`,
        "list-tree":       `<path d="M21 12h-8" /><path d="M21 6H8" /><path d="M21 18h-8" /><path d="M3 6v4c0 1.1.9 2 2 2h3" /><path d="M3 10v6c0 1.1.9 2 2 2h3" />`,
        "history":         `<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" /><path d="M21 3v5h-5" /><path d="M12 7v5l4 2" />`,
        "git-branch":      `<line x1="6" x2="6" y1="3" y2="15" /><circle cx="18" cy="6" r="3" /><circle cx="6" cy="18" r="3" /><path d="M18 9a9 9 0 0 1-9 9" />`,
        "triangle-alert":  `<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3" /><path d="M12 9v4" /><path d="M12 17h.01" />`,
        "list-todo":       `<rect x="3" y="5" width="6" height="6" rx="1" /><path d="m3 17 2 2 4-4" /><path d="M13 6h8" /><path d="M13 12h8" /><path d="M13 18h8" />`,
        "file-text":       `<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" /><path d="M14 2v4a2 2 0 0 0 2 2h4" /><path d="M10 9H8" /><path d="M16 13H8" /><path d="M16 17H8" />`,
        "x":               `<path d="M18 6 6 18" /><path d="m6 6 12 12" />`,
        "plus":            `<path d="M5 12h14" /><path d="M12 5v14" />`,
        "minus":           `<path d="M5 12h14" />`,
        // Debugger controls: pause/resume, and step arrows that read like
        // Debugger step actions (arc over = step over, into a line = step
        // into, up from a line = step out).
        "pause":              `<rect x="14" y="4" width="4" height="16" rx="1" /><rect x="6" y="4" width="4" height="16" rx="1" />`,
        "redo":               `<path d="M21 7v6h-6" /><path d="M3 17a9 9 0 0 1 9-9 9 9 0 0 1 6 2.3l3 2.7" />`,
        "arrow-down-to-line": `<path d="M12 17V3" /><path d="m6 11 6 6 6-6" /><path d="M19 21H5" />`,
        "arrow-up-from-line": `<path d="m18 9-6-6-6 6" /><path d="M12 3v14" /><path d="M5 21h14" />`,
        "eraser":             `<path d="m7 21-4.3-4.3c-1-1-1-2.5 0-3.4l9.6-9.6c1-1 2.5-1 3.4 0l5.6 5.6c1 1 1 2.5 0 3.4L13 21" /><path d="M22 21H7" /><path d="m5 11 9 9" />`,
        "maximize-2":         `<polyline points="15 3 21 3 21 9" /><polyline points="9 21 3 21 3 15" /><line x1="21" x2="14" y1="3" y2="10" /><line x1="3" x2="10" y1="21" y2="14" /><line x1="21" x2="14" y1="9" y2="16" /><line x1="3" x2="10" y1="15" y2="22" />`,
        "minimize-2":         `<polyline points="4 14 10 14 10 20" /><polyline points="20 10 14 10 14 4" /><line x1="14" x2="21" y1="10" y2="3" /><line x1="3" x2="10" y1="21" y2="14" /><line x1="3" x2="10" y1="14" y2="21" /><line x1="10" x2="21" y1="20" y2="9" />`,
        // Vulncheck + profiler tool icons (Lucide 0.468.0 geometry).
        "shield-alert":     `<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z" /><path d="M12 8v4" /><path d="M12 16h.01" />`,
        "activity":         `<path d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2" />`,
        "external-link":    `<path d="M15 3h6v6" /><path d="M10 14 21 3" /><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />`,
        "copy":             `<rect width="14" height="14" x="8" y="8" rx="2" ry="2" /><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" />`,
        "flame":            `<path d="M8.5 14.5A2.5 2.5 0 0 0 11 12c0-1.38-.5-2-1-3-1.072-2.143-.224-4.054 2-6 .5 2.5 2 4.9 4 6.5 2 1.6 3 3.5 3 5.5a7 7 0 1 1-14 0c0-1.153.433-2.294 1-3a2.5 2.5 0 0 0 2.5 2.5z" />`,
        "gauge":            `<path d="m12 14 4-4" /><path d="M3.34 19a10 10 0 1 1 17.32 0" />`,
        "list-ordered":     `<path d="M10 12h11" /><path d="M10 18h11" /><path d="M10 6h11" /><path d="m4 10-2 1 1 3.5" /><path d="M4 16v5" /><path d="M2 6h2v4" /><path d="M4 6h1" />`,
        "corner-down-left": `<path d="M20 4v7a4 4 0 0 1-4 4H4" /><path d="m9 10-5 5 5 5" />`,
        "upload":           `<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" /><polyline points="17 8 12 3 7 8" /><line x1="12" x2="12" y1="3" y2="15" />`,
        "grip":             `<circle cx="12" cy="5" r="1" /><circle cx="12" cy="12" r="1" /><circle cx="12" cy="19" r="1" />`,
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
                        int(rgb.R*255), int(rgb.G*255), int(rgb.B*255), rgb.A, lucideIcons[name])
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
// name passed to ToolbarIcon must exist here AND in lucideIcons: a missing
// entry used to render an empty <svg>, i.e. the Profiler's open-file
// button painted as a blank gray square with no glyph at all.
var toolbarIconNames = map[string]string{
        "project": "folder", "search": "search", "terminal": "square-terminal", "settings": "settings",
        "refresh": "refresh-cw", "collapse": "list-collapse", "run": "play", "stop": "square", "build": "hammer",
        "test": "flask-conical", "vet": "shield-check", "debug": "bug", "structure": "list-tree",
        "git": "git-branch", "problems": "triangle-alert", "todo": "list-todo", "output": "file-text", "close": "x",
        "vulns": "shield-alert", "profile": "activity", "upload": "upload",
        "gitlog": "history",
}

func ToolbarIcon(name string, c gc.Hsla) gpui.Element { return Icon(toolbarIconNames[name], c, 16) }
