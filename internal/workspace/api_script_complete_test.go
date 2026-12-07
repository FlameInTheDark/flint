package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FlameInTheDark/go-gpui/app"
	"github.com/FlameInTheDark/go-gpui/geometry"
	"github.com/FlameInTheDark/go-gpui/gpui"
	"github.com/FlameInTheDark/go-gpui/platform"
	"github.com/FlameInTheDark/go-gpui/platform/headless"

	"github.com/FlameInTheDark/flint/internal/apiclient"
	"github.com/FlameInTheDark/flint/internal/editor"
	"github.com/FlameInTheDark/flint/internal/lsp"
)

func completionLabels(items []lsp.CompletionItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Label)
	}
	return out
}

func TestAPIScriptCompletionsContexts(t *testing.T) {
	vars := []string{"authToken", "baseUrl", "apiKey"}
	tests := []struct {
		name    string
		text    string
		want    []string
		notWant []string
	}{
		{"vars members", "vars.", []string{"get", "set", "has", "unset", "all"}, []string{"status"}},
		{"vars prefix filter", "vars.g", []string{"get"}, []string{"set"}},
		{"response members", "response.st", []string{"status"}, []string{"setHeader"}},
		{"request members", "request.se", []string{"setHeader", "setBody"}, []string{"status"}},
		{"expect direct", "expect(response.status()).to.", []string{"equal", "have", "be", "include", "not"}, []string{"success"}},
		{"expect be getters", "expect(response.status()).to.be.", []string{"success", "error", "true", "ok"}, nil},
		{"expect be filtered", "expect(response.status()).to.be.succ", []string{"success"}, []string{"error"}},
		{"expect have", "expect(response).to.have.", []string{"status", "header", "body", "jsonBodyMember"}, []string{"equal"}},
		{"expect deep", "expect(x).to.deep.", []string{"equal"}, []string{"status"}},
		{"expect not", "expect(x).to.not.", []string{"equal", "be"}, nil},
		{"crypto members", "crypto.sh", []string{"sha1", "sha256", "sha512"}, []string{"md5"}},
		{"cryptojs enc", "CryptoJS.enc.", []string{"Hex", "Utf8", "Base64"}, nil},
		{"cryptojs aes", "CryptoJS.AES.", []string{"encrypt", "decrypt"}, nil},
		{"console members", "console.c", []string{"clear"}, []string{"log"}},
		{"assert members", "assert.st", []string{"strictEqual"}, nil},
		{"sendRequest result", "sendRequest({ url: 'https://x' } ).", []string{"status", "header", "bodyText"}, nil},
		{"var names in string", "vars.get('au", []string{"authToken"}, []string{"baseUrl"}},
		{"var names empty prefix", "vars.set('", []string{"apiKey", "authToken", "baseUrl"}, nil},
		{"globals test", "tes", []string{"test"}, nil},
		{"globals expect", "exp", []string{"expect"}, nil},
		{"json members", "JSON.st", []string{"stringify"}, []string{"parse"}},
		{"math members", "Math.fl", []string{"floor"}, []string{"ceil"}},
		{"object members", "Object.ke", []string{"keys"}, nil},
		{"string proto via bodyText", "response.bodyText().toUp", []string{"toUpperCase"}, nil},
		{"string length via vars.get", "vars.get('token').len", []string{"length"}, nil},
		{"array proto via split", "const p = 'a,b'.split(',').", []string{"join", "map", "length"}, nil},
		{"date instance", "new Date().", []string{"getTime", "toISOString"}, nil},
		{"date ctor", "Date.n", []string{"now"}, nil},
		{"promise members", "Promise.al", []string{"all", "allSettled"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items := apiScriptCompletions(tc.text, len(tc.text), vars)
			labels := completionLabels(items)
			for _, w := range tc.want {
				found := false
				for _, l := range labels {
					if l == w { found = true }
				}
				if !found {
					t.Errorf("completions for %q missing %q (got %v)", tc.text, w, labels)
				}
			}
			for _, w := range tc.notWant {
				for _, l := range labels {
					if l == w {
						t.Errorf("completions for %q unexpectedly contain %q (got %v)", tc.text, w, labels)
					}
				}
			}
		})
	}

	// be-getters insert bare words (no paren); methods insert the call.
	be := apiScriptCompletions("expect(response.status()).to.be.", len("expect(response.status()).to.be."), vars)
	for _, it := range be {
		if it.Label == "success" && it.InsertText != "success" {
			t.Errorf("be.success insert = %q, want bare getter", it.InsertText)
		}
	}
	sr := apiScriptCompletions("sendRequest({ url: 'https://x' } ).", len("sendRequest({ url: 'https://x' } )."), vars)
	for _, it := range sr {
		if it.Label == "status" && it.InsertText != "status" {
			t.Errorf("sendRequest result status insert = %q, want bare property", it.InsertText)
		}
		if it.Label == "header" && it.InsertText != "header(" {
			t.Errorf("sendRequest result header insert = %q, want call", it.InsertText)
		}
	}
	js := apiScriptCompletions("JSON.st", len("JSON.st"), vars)
	for _, it := range js {
		if it.Label == "stringify" && it.InsertText != "stringify(" {
			t.Errorf("JSON.stringify insert = %q, want call", it.InsertText)
		}
	}
	sp := apiScriptCompletions("vars.get('token').len", len("vars.get('token').len"), vars)
	for _, it := range sp {
		if it.Label == "length" && it.InsertText != "length" {
			t.Errorf("string length insert = %q, want bare property", it.InsertText)
		}
	}
}

