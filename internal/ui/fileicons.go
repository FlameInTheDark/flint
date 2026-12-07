// File-type icons: official language logos (devicon — see langlogos.go)
// for the languages the major IDEs brand, plus one Lucide-style glyph per
// generic file type, each in a fixed accent color (brand colors work on
// every theme, like the established IDE icon themes). Every generic glyph
// shares the same 24x24 stroke geometry — stroke-width 2, round caps and
// joins — so the non-logo set reads as one family. Unknown types keep the
// plain document glyph in the theme's dim color. Generic geometry comes
// from the Lucide registry embedded in go-gpui-kit (no hand-copied paths);
// language marks are official devicon artwork (langlogos.go), and the Go
// mark is the official simple-icons path (goLogoSvg below).

package ui

import (
	"fmt"
	"strings"

	gc "github.com/FlameInTheDark/go-gpui/color"
	"github.com/FlameInTheDark/go-gpui/gpui"
)

// fileIconSpec is one file type: the glyph shape's key and its fixed hex
// color.
type fileIconSpec struct {
	shape string
	color string // #RRGGBB
}

// fileTypeNames maps whole file names (case-insensitive) to icons.
var fileTypeNames = map[string]fileIconSpec{
	"makefile":    {"hammer", "#6DB26D"},
	"gnumakefile": {"hammer", "#6DB26D"},
	"dockerfile":  {"package", "#5BA8D4"},
	"license":     {"scale", "#8A9199"},
	"license.txt": {"scale", "#8A9199"},
	"readme":      {"file-text", "#519ABA"},
	"go.work":     {"package", "#00ADD8"},
}

