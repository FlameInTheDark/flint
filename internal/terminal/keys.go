package terminal

import (
	"fmt"
	"strings"
)

// EncodeKey converts a keystroke into the byte sequence a real terminal
// sends to the shell (xterm encoding; DECCKM-aware for the cursor keys).
// An empty result means "nothing to send" (unhandled modifier combo).
//
// This is the terminal's input contract: unlike the old line-based model,
// every keystroke reaches the shell raw — the shell does its own line
// editing, history and completion, and Ctrl+C arrives as 0x03 so the
// line discipline delivers SIGINT to the foreground process.
func (t *Terminal) EncodeKey(key, keyChar string, ctrl, alt, shift bool) []byte {
	// Ctrl+letter / punctuation → the matching control byte (the layout
	// xterm uses; digits 2-8 follow xterm's ctrl+<digit> map). Navigation
	// and function keys are exempt: ctrl+arrow is a modified nav key
	// (encoded below), not a control byte.
	if ctrl && !alt && !specialKeyNames[key] {
		if b, ok := ctrlKeyBytes[key]; ok {
			return b
		}
		return nil // ctrl+digits and unknown combos are not shell keys
	}

	prefix := func(b []byte) []byte {
		if alt {
			return append([]byte{0x1b}, b...)
		}
		return b
	}

	// Special keys (named by the keymap, no KeyChar). Navigation keys
	// carry modifier bits the way xterm encodes them: CSI 1;{m}{final}
	// for the A-D/H/F family, CSI {n};{m}~ for the tilde family, where
	// m = 1 + shift(1) + alt(2) + ctrl(4). Full-screen apps (htop,
	// neovim, bubbletea) bind ctrl/alt arrows and shifted nav keys.
	//
	// mod returns the xterm modifier value; 1 (none) omits the parameter.
	mod := 1
	if shift {
		mod += 1
	}
	if alt {
		mod += 2
	}
	if ctrl {
		mod += 4
	}
	// modd encodes a tilde-family sequence with the modifier parameter;
	// with no modifiers the parameter is omitted entirely.
	modd := func(s string) []byte {
		if mod == 1 {
			return []byte(strings.Replace(s, ";%d", "", 1))
		}
		return []byte(fmt.Sprintf(s, mod))
	}

	switch key {
	case "enter":
		return prefix([]byte("\r"))
	case "backspace":
		if alt {
			// alt+backspace: ESC DEL (xterm sends ESC 0x7f… alt alone)
			return []byte{0x1b, 0x7f}
		}
		return []byte{0x7f}
	case "tab":
		if shift {
			return prefix([]byte("\x1b[Z"))
		}
		return prefix([]byte("\t"))
	case "escape":
		return prefix([]byte{0x1b})
	case "up", "down", "right", "left":
		final := map[string]byte{"up": 'A', "down": 'B', "right": 'C', "left": 'D'}[key]
		if mod == 1 {
			return t.cursorKey(alt, final)
		}
		// modified arrows always use the CSI form (DECCKM applies only
		// to the unmodified arrows, like xterm).
		return modd(fmt.Sprintf("\x1b[1;%%d%c", final))
	case "home", "end":
		final := byte('H')
		if key == "end" {
			final = 'F'
		}
		if mod == 1 {
			return prefix([]byte{'\x1b', '[', final})
		}
		return modd(fmt.Sprintf("\x1b[1;%%d%c", final))
	case "pageup":
		if mod == 1 {
			return prefix([]byte("\x1b[5~"))
		}
		return modd("\x1b[5;%d~")
	case "pagedown":
		if mod == 1 {
			return prefix([]byte("\x1b[6~"))
		}
		return modd("\x1b[6;%d~")
	case "delete":
		if mod == 1 {
			return prefix([]byte("\x1b[3~"))
		}
		return modd("\x1b[3;%d~")
	case "insert":
		if mod == 1 {
			return prefix([]byte("\x1b[2~"))
		}
		return modd("\x1b[2;%d~")
	case "f1", "f2", "f3", "f4":
		// unmodified F1-F4 use the SS3 form; modified use CSI 1;{m}{P..S}
		if mod == 1 {
			ss3 := map[string]byte{"f1": 'P', "f2": 'Q', "f3": 'R', "f4": 'S'}[key]
			return prefix([]byte{'\x1b', 'O', ss3})
		}
		final := map[string]byte{"f1": 'P', "f2": 'Q', "f3": 'R', "f4": 'S'}[key]
		return modd(fmt.Sprintf("\x1b[1;%%d%c", final))
	case "f5":
		return modd("\x1b[15;%d~")
	case "f6":
		return modd("\x1b[17;%d~")
	case "f7":
		return modd("\x1b[18;%d~")
	case "f8":
		return modd("\x1b[19;%d~")
	case "f9":
		return modd("\x1b[20;%d~")
	case "f10":
		return modd("\x1b[21;%d~")
	case "f11":
		return modd("\x1b[23;%d~")
	case "f12":
		return modd("\x1b[24;%d~")
	}

	// Printable characters: UTF-8 bytes (with Shift the platform already
	// uppercased the KeyChar).
	if keyChar != "" {
		return prefix([]byte(keyChar))
	}
	return nil
}