func TestAPIScriptChangedLanguageTriggers(t *testing.T) {
	ws := New("script-complete")
	ws.api.localVars = map[string]string{"authToken": "x"}

	buf := editor.NewBuffer("", "pre-request.js", "vars.")
	buf.LangOverride = "javascript"
	buf.SetCursor(len("vars."))
	if !ws.isAPIScriptBuffer(buf) {
		t.Fatal("script buffer not recognized")
	}
	ws.changedLanguage(buf, buf.Revision-1, buf.Cursor)
	if ws.completion == nil || ws.completion.buffer != buf {
		t.Fatalf("changedLanguage did not install completions: %+v", ws.completion)
	}
	labels := completionLabels(ws.completion.items)
	found := false
	for _, l := range labels {
		if l == "get" { found = true }
	}
	if !found {
		t.Fatalf("completions missing vars.get: %v", labels)
	}

	// A plain file buffer is not a script buffer and gets no local popup.
	plain := editor.NewBuffer("", "main.go", "vars.")
	plain.SetCursor(len("vars."))
	ws.completion = nil
	ws.changedLanguage(plain, plain.Revision-1, plain.Cursor)
	if ws.completion != nil {
		t.Fatal("non-script buffer unexpectedly got completions")
	}
}

func TestAPIScriptPopupRendersInPane(t *testing.T) {
	t.Setenv("GO_GPUI_CONFIG_DIR", t.TempDir())
	root := t.TempDir()
	collDir := filepath.Join(root, "api")
	if err := os.MkdirAll(collDir, 0o755); err != nil { t.Fatal(err) }
	req := &apiclient.Request{Name: "Ping", Method: "GET", URL: "https://example.com/ping", Auth: &apiclient.Auth{} }
	apiPath := apiclient.UniqueRequestPath(collDir, "Ping")
	if err := apiclient.SaveRequestFile(req, apiPath); err != nil { t.Fatal(err) }

	hp := headless.New(geometry.SizePixels(1100, 700))
	application := gpui.NewApplication(hp)
	handle, err := gpui.OpenWindow[Workspace](application, platform.WindowOptions{Title: "api script complete"}, func(w *gpui.Window, c *app.Context[Workspace]) Workspace {
		ws := New("api script complete")
		ws.Root = root
		return *ws
	})
	if err != nil { t.Fatal(err) }
	w := handle.Window
	w.SetRootView(handle.View.ID(), func(w *gpui.Window, c *app.App) gpui.Element {
		return handle.View.Read(c).Render(&handle, c, w)
	})
	update := func(f func(*Workspace)) {
		handle.View.Update(application.App, func(s *Workspace, c *app.Context[Workspace]) any { f(s); c.Notify(); return nil })
	}
	update(func(s *Workspace) {
		_ = s.loadAPICollection(collDir)
		s.openAPIFile(apiPath)
		st := s.apiTabFor(s.Buf())
		if st == nil || st.scriptPreEd == nil {
			t.Fatal("no script editor state")
		}
		st.subTab = "scripts"
		st.scriptPreEd.buf.Insert("vars.")
		s.changedLanguage(st.scriptPreEd.buf, st.scriptPreEd.buf.Revision-1, st.scriptPreEd.buf.Cursor)
	})
	w.Draw()
	w.Draw()

	wsNow := handle.View.Read(application.App)
	if wsNow.completion == nil {
		t.Fatal("completion popup state not installed after typing vars.")
	}
	foundPopup := false
	for _, hb := range w.RenderedHitboxes() {
		if strings.Contains(hb.Key, "completion-popup") {
			foundPopup = true
		}
	}
	if !foundPopup {
		t.Fatal("completion popup not rendered in script pane")
	}

	// Accepting the "get" item inserts the call into the script buffer.
	update(func(s *Workspace) {
		st := s.apiTabFor(s.Buf())
		if st == nil || st.scriptPreEd == nil { t.Fatal("no script editor state") }
		idx := -1
		for i, it := range s.completion.items {
			if it.Label == "get" { idx = i }
		}
		if idx < 0 { t.Fatal("get item missing") }
		s.acceptCompletion(idx)
		if got := st.scriptPreEd.buf.Text(); got != "vars.get(" {
			t.Fatalf("script text after accept = %q, want vars.get(", got)
		}
	})
}