// fileTypeExts maps file extensions (lowercase, with dot) to icons.
var fileTypeExts = map[string]fileIconSpec{
	// Brand marks: language icons use the same glyphs the major IDEs show
	// (the icon themes of established IDEs), not generic shapes — the Go
	// wordmark for Go files, the two-snake mark for Python, the gear for
	// Rust.
	".go":   {"logo:go", "#00ADD8"},
	".mod":  {"package", "#00ADD8"},
	".sum":  {"hash", "#58A6CE"},
	".work": {"package", "#00ADD8"},

	".json":  {"braces", "#CBCB41"},
	".jsonc": {"braces", "#CBCB41"},

	// Official language logos (devicon, langlogos.go): the same marks
	// the icon themes of established IDEs show for these languages.
	".c":        {"logo:c", "#A8B9CC"},
	".h":        {"logo:c", "#A8B9CC"},
	".cpp":      {"logo:cpp", "#00599C"},
	".cc":       {"logo:cpp", "#00599C"},
	".cxx":      {"logo:cpp", "#00599C"},
	".hpp":      {"logo:cpp", "#00599C"},
	".hh":       {"logo:cpp", "#00599C"},
	".cs":       {"logo:csharp", "#9B4F96"},
	".java":     {"logo:java", "#E76F00"},
	".js":       {"logo:js", "#F0DB4F"},
	".jsx":      {"logo:js", "#F0DB4F"},
	".mjs":      {"logo:js", "#F0DB4F"},
	".cjs":      {"logo:js", "#F0DB4F"},
	".ts":       {"logo:ts", "#3178C6"},
	".tsx":      {"logo:ts", "#3178C6"},
	".php":      {"logo:php", "#8993BE"},
	".rb":       {"logo:ruby", "#CC342D"},
	".kt":       {"logo:kotlin", "#C711E1"},
	".swift":    {"logo:swift", "#F05138"},
	".lua":      {"logo:lua", "#000080"},
	".dart":     {"logo:dart", "#00C4B3"},
	".scala":    {"logo:scala", "#DE3423"},
	".pl":       {"logo:perl", "#22476C"},
	".vue":      {"logo:vue", "#41B883"},
	".svelte":   {"logo:svelte", "#FF3E00"},
	".css":      {"logo:css", "#1572B6"},
	".html":     {"logo:html", "#E44D26"},
	".htm":      {"logo:html", "#E44D26"},
	".md":       {"logo:markdown", "#519ABA"},
	".markdown": {"logo:markdown", "#519ABA"},
	".sh":       {"logo:bash", "#4FA847"},
	".bash":     {"logo:bash", "#4FA847"},
	".zsh":      {"logo:bash", "#4FA847"},
	".fish":     {"logo:bash", "#4FA847"},
	".py":       {"logo:python", "#3776AB"},
	".pyw":      {"logo:python", "#3776AB"},
	".rs":       {"logo:rust", "#DEA584"},

	".yaml": {"list", "#D19A66"},
	".yml":  {"list", "#D19A66"},
	".toml": {"settings-2", "#D19A66"},
	".ini":  {"settings-2", "#D19A66"},
	".cfg":  {"settings-2", "#D19A66"},
	".conf": {"settings-2", "#D19A66"},
	".env":  {"settings-2", "#D19A66"},

	".xml":  {"file-code", "#E37933"},
	".scss": {"braces", "#C7709C"},
	".less": {"braces", "#519ABA"},

	".bat": {"terminal", "#86C46B"},
	".cmd": {"terminal", "#86C46B"},
	".ps1": {"terminal", "#86C46B"},

	".sql": {"database", "#D38677"},
	".csv": {"table", "#6DB26D"},
	".tsv": {"table", "#6DB26D"},

	".png":  {"image", "#A074C4"},
	".jpg":  {"image", "#A074C4"},
	".jpeg": {"image", "#A074C4"},
	".gif":  {"image", "#A074C4"},
	".bmp":  {"image", "#A074C4"},
	".webp": {"image", "#A074C4"},
	".svg":  {"image", "#A074C4"},
	".ico":  {"image", "#A074C4"},
	".tiff": {"image", "#A074C4"},
	".psd":  {"image", "#A074C4"},

	".mp4":  {"video", "#C9825E"},
	".mov":  {"video", "#C9825E"},
	".avi":  {"video", "#C9825E"},
	".mkv":  {"video", "#C9825E"},
	".webm": {"video", "#C9825E"},
	".m4v":  {"video", "#C9825E"},

	".mp3":  {"music", "#7EC4A2"},
	".wav":  {"music", "#7EC4A2"},
	".ogg":  {"music", "#7EC4A2"},
	".flac": {"music", "#7EC4A2"},
	".m4a":  {"music", "#7EC4A2"},
	".aac":  {"music", "#7EC4A2"},

	".zip": {"archive", "#C9A26E"},
	".tar": {"archive", "#C9A26E"},
	".gz":  {"archive", "#C9A26E"},
	".tgz": {"archive", "#C9A26E"},
	".bz2": {"archive", "#C9A26E"},
	".xz":  {"archive", "#C9A26E"},
	".7z":  {"archive", "#C9A26E"},
	".rar": {"archive", "#C9A26E"},
	".iso": {"archive", "#C9A26E"},

	".exe":   {"cpu", "#8FA4B8"},
	".dll":   {"cpu", "#8FA4B8"},
	".so":    {"cpu", "#8FA4B8"},
	".dylib": {"cpu", "#8FA4B8"},
	".bin":   {"cpu", "#8FA4B8"},
	".o":     {"cpu", "#8FA4B8"},
	".a":     {"cpu", "#8FA4B8"},
	".out":   {"cpu", "#8FA4B8"},
	".app":   {"cpu", "#8FA4B8"},
	".class": {"cpu", "#8FA4B8"},
	".pyc":   {"cpu", "#8FA4B8"},
	".wasm":  {"cpu", "#8FA4B8"},

	".txt":  {"file-text", "#8A9199"},
	".log":  {"file-text", "#8A9199"},
	".pdf":  {"file-text", "#DE6B6B"},
	".doc":  {"file-text", "#4C8FC4"},
	".docx": {"file-text", "#4C8FC4"},
	".rtf":  {"file-text", "#4C8FC4"},
	".xls":  {"file-text", "#6DB26D"},
	".xlsx": {"file-text", "#6DB26D"},
	".ppt":  {"file-text", "#D97E4A"},
	".pptx": {"file-text", "#D97E4A"},

	".ttf":   {"type", "#B48EAD"},
	".otf":   {"type", "#B48EAD"},
	".woff":  {"type", "#B48EAD"},
	".woff2": {"type", "#B48EAD"},
	".eot":   {"type", "#B48EAD"},

	".lock": {"lock", "#C9A26E"},
	".pem":  {"lock", "#C9A26E"},
	".key":  {"lock", "#C9A26E"},
	".crt":  {"shield", "#6DB26D"},
	".cer":  {"shield", "#6DB26D"},

	".gitignore":     {"git-branch", "#D9715E"},
	".gitattributes": {"git-branch", "#D9715E"},
	".gitmodules":    {"git-branch", "#D9715E"},

	".mk": {"hammer", "#6DB26D"},
}