// specialKeyNames marks the keys that support xterm modifier encoding
// (ctrl/alt/shift + nav/F keys); ctrl+<these> must not become control bytes.
var specialKeyNames = map[string]bool{
	"up": true, "down": true, "right": true, "left": true,
	"home": true, "end": true, "pageup": true, "pagedown": true,
	"insert": true, "delete": true,
	"f1": true, "f2": true, "f3": true, "f4": true, "f5": true, "f6": true,
	"f7": true, "f8": true, "f9": true, "f10": true, "f11": true, "f12": true,
}

// ctrlKeyBytes is the control-byte table: ctrl+<key> → byte.
var ctrlKeyBytes = map[string][]byte{
	"a": {0x01}, "A": {0x01},
	"b": {0x02}, "B": {0x02},
	"c": {0x03}, "C": {0x03},
	"d": {0x04}, "D": {0x04},
	"e": {0x05}, "E": {0x05},
	"f": {0x06}, "F": {0x06},
	"g": {0x07}, "G": {0x07},
	"h": {0x08}, "H": {0x08},
	"i": {0x09}, "I": {0x09}, "tab": {0x09},
	"j": {0x0a}, "J": {0x0a}, "enter": {0x0a},
	"k": {0x0b}, "K": {0x0b},
	"l": {0x0c}, "L": {0x0c},
	"m": {0x0d}, "M": {0x0d},
	"n": {0x0e}, "N": {0x0e},
	"o": {0x0f}, "O": {0x0f},
	"p": {0x10}, "P": {0x10},
	"q": {0x11}, "Q": {0x11},
	"r": {0x12}, "R": {0x12},
	"s": {0x13}, "S": {0x13},
	"t": {0x14}, "T": {0x14},
	"u": {0x15}, "U": {0x15},
	"v": {0x16}, "V": {0x16},
	"w": {0x17}, "W": {0x17},
	"x": {0x18}, "X": {0x18},
	"y": {0x19}, "Y": {0x19},
	"z": {0x1a}, "Z": {0x1a},
	"space": {0x00},
	"@":     {0x00}, "`": {0x00}, "2": {0x00},
	"3": {0x1b}, "[": {0x1b},
	"4": {0x1c}, "\\": {0x1c},
	"5": {0x1d}, "]": {0x1d},
	"6": {0x1e}, "^": {0x1e},
	"7": {0x1f}, "/": {0x1f}, "_": {0x1f},
	"8": {0x7f},
}

// cursorKey encodes the arrows: CSI A/B/C/D normally, SS3 O-prefixed in
// application cursor-key mode (DECCKM, set by full-screen programs).
func (t *Terminal) cursorKey(alt bool, final byte) []byte {
	t.mu.Lock()
	app := t.emu != nil && t.emu.appCursor
	t.mu.Unlock()
	seq := []byte{'\x1b', '[', final}
	if app {
		seq = []byte{'\x1b', 'O', final}
	}
	if alt {
		return append([]byte{0x1b}, seq...)
	}
	return seq
}