// goLogoSvg is the official Go logo path from simple-icons (CC0),
// fetched from cdn.jsdelivr.net/npm/simple-icons@v13/icons/go.svg;
// fill pinned to Go cyan. langlogos.go (devicon) has no Go entry, so
// the mark lives here instead of a hand-drawn approximation.
const goLogoSvg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="#00ADD8" d="M1.811 10.231c-.047 0-.058-.023-.035-.059l.246-.315c.023-.035.081-.058.128-.058h4.172c.046 0 .058.035.035.07l-.199.303c-.023.036-.082.07-.117.07zM.047 11.306c-.047 0-.059-.023-.035-.058l.245-.316c.023-.035.082-.058.129-.058h5.328c.047 0 .07.035.058.07l-.093.28c-.012.047-.058.07-.105.07zm2.828 1.075c-.047 0-.059-.035-.035-.07l.163-.292c.023-.035.07-.07.117-.07h2.337c.047 0 .07.035.07.082l-.023.28c0 .047-.047.082-.082.082zm12.129-2.36c-.736.187-1.239.327-1.963.514-.176.046-.187.058-.34-.117-.174-.199-.303-.327-.548-.444-.737-.362-1.45-.257-2.115.175-.795.514-1.204 1.274-1.192 2.22.011.935.654 1.706 1.577 1.835.795.105 1.46-.175 1.987-.77.105-.13.198-.27.315-.434H10.47c-.245 0-.304-.152-.222-.35.152-.362.432-.97.596-1.274a.315.315 0 01.292-.187h4.253c-.023.316-.023.631-.07.947a4.983 4.983 0 01-.958 2.29c-.841 1.11-1.94 1.8-3.33 1.986-1.145.152-2.209-.07-3.143-.77-.865-.655-1.356-1.52-1.484-2.595-.152-1.274.222-2.419.993-3.424.83-1.086 1.928-1.776 3.272-2.02 1.098-.2 2.15-.07 3.096.571.62.41 1.063.97 1.356 1.648.07.105.023.164-.117.2m3.868 6.461c-1.064-.024-2.034-.328-2.852-1.029a3.665 3.665 0 01-1.262-2.255c-.21-1.32.152-2.489.947-3.529.853-1.122 1.881-1.706 3.272-1.95 1.192-.21 2.314-.095 3.33.595.923.63 1.496 1.484 1.648 2.605.198 1.578-.257 2.863-1.344 3.962-.771.783-1.718 1.273-2.805 1.495-.315.06-.63.07-.934.106zm2.78-4.72c-.011-.153-.011-.27-.034-.387-.21-1.157-1.274-1.81-2.384-1.554-1.087.245-1.788.935-2.045 2.033-.21.912.234 1.835 1.075 2.21.643.28 1.285.244 1.905-.07.923-.48 1.425-1.228 1.484-2.233z"/></svg>`

// fileTypeViewBoxes overrides the 24x24 box for shapes whose geometry
// needs it (the Go wordmark's extra width).
// FileTypeIconName resolves a file name to its icon key: a "logo:<key>"
// id for the official devicon marks, a shape key for the generic glyphs,
// "" for the plain document fallback. Whole names win over extensions, so
// a Makefile never renders as an unknown "ke" file.
func FileTypeIconName(name string) string {
	if spec, ok := fileTypeNames[strings.ToLower(name)]; ok {
		return spec.shape
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		if spec, ok := fileTypeExts[strings.ToLower(name[i:])]; ok {
			return spec.shape
		}
	}
	return ""
}

// FileTypeIcon renders the file-type glyph for a file name. Unknown types
// fall back to the plain document glyph in the theme's dim color.
func FileTypeIcon(name string, t Theme) gpui.Element {
	if spec, ok := fileTypeNames[strings.ToLower(name)]; ok {
		return fileTypeSvg(spec)
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		if spec, ok := fileTypeExts[strings.ToLower(name[i:])]; ok {
			return fileTypeSvg(spec)
		}
	}
	return FileIcon(t.Dim)
}

func fileTypeSvg(spec fileIconSpec) gpui.Element {
	return fileTypeSvgSize(spec, 14)
}

// fileTypeSvgSize renders the spec at an arbitrary size: the app always
// uses 14px, the icon-sheet verification harness renders large copies to
// inspect the geometry. The source is parsed once and baked into an
// atlas-cached sprite (see iconsprite.go): the project tree repaints one
// icon per file row per frame, and the Svg element re-parsed its source
// on every paint.
func fileTypeSvgSize(spec fileIconSpec, size float32) gpui.Element {
	// Official devicon logos: the "logo:" prefix selects embedded artwork
	// (langlogos.go) instead of the 24x24 stroke geometry.
	if key, ok := strings.CutPrefix(spec.shape, "logo:"); ok {
		svg, found := logoSvg[key]
		if !found && key == "go" {
			svg, found = goLogoSvg, true
		}
		if found {
			slot := iconSlotFor("logo:"+key, func() string { return svg })
			return iconSpriteOrSvg(slot, size)
		}
	}
	shape := lucideInner(spec.shape)
	if shape == "" {
		shape = lucideInner("file")
	}
	viewBox := "0 0 24 24"
	// Brand shapes that carry per-element stroke colors (the two-color
	// Python mark) omit the wrapper's global stroke attribute.
	strokeAttr := fmt.Sprintf(` stroke="%s"`, spec.color)
	if strings.Contains(shape, `stroke="`) {
		strokeAttr = ""
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="%s" fill="none"%s stroke-width="2" stroke-linecap="round" stroke-linejoin="round">%s</svg>`,
		viewBox, strokeAttr, shape)
	slot := iconSlotFor("shape:"+spec.shape+":"+spec.color, func() string { return svg })
	return iconSpriteOrSvg(slot, size)
}

// FileAccentColor exposes a file type's icon color for callers that paint
// related chrome (unused fallback = the theme's dim color).
func FileAccentColor(name string, t Theme) gc.Hsla {
	if spec, ok := fileTypeNames[strings.ToLower(name)]; ok {
		return parseHexColor(spec.color)
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		if spec, ok := fileTypeExts[strings.ToLower(name[i:])]; ok {
			return parseHexColor(spec.color)
		}
	}
	return t.Dim
}

// parseHexColor parses a #RRGGBB constant (the icon palette's own format).
func parseHexColor(hex string) gc.Hsla {
	hex = strings.TrimPrefix(hex, "#")
	if len(hex) != 6 {
		return gc.RGB(0x808080).Hsla()
	}
	v := int64(0)
	for i := 0; i < 6; i++ {
		c := hex[i]
		var d int64
		switch {
		case c >= '0' && c <= '9':
			d = int64(c - '0')
		case c >= 'a' && c <= 'f':
			d = int64(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = int64(c-'A') + 10
		default:
			return gc.RGB(0x808080).Hsla()
		}
		v = v*16 + d
	}
	return gc.RGB(uint32(v>>16)&0xFF<<16 | uint32(v>>8)&0xFF<<8 | uint32(v)&0xFF).Hsla()
}
