package apiclient

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"hash"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/hajimehoshi/ekuma"
)

// Flint's own script API (Postman/Bruno-class capabilities, our names):
//
//	console.log/info/warn/error/debug/clear(...)  -> captured console log
//	vars.get/set/has/unset(name[, v])             -> merged variable scopes;
//	                                                  pre-request sets feed
//	                                                  {{var}} expansion for
//	                                                  that send, post-response
//	                                                  sets persist as
//	                                                  post-response vars and
//	                                                  unsets remove them
//	vars.all()                                    -> snapshot object
//	env                                             -> alias of vars
//	variables                                     -> alias of vars
//	processEnv(name)                              -> OS environment lookup
//	request.method()/url()/header(name)/headers()/body()/json()
//	request.setMethod(m)/setUrl(u)/setHeader(k,v)/addHeader(k,v)/
//	  removeHeader(k)/setBody(text-or-object)     -> mutate the outgoing
//	                                                  request (pre-request
//	                                                  phase; read snapshot
//	                                                  afterwards)
//	sendRequest({method,url,headers,body,auth})  -> synchronous extra HTTP
//	                                                  call through the same
//	                                                  engine; returns
//	                                                  {status, headers,
//	                                                  body, bodyText, json,
//	                                                  text, header(name),
//	                                                  timeMs}
//	response.status()/code()/body()/bodyText()/text()/json()/
//	  header(name)/headers()/headersObject()/timeMs()/ok()
//	test(name, fn) / check(name, fn)              -> named assertion; fn may
//	                                                  be async
//	expect(x).to.equal/eql/deep.equal/include/above/below/least/most/
//	  match/length/property/member/members/keys/oneOf/closeTo/string/
//	  respondTo/a/an/instanceOf, .to.have.status/header/body/
//	  jsonBodyMember, .to.be.true/false/null/undefined/exist/ok/empty/
//	  success/error (response), and .not.*        -> throws on mismatch
//	assert(cond[, msg]) / assert.equal/deepEqual/ok/strictEqual/
//	  notEqual/match/throws/fail                  -> Node-style assertions
//	crypto.md5/sha1/sha256/sha512(text)           -> hex digest
//	crypto.hmacSha256(key, text) (+ Sha1/Md5/Sha512 variants)
//	crypto.base64Encode/base64Decode/hexEncode/hexDecode
//	CryptoJS.MD5/SHA1/SHA256/SHA512/HMAC/AES.encrypt/decrypt + enc.*
//	                                              -> Postman-familiar subset
//	xml2Json(text) / parseXml(text)               -> object tree
//	setTimeout(fn, ...)                           -> runs fn synchronously
//	                                                  (sandbox has no event
//	                                                  loop waits)
//
// Scripts run in-process on ekuma (pure-Go JavaScript, context-deadline
// cancellation) with no filesystem access; network access is only via
// sendRequest host calls supplied by the caller.

const scriptTimeout = 5 * time.Second

// ScriptOutcome aggregates one send's script results for the tab UI:
// console lines, test() assertion results, variables the post-response
// script set (persisted as post-response vars) and unset (removed).
type ScriptOutcome struct {
	Logs        []string
	PreLogs     []string // pre-request phase logs, in order
	PostLogs    []string // post-response phase logs, in order
	TestLogs    []string // tests phase logs, in order
	Tests       []Assertion
	SetVars     map[string]string
	DeletedVars []string
}

// SenderFunc executes one extra HTTP request from a script (sendRequest).
// vars is the script's current variable snapshot for {{template}} expansion.
type SenderFunc func(ctx context.Context, req *Request, vars map[string]string) (*Response, error)

// ScriptOptions carries per-run context into the script engine.
type ScriptOptions struct {
	Timeout time.Duration  // 0 = 5s default
	Request *Request       // exposed as `request`; pre-request mutations apply to this copy
	Send    SenderFunc     // enables sendRequest(); nil = sendRequest throws
}

func firstScriptOptions(opts []*ScriptOptions) *ScriptOptions {
	for _, o := range opts {
		if o != nil {
			return o
		}
	}
	return nil
}

// RunPreRequestScript runs a pre-request script over a copy of vars and
// returns the resulting variable set plus logs. opts.Request (when set)
// is mutated in place by request.* calls.
func RunPreRequestScript(script string, vars map[string]string, opts ...*ScriptOptions) (map[string]string, []string, error) {
	env := newScriptEnv(vars, nil, opts...)
	_, _, err := env.run(script)
	return env.vars, env.logs, err
}

// RunPostResponseScript runs a post-response script and returns its
// outcome (set/unset vars to persist, logs, any test() results).
func RunPostResponseScript(script string, vars map[string]string, resp *Response, opts ...*ScriptOptions) (ScriptOutcome, error) {
	env := newScriptEnv(vars, resp, opts...)
	_, _, err := env.run(script)
	out := ScriptOutcome{
		Logs:    append([]string(nil), env.logs...),
		Tests:   env.tests,
		SetVars: map[string]string{},
	}
	for k, v := range env.setVars {
		out.SetVars[k] = v
	}
	for k := range env.deleted {
		out.DeletedVars = append(out.DeletedVars, k)
	}
	sort.Strings(out.DeletedVars)
	return out, err
}

// RunTestScript runs a tests script and returns its test() results.
func RunTestScript(script string, vars map[string]string, resp *Response, opts ...*ScriptOptions) ([]Assertion, []string, error) {
	env := newScriptEnv(vars, resp, opts...)
	_, _, err := env.run(script)
	return env.tests, env.logs, err
}

type scriptEnv struct {
	vm      *ekuma.VM
	vars    map[string]string
	setVars map[string]string
	deleted map[string]bool
	logs    []string
	tests   []Assertion
	resp    *Response
	req     *Request
	send    SenderFunc
	timeout time.Duration
}

func newScriptEnv(vars map[string]string, resp *Response, opts ...*ScriptOptions) *scriptEnv {
	cp := make(map[string]string, len(vars))
	for k, v := range vars {
		cp[k] = v
	}
	e := &scriptEnv{
		vm:      &ekuma.VM{},
		vars:    cp,
		setVars: map[string]string{},
		deleted: map[string]bool{},
		resp:    resp,
		timeout: scriptTimeout,
	}
	if o := firstScriptOptions(opts); o != nil {
		e.req = o.Request
		e.send = o.Send
		if o.Timeout > 0 {
			e.timeout = o.Timeout
		}
	}
	return e
}

func (e *scriptEnv) run(script string) ([]string, []Assertion, error) {
	if strings.TrimSpace(script) == "" {
		return nil, nil, nil
	}
	timeout := e.timeout
	if timeout <= 0 {
		timeout = scriptTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := e.install(ctx); err != nil {
		return e.logs, e.tests, err
	}
	pre, err := e.vm.ParseScript("flint-prelude.js", scriptPrelude)
	if err != nil {
		return e.logs, e.tests, fmt.Errorf("prelude: %w", err)
	}
	if _, err := pre.Evaluate(ctx); err != nil {
		return e.logs, e.tests, fmt.Errorf("prelude: %w", err)
	}
	s, err := e.vm.ParseScript("script.js", script)
	if err != nil {
		return e.logs, e.tests, err
	}
	if _, err := s.Evaluate(ctx); err != nil {
		return e.logs, e.tests, err
	}
	return e.logs, e.tests, nil
}

func (e *scriptEnv) install(ctx context.Context) error {
	g := e.vm.Global()
	set := func(name string, v any) error {
		return g.Set(ctx, name, v)
	}
	fn := func(name string, f ekuma.Func) error {
		return set(name, e.vm.FuncOf(name, f))
	}
	if err := fn("__hostLog", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		msg := ""
		if len(args) > 0 {
			msg = args[0].String()
		}
		e.logs = append(e.logs, msg)
		return nil, nil
	}); err != nil {
		return err
	}
	if err := fn("__hostConsoleClear", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		e.logs = nil
		return nil, nil
	}); err != nil {
		return err
	}
	if err := fn("__hostGetVar", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		name := argString(args, 0)
		if e.deleted[name] {
			return nil, nil
		}
		if v, ok := e.setVars[name]; ok {
			return v, nil
		}
		if v, ok := e.vars[name]; ok {
			return v, nil
		}
		return nil, nil
	}); err != nil {
		return err
	}
	if err := fn("__hostSetVar", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		name := argString(args, 0)
		val := argString(args, 1)
		e.vars[name] = val
		e.setVars[name] = val
		delete(e.deleted, name)
		return nil, nil
	}); err != nil {
		return err
	}
	if err := fn("__hostHasVar", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		name := argString(args, 0)
		if e.deleted[name] {
			return false, nil
		}
		if _, ok := e.setVars[name]; ok {
			return true, nil
		}
		_, ok := e.vars[name]
		return ok, nil
	}); err != nil {
		return err
	}
	if err := fn("__hostUnsetVar", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		name := argString(args, 0)
		delete(e.vars, name)
		delete(e.setVars, name)
		e.deleted[name] = true
		return nil, nil
	}); err != nil {
		return err
	}
	if err := fn("__hostVarsJSON", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		b, _ := json.Marshal(e.vars)
		return string(b), nil
	}); err != nil {
		return err
	}
	if err := fn("__hostProcessEnv", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		return os.Getenv(argString(args, 0)), nil
	}); err != nil {
		return err
	}
	if err := fn("__hostTestResult", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		passed := len(args) > 1 && args[1].Bool()
		e.tests = append(e.tests, Assertion{
			Kind:   "script",
			Value:  argString(args, 0),
			Passed: &passed,
			Detail: argString(args, 2),
		})
		return nil, nil
	}); err != nil {
		return err
	}
	if err := set("__hostRespPresent", e.vm.ValueOf(e.resp != nil)); err != nil {
		return err
	}
	if e.resp != nil {
		resp := e.resp
		if err := fn("__hostRespStatus", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			return resp.StatusCode, nil
		}); err != nil {
			return err
		}
		if err := fn("__hostRespBodyText", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			return string(resp.Body), nil
		}); err != nil {
			return err
		}
		if err := fn("__hostRespHeader", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			name := argString(args, 0)
			for _, h := range resp.Headers {
				if strings.EqualFold(h.Key, name) {
					return h.Value, nil
				}
			}
			return nil, nil
		}); err != nil {
			return err
		}
		if err := fn("__hostRespHeaders", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			arr := make([]map[string]string, 0, len(resp.Headers))
			for _, h := range resp.Headers {
				arr = append(arr, map[string]string{"key": h.Key, "value": h.Value})
			}
			b, _ := json.Marshal(arr)
			return string(b), nil
		}); err != nil {
			return err
		}
		if err := fn("__hostRespTimeMs", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			return resp.Elapsed.Milliseconds(), nil
		}); err != nil {
			return err
		}
	}
	// Request object access (pre-request mutation / read snapshot).
	if err := set("__hostReqPresent", e.vm.ValueOf(e.req != nil)); err != nil {
		return err
	}
	if e.req != nil {
		req := e.req
		if err := fn("__hostReqField", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			switch argString(args, 0) {
			case "method":
				return req.Method, nil
			case "url":
				return req.URL, nil
			case "body":
				return reqBodyText(req), nil
			}
			return "", nil
		}); err != nil {
			return err
		}
		if err := fn("__hostReqSetField", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			switch argString(args, 0) {
			case "method":
				req.Method = strings.ToUpper(strings.TrimSpace(argString(args, 1)))
			case "url":
				req.URL = argString(args, 1)
			case "body":
				setReqBodyText(req, argString(args, 1))
			}
			return nil, nil
		}); err != nil {
			return err
		}
		if err := fn("__hostReqHeadersJSON", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			arr := make([]map[string]any, 0, len(req.Headers))
			for _, h := range req.Headers {
				arr = append(arr, map[string]any{"key": h.Key, "value": h.Value, "enabled": h.Enabled})
			}
			b, _ := json.Marshal(arr)
			return string(b), nil
		}); err != nil {
			return err
		}
		if err := fn("__hostReqHeader", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			name := argString(args, 0)
			for _, h := range req.Headers {
				if strings.EqualFold(h.Key, name) {
					return h.Value, nil
				}
			}
			return nil, nil
		}); err != nil {
			return err
		}
		if err := fn("__hostReqSetHeader", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			req.Headers = setKVHeader(req.Headers, argString(args, 0), argString(args, 1), true)
			return nil, nil
		}); err != nil {
			return err
		}
		if err := fn("__hostReqAddHeader", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			req.Headers = setKVHeader(req.Headers, argString(args, 0), argString(args, 1), false)
			return nil, nil
		}); err != nil {
			return err
		}
		if err := fn("__hostReqRemoveHeader", func(this ekuma.Value, args []ekuma.Value) (any, error) {
			name := argString(args, 0)
			var kept []KV
			for _, h := range req.Headers {
				if !strings.EqualFold(h.Key, name) {
					kept = append(kept, h)
				}
			}
			req.Headers = kept
			return nil, nil
		}); err != nil {
			return err
		}
	}
	// sendRequest(specJSON) -> response JSON string.
	if err := fn("__hostSendRequest", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		if e.send == nil {
			return "", fmt.Errorf("sendRequest is not available in this script context")
		}
		var spec sendSpecJSON
		if err := json.Unmarshal([]byte(argString(args, 0)), &spec); err != nil {
			return "", fmt.Errorf("sendRequest: invalid spec: %w", err)
		}
		req := spec.toRequest()
		vars := make(map[string]string, len(e.vars))
		for k, v := range e.vars {
			vars[k] = v
		}
		resp, err := e.send(ctx, req, vars)
		if err != nil {
			return "", err
		}
		if resp == nil {
			return "", fmt.Errorf("sendRequest: no response")
		}
		headers := make([]map[string]string, 0, len(resp.Headers))
		for _, h := range resp.Headers {
			headers = append(headers, map[string]string{"key": h.Key, "value": h.Value})
		}
		b, _ := json.Marshal(map[string]any{
			"status":     resp.StatusCode,
			"statusText": resp.Status,
			"headers":    headers,
			"bodyText":   string(resp.Body),
			"timeMs":     resp.Elapsed.Milliseconds(),
		})
		return string(b), nil
	}); err != nil {
		return err
	}
	// Crypto helpers.
	if err := fn("__hostHash", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		return hex.EncodeToString(hashBytes(argString(args, 0), []byte(argString(args, 1)))), nil
	}); err != nil {
		return err
	}
	if err := fn("__hostHmac", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		return hex.EncodeToString(hmacBytes(argString(args, 0), []byte(argString(args, 1)), []byte(argString(args, 2)))), nil
	}); err != nil {
		return err
	}
	if err := fn("__hostB64Encode", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		return base64.StdEncoding.EncodeToString([]byte(argString(args, 0))), nil
	}); err != nil {
		return err
	}
	if err := fn("__hostB64Decode", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		b, err := base64.StdEncoding.DecodeString(argString(args, 0))
		if err != nil {
			return "", err
		}
		return string(b), nil
	}); err != nil {
		return err
	}
	if err := fn("__hostHexEncode", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		return hex.EncodeToString([]byte(argString(args, 0))), nil
	}); err != nil {
		return err
	}
	if err := fn("__hostHexDecode", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		b, err := hex.DecodeString(argString(args, 0))
		if err != nil {
			return "", err
		}
		return string(b), nil
	}); err != nil {
		return err
	}
	if err := fn("__hostAesEncryptPass", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		s, err := aesEncryptPassphrase(argString(args, 0), argString(args, 1))
		if err != nil {
			return "", err
		}
		return s, nil
	}); err != nil {
		return err
	}
	if err := fn("__hostAesDecryptPass", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		s, err := aesDecryptPassphrase(argString(args, 0), argString(args, 1))
		if err != nil {
			return "", err
		}
		return s, nil
	}); err != nil {
		return err
	}
	if err := fn("__hostXmlToJson", func(this ekuma.Value, args []ekuma.Value) (any, error) {
		v, err := xmlToJSONValue(argString(args, 0))
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(v)
		return string(b), nil
	}); err != nil {
		return err
	}
	return nil
}

func argString(args []ekuma.Value, i int) string {
	if i < 0 || i >= len(args) {
		return ""
	}
	return args[i].String()
}

// reqBodyText renders the request's effective body as text for scripts.
func reqBodyText(req *Request) string {
	switch req.Body.Kind {
	case BodyForm:
		parts := make([]string, 0, len(req.Body.Form))
		for _, kv := range req.Body.Form {
			parts = append(parts, kv.Key+"="+kv.Value)
		}
		return strings.Join(parts, "&")
	case BodyMultipart:
		parts := make([]string, 0, len(req.Body.Multipart))
		for _, p := range req.Body.Multipart {
			parts = append(parts, p.Key+"="+p.Value)
		}
		return strings.Join(parts, "&")
	case BodyFile:
		return req.Body.FilePath
	default:
		return req.Body.Content
	}
}

func setReqBodyText(req *Request, text string) {
	if text == "" {
		req.Body.Kind = BodyNone
		req.Body.Content = ""
		req.Body.Form = nil
		req.Body.Multipart = nil
		req.Body.FilePath = ""
		return
	}
	if req.Body.Kind != BodyRaw && req.Body.Kind != BodyGraphQL {
		req.Body.Kind = BodyRaw
	}
	req.Body.Content = text
	req.Body.Form = nil
	req.Body.Multipart = nil
	req.Body.FilePath = ""
}

func setKVHeader(headers []KV, name, value string, replace bool) []KV {
	if replace {
		for i := range headers {
			if strings.EqualFold(headers[i].Key, name) {
				headers[i].Value = value
				headers[i].Enabled = true
				return headers
			}
		}
	}
	return append(headers, KV{Key: name, Value: value, Enabled: true})
}

type sendAuthJSON struct {
	Type         string `json:"type"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	Token        string `json:"token"`
	Key          string `json:"key"`
	Value        string `json:"value"`
	In           string `json:"in"`
	TokenURL     string `json:"tokenUrl"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	Scope        string `json:"scope"`
	GrantType    string `json:"grantType"`
}

type sendSpecJSON struct {
	Method     string `json:"method"`
	URL        string `json:"url"`
	Headers    []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"headers"`
	Body      string       `json:"body"`
	BodyIsJSON bool        `json:"bodyIsJSON"`
	Auth      *sendAuthJSON `json:"auth"`
}

func (s *sendSpecJSON) toRequest() *Request {
	method := strings.ToUpper(strings.TrimSpace(s.Method))
	if method == "" {
		method = "GET"
	}
	req := &Request{Method: method, URL: s.URL}
	for _, h := range s.Headers {
		if h.Key == "" {
			continue
		}
		req.Headers = append(req.Headers, KV{Key: h.Key, Value: h.Value, Enabled: true})
	}
	if s.Body != "" {
		req.Body = Body{Kind: BodyRaw, Content: s.Body}
		if s.BodyIsJSON {
			hasCT := false
			for _, h := range req.Headers {
				if strings.EqualFold(h.Key, "Content-Type") {
					hasCT = true
				}
			}
			if !hasCT {
				req.Headers = append(req.Headers, KV{Key: "Content-Type", Value: "application/json", Enabled: true})
			}
		}
	}
	if s.Auth != nil && strings.TrimSpace(s.Auth.Type) != "" {
		auth := &Auth{
			Type:         AuthKind(strings.ToLower(strings.TrimSpace(s.Auth.Type))),
			Username:     s.Auth.Username,
			Password:     s.Auth.Password,
			Token:        s.Auth.Token,
			Key:          s.Auth.Key,
			Value:        s.Auth.Value,
			In:           s.Auth.In,
			TokenURL:     s.Auth.TokenURL,
			ClientID:     s.Auth.ClientID,
			ClientSecret: s.Auth.ClientSecret,
			Scope:        s.Auth.Scope,
			GrantType:    s.Auth.GrantType,
		}
		if auth.Type == AuthAPIKey && auth.In == "" {
			auth.In = "header"
		}
		req.Auth = auth
	}
	return req
}

// --- crypto helpers ---

func hashBytes(algo string, data []byte) []byte {
	var h hash.Hash
	switch strings.ToLower(algo) {
	case "md5":
		h = md5.New()
	case "sha1":
		h = sha1.New()
	case "sha512":
		h = sha512.New()
	default:
		h = sha256.New()
	}
	_, _ = h.Write(data)
	return h.Sum(nil)
}

func hmacBytes(algo string, key, data []byte) []byte {
	var hf func() hash.Hash
	switch strings.ToLower(algo) {
	case "md5":
		hf = md5.New
	case "sha1":
		hf = sha1.New
	case "sha512":
		hf = sha512.New
	default:
		hf = sha256.New
	}
	m := hmac.New(hf, key)
	_, _ = m.Write(data)
	return m.Sum(nil)
}

// evpBytesToKey derives key+IV the OpenSSL/CryptoJS passphrase way (MD5, 1 round).
func evpBytesToKey(pass, salt []byte, keyLen, ivLen int) ([]byte, []byte) {
	var out, prev []byte
	for len(out) < keyLen+ivLen {
		h := md5.New()
		_, _ = h.Write(prev)
		_, _ = h.Write(pass)
		_, _ = h.Write(salt)
		prev = h.Sum(nil)
		out = append(out, prev...)
	}
	return out[:keyLen], out[keyLen : keyLen+ivLen]
}

func aesEncryptPassphrase(text, pass string) (string, error) {
	salt := make([]byte, 8)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, iv := evpBytesToKey([]byte(pass), salt, 32, 16)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	plain := []byte(text)
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	for i := 0; i < pad; i++ {
		plain = append(plain, byte(pad))
	}
	ciphertext := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, plain)
	raw := append([]byte("Salted__"), salt...)
	raw = append(raw, ciphertext...)
	return base64.StdEncoding.EncodeToString(raw), nil
}

func aesDecryptPassphrase(b64, pass string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", err
	}
	var salt, ciphertext []byte
	if len(raw) >= 16 && string(raw[:8]) == "Salted__" {
		salt = raw[8:16]
		ciphertext = raw[16:]
	} else {
		ciphertext = raw
	}
	key, iv := evpBytesToKey([]byte(pass), salt, 32, 16)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return "", fmt.Errorf("crypto: ciphertext length is not a multiple of the block size")
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	pad := int(plain[len(plain)-1])
	if pad < 1 || pad > aes.BlockSize || pad > len(plain) {
		return "", fmt.Errorf("crypto: decryption failed (bad padding)")
	}
	for _, b := range plain[len(plain)-pad:] {
		if int(b) != pad {
			return "", fmt.Errorf("crypto: decryption failed (bad padding)")
		}
	}
	return string(plain[:len(plain)-pad]), nil
}

// --- XML -> JSON ---

type xmlFrame struct {
	name     string
	attrs    map[string]any
	children map[string]any
	text     strings.Builder
}

func xmlFrameValue(f *xmlFrame) any {
	txt := strings.TrimSpace(f.text.String())
	if len(f.attrs) == 0 && len(f.children) == 0 {
		return txt
	}
	m := make(map[string]any, len(f.attrs)+len(f.children)+1)
	for k, v := range f.attrs {
		m[k] = v
	}
	for k, v := range f.children {
		m[k] = v
	}
	if txt != "" {
		m["#text"] = txt
	}
	return m
}

func xmlToJSONValue(text string) (any, error) {
	dec := xml.NewDecoder(strings.NewReader(text))
	dec.Strict = false
	root := &xmlFrame{children: map[string]any{}}
	stack := []*xmlFrame{root}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			fr := &xmlFrame{name: t.Name.Local, attrs: map[string]any{}, children: map[string]any{}}
			for _, a := range t.Attr {
				fr.attrs["@_"+a.Name.Local] = a.Value
			}
			stack = append(stack, fr)
		case xml.EndElement:
			if len(stack) <= 1 {
				continue
			}
			fr := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			parent := stack[len(stack)-1]
			v := xmlFrameValue(fr)
			if existing, ok := parent.children[fr.name]; ok {
				if arr, ok2 := existing.([]any); ok2 {
					parent.children[fr.name] = append(arr, v)
				} else {
					parent.children[fr.name] = []any{existing, v}
				}
			} else {
				parent.children[fr.name] = v
			}
		case xml.CharData:
			stack[len(stack)-1].text.Write([]byte(t))
		}
	}
	if len(root.children) == 0 {
		return strings.TrimSpace(root.text.String()), nil
	}
	if len(root.children) == 1 {
		return root.children, nil
	}
	return root.children, nil
}

// scriptPrelude defines Flint's script globals on top of the __host*
// bridge functions installed above. Kept in JS so expect/test semantics
// stay in the script's own value world.
const scriptPrelude = `
const __fmt = (v) => {
  if (v === undefined) return "undefined";
  if (v === null) return "null";
  if (typeof v === "function") return "[function " + (v.name || "anonymous") + "]";
  if (typeof v === "object") { try { return JSON.stringify(v); } catch (e) { return String(v); } }
  return String(v);
};
const __norm = (v) => v === undefined || v === null ? "" : typeof v === "string" ? v : typeof v === "object" ? JSON.stringify(v) : String(v);
const __cw = (v) => v !== null && v !== undefined && typeof v === "object" && v.__str !== undefined ? v.__str : String(v);
globalThis.console = {
  log: (...a) => __hostLog(a.map(__fmt).join(" ")),
  info: (...a) => __hostLog(a.map(__fmt).join(" ")),
  debug: (...a) => __hostLog(a.map(__fmt).join(" ")),
  warn: (...a) => __hostLog("WARN " + a.map(__fmt).join(" ")),
  error: (...a) => __hostLog("ERROR " + a.map(__fmt).join(" ")),
  clear: () => __hostConsoleClear(),
};
globalThis.vars = {
  get: (n) => __hostGetVar(String(n)),
  set: (n, v) => { __hostSetVar(String(n), __norm(v)); },
  has: (n) => __hostHasVar(String(n)),
  unset: (n) => { __hostUnsetVar(String(n)); },
  remove: (n) => { __hostUnsetVar(String(n)); },
  all: () => JSON.parse(__hostVarsJSON()),
  toObject: () => JSON.parse(__hostVarsJSON()),
};
globalThis.env = globalThis.vars;
globalThis.variables = globalThis.vars;
globalThis.processEnv = (n) => __hostProcessEnv(String(n));
if (__hostReqPresent) {
  globalThis.request = {
    method: () => __hostReqField("method"),
    url: () => __hostReqField("url"),
    setMethod: (m) => { __hostReqSetField("method", String(m)); },
    setUrl: (u) => { __hostReqSetField("url", String(u)); },
    setURL: (u) => { __hostReqSetField("url", String(u)); },
    header: (n) => __hostReqHeader(String(n)),
    setHeader: (k, v) => { __hostReqSetHeader(String(k), __norm(v)); },
    addHeader: (k, v) => { __hostReqAddHeader(String(k), __norm(v)); },
    removeHeader: (n) => { __hostReqRemoveHeader(String(n)); },
    headers: () => JSON.parse(__hostReqHeadersJSON()),
    body: () => __hostReqField("body"),
    setBody: (b) => { __hostReqSetField("body", typeof b === "string" ? b : JSON.stringify(b)); },
    json: () => JSON.parse(__hostReqField("body")),
    toObject: () => ({ method: __hostReqField("method"), url: __hostReqField("url"), headers: JSON.parse(__hostReqHeadersJSON()), body: __hostReqField("body") }),
  };
}
globalThis.sendRequest = (spec) => {
  if (typeof spec === "string") spec = { url: spec };
  spec = spec || {};
  let headers = [];
  if (Array.isArray(spec.headers)) {
    headers = spec.headers.map((h) => ({ key: String(h.key || h.name || ""), value: __norm(h.value) }));
  } else if (spec.headers && typeof spec.headers === "object") {
    headers = Object.keys(spec.headers).map((k) => ({ key: k, value: __norm(spec.headers[k]) }));
  }
  let body = "";
  let bodyIsJSON = false;
  const rawBody = spec.body !== undefined ? spec.body : spec.data;
  if (typeof rawBody === "string") {
    body = rawBody;
  } else if (rawBody !== undefined && rawBody !== null) {
    body = JSON.stringify(rawBody);
    bodyIsJSON = true;
  }
  const payload = JSON.stringify({ method: spec.method || "GET", url: spec.url || "", headers: headers, body: body, bodyIsJSON: bodyIsJSON, auth: spec.auth || null });
  const r = JSON.parse(__hostSendRequest(payload));
  const bodyText = r.bodyText || "";
  let parsed = bodyText;
  try { parsed = JSON.parse(bodyText); } catch (e) {}
  const hdrs = r.headers || [];
  return {
    status: r.status,
    code: r.status,
    statusText: r.statusText || "",
    headers: hdrs,
    header: (n) => { const h = hdrs.find((x) => String(x.key).toLowerCase() === String(n).toLowerCase()); return h ? h.value : undefined; },
    body: parsed,
    bodyText: bodyText,
    text: bodyText,
    json: parsed,
    timeMs: r.timeMs || 0,
  };
};
if (__hostRespPresent) {
  globalThis.response = {
    __flintResponse: true,
    status: () => __hostRespStatus(),
    code: () => __hostRespStatus(),
    bodyText: () => __hostRespBodyText(),
    text: () => __hostRespBodyText(),
    body: () => { const t = __hostRespBodyText(); try { return JSON.parse(t); } catch (e) { return t; } },
    json: () => JSON.parse(__hostRespBodyText()),
    header: (n) => __hostRespHeader(String(n)),
    headers: () => JSON.parse(__hostRespHeaders()),
    headersObject: () => { const o = {}; for (const h of JSON.parse(__hostRespHeaders())) o[h.key] = h.value; return o; },
    timeMs: () => __hostRespTimeMs(),
    ok: () => { const s = __hostRespStatus(); return s >= 200 && s < 300; },
  };
}
globalThis.test = (name, fn) => {
  let done = false;
  const pass = () => { if (!done) { done = true; __hostTestResult(String(name), true, ""); } };
  const fail = (e) => { if (!done) { done = true; __hostTestResult(String(name), false, String(e && e.message ? e.message : e)); } };
  try {
    const r = fn();
    if (r && typeof r.then === "function") { r.then(pass, fail); } else { pass(); }
  } catch (e) { fail(e); }
};
globalThis.check = globalThis.test;
const __deepEq = (a, b) => {
  if (a === b) return true;
  if (typeof a !== typeof b) return false;
  if (a && b && typeof a === "object") {
    if (Array.isArray(a) !== Array.isArray(b)) return false;
    const ka = Object.keys(a), kb = Object.keys(b);
    if (ka.length !== kb.length) return false;
    return ka.every((k) => __deepEq(a[k], b[k]));
  }
  return false;
};
const __typeOf = (v) => Array.isArray(v) ? "array" : v === null ? "null" : typeof v;
globalThis.expect = (actual) => {
  const isResp = !!(actual && typeof actual === "object" && actual.__flintResponse === true);
  const mk = (neg) => {
    const check = (cond, msg) => { if (cond === neg) throw new Error(msg); };
    const equal = (e) => check(__deepEq(actual, e), "expected " + __fmt(actual) + " to equal " + __fmt(e));
    const above = (n) => check(typeof actual === "number" && actual > n, "expected " + __fmt(actual) + " to be above " + __fmt(n));
    const below = (n) => check(typeof actual === "number" && actual < n, "expected " + __fmt(actual) + " to be below " + __fmt(n));
    const least = (n) => check(typeof actual === "number" && actual >= n, "expected " + __fmt(actual) + " to be at least " + __fmt(n));
    const most = (n) => check(typeof actual === "number" && actual <= n, "expected " + __fmt(actual) + " to be at most " + __fmt(n));
    const include = (sub) => {
      let ok = false;
      if (typeof actual === "string") ok = actual.includes(String(sub));
      else if (Array.isArray(actual)) ok = actual.some((x) => __deepEq(x, sub));
      else if (actual && typeof actual === "object") ok = sub && typeof sub === "object" ? Object.keys(sub).every((k) => __deepEq(actual[k], sub[k])) : String(sub) in actual;
      check(ok, "expected " + __fmt(actual) + " to include " + __fmt(sub));
    };
    const match = (pat) => {
      let ok = false;
      if (typeof actual === "string") ok = pat instanceof RegExp ? pat.test(actual) : actual.includes(String(pat));
      check(ok, "expected " + __fmt(actual) + " to match " + String(pat));
    };
    const length = (n) => check(actual !== null && actual !== undefined && actual.length === n, "expected " + __fmt(actual) + " to have length " + n + " but got " + __fmt(actual && actual.length));
    const property = (name, ...rest) => {
      const has = actual !== null && actual !== undefined && Object.prototype.hasOwnProperty.call(Object(actual), name);
      check(has, "expected " + __fmt(actual) + " to have property " + name);
      if (has && rest.length > 0) check(__deepEq(actual[name], rest[0]), "expected property " + name + " to equal " + __fmt(rest[0]) + " but got " + __fmt(actual[name]));
    };
    const member = (v) => check(Array.isArray(actual) && actual.some((x) => __deepEq(x, v)), "expected " + __fmt(actual) + " to have member " + __fmt(v));
    const members = (arr) => check(Array.isArray(actual) && Array.isArray(arr) && arr.every((v) => actual.some((x) => __deepEq(x, v))), "expected " + __fmt(actual) + " to have members " + __fmt(arr));
    const keys = (ks) => {
      const have = actual && typeof actual === "object" ? Object.keys(actual) : [];
      const want = Array.isArray(ks) ? ks : ks && typeof ks === "object" ? Object.keys(ks) : [];
      check(want.length === have.length && want.every((k) => have.includes(k)), "expected keys " + __fmt(have) + " to equal " + __fmt(want));
    };
    const be = {};
    const def = (name, cond, msg) => { Object.defineProperty(be, name, { enumerable: true, get: () => { check(cond, msg); return true; } }); };
    def("true", actual === true, "expected " + __fmt(actual) + " to be true");
    def("false", actual === false, "expected " + __fmt(actual) + " to be false");
    def("null", actual === null, "expected " + __fmt(actual) + " to be null");
    def("undefined", actual === undefined, "expected " + __fmt(actual) + " to be undefined");
    def("exist", actual !== undefined && actual !== null, "expected " + __fmt(actual) + " to exist");
    def("ok", !!actual, "expected " + __fmt(actual) + " to be truthy");
    def("empty", (typeof actual === "string" || Array.isArray(actual)) ? actual.length === 0 : actual && typeof actual === "object" ? Object.keys(actual).length === 0 : false, "expected " + __fmt(actual) + " to be empty");
    if (isResp) {
      Object.defineProperty(be, "success", { enumerable: true, get: () => { check(actual.ok(), "expected response to be successful (2xx) but got " + actual.status()); return true; } });
      Object.defineProperty(be, "error", { enumerable: true, get: () => { check(actual.status() >= 400, "expected response to be an error but got " + actual.status()); return true; } });
    }
    be.a = (t) => check(__typeOf(actual) === t, "expected " + __fmt(actual) + " to be a " + t + " but got " + __typeOf(actual));
    be.an = be.a;
    be.instanceOf = (ctor) => check(actual instanceof ctor, "expected " + __fmt(actual) + " to be an instance of " + (ctor && ctor.name ? ctor.name : ctor));
    be.equal = equal;
    be.eql = equal;
    be.above = above;
    be.below = below;
    be.least = least;
    be.most = most;
    be.gt = above;
    be.lt = below;
    be.gte = least;
    be.lte = most;
    be.greaterThan = above;
    be.lessThan = below;
    be.includes = include;
    be.contains = include;
    be.member = member;
    be.members = members;
    be.keys = keys;
    be.lengthOf = length;
    be.oneOf = (arr) => check(Array.isArray(arr) && arr.some((v) => __deepEq(actual, v)), "expected " + __fmt(actual) + " to be one of " + __fmt(arr));
    be.closeTo = (e, delta) => check(typeof actual === "number" && Math.abs(actual - e) <= delta, "expected " + __fmt(actual) + " to be close to " + __fmt(e) + " within " + __fmt(delta));
    be.string = (sub) => check(typeof actual === "string" && actual.includes(String(sub)), "expected " + __fmt(actual) + " to be a string containing " + __fmt(sub));
    be.respondTo = (name) => check(actual !== null && actual !== undefined && typeof actual[name] === "function", "expected " + __fmt(actual) + " to respond to " + name);
    be.include = include;
    be.match = match;
    be.length = length;
    be.property = property;
    const have = {
      length: length,
      lengthOf: length,
      property: property,
      member: member,
      members: members,
      keys: keys,
      all: { keys: keys },
      any: { keys: keys },
      status: (code) => { check(isResp && actual.status() === code, "expected response status " + code + " but got " + (isResp ? actual.status() : "a non-response value")); },
      header: (name, ...rest) => {
        if (!isResp) { check(false, "expected a response"); return; }
        const hv = actual.header(name);
        check(hv !== undefined, "expected response to have header " + name);
        if (rest.length > 0) check(hv === rest[0], "expected header " + name + " to be " + __fmt(rest[0]) + " but got " + __fmt(hv));
      },
      body: (expected) => {
        if (!isResp) { check(false, "expected a response"); return; }
        if (typeof expected === "string") check(actual.bodyText().includes(expected), "expected response body to include " + __fmt(expected));
        else check(__deepEq(actual.body(), expected), "expected response body to deeply equal " + __fmt(expected));
      },
      jsonBodyMember: (path, ...rest) => {
        if (!isResp) { check(false, "expected a response"); return; }
        let cur = actual.body();
        const parts = String(path).split(".").filter((p) => p.length > 0);
        for (const p of parts) cur = cur !== null && cur !== undefined ? cur[p] : undefined;
        check(cur !== undefined, "expected response JSON to have member " + path);
        if (rest.length > 0) check(__deepEq(cur, rest[0]), "expected response JSON member " + path + " to equal " + __fmt(rest[0]) + " but got " + __fmt(cur));
      },
    };
    return {
      equal: equal,
      eql: equal,
      deep: { equal: equal },
      include: include,
      includes: include,
      contain: include,
      contains: include,
      above: above,
      below: below,
      least: least,
      most: most,
      greaterThan: above,
      gt: above,
      lessThan: below,
      lt: below,
      gte: least,
      lte: most,
      match: match,
      length: length,
      lengthOf: length,
      property: property,
      member: member,
      members: members,
      keys: keys,
      oneOf: (arr) => check(Array.isArray(arr) && arr.some((v) => __deepEq(actual, v)), "expected " + __fmt(actual) + " to be one of " + __fmt(arr)),
      closeTo: (e, delta) => check(typeof actual === "number" && Math.abs(actual - e) <= delta, "expected " + __fmt(actual) + " to be close to " + __fmt(e) + " within " + __fmt(delta)),
      string: (sub) => check(typeof actual === "string" && actual.includes(String(sub)), "expected " + __fmt(actual) + " to be a string containing " + __fmt(sub)),
      respondTo: (name) => check(actual !== null && actual !== undefined && typeof actual[name] === "function", "expected " + __fmt(actual) + " to respond to " + name),
      have: have,
      be: be,
    };
  };
  const pos = mk(false);
  const neg = mk(true);
  pos.to = pos;
  neg.to = neg;
  pos.not = neg;
  neg.not = pos;
  return pos;
};
globalThis.assert = (cond, msg) => { if (!cond) throw new Error(msg || "assertion failed"); };
globalThis.assert.ok = (v, msg) => { if (!v) throw new Error(msg || "expected value to be truthy, got " + __fmt(v)); };
globalThis.assert.equal = (a, b, msg) => { if (!__deepEq(a, b)) throw new Error(msg || "expected " + __fmt(a) + " to deeply equal " + __fmt(b)); };
globalThis.assert.deepEqual = globalThis.assert.equal;
globalThis.assert.strictEqual = (a, b, msg) => { if (a !== b) throw new Error(msg || "expected " + __fmt(a) + " to strictly equal " + __fmt(b)); };
globalThis.assert.notEqual = (a, b, msg) => { if (__deepEq(a, b)) throw new Error(msg || "expected values to not be equal"); };
globalThis.assert.notStrictEqual = (a, b, msg) => { if (a === b) throw new Error(msg || "expected values to not be strictly equal"); };
globalThis.assert.match = (str, pat, msg) => {
  const ok = typeof str === "string" && (pat instanceof RegExp ? pat.test(str) : str.includes(String(pat)));
  if (!ok) throw new Error(msg || "expected " + __fmt(str) + " to match " + String(pat));
};
globalThis.assert.throws = (fn, msg) => {
  let threw = false;
  try { fn(); } catch (e) { threw = true; }
  if (!threw) throw new Error(msg || "expected function to throw");
};
globalThis.assert.fail = (msg) => { throw new Error(msg || "assert.fail()"); };
globalThis.crypto = {
  md5: (t) => __hostHash("md5", String(t)),
  sha1: (t) => __hostHash("sha1", String(t)),
  sha256: (t) => __hostHash("sha256", String(t)),
  sha512: (t) => __hostHash("sha512", String(t)),
  hmacSha256: (k, t) => __hostHmac("sha256", String(k), String(t)),
  hmacSha1: (k, t) => __hostHmac("sha1", String(k), String(t)),
  hmacMd5: (k, t) => __hostHmac("md5", String(k), String(t)),
  hmacSha512: (k, t) => __hostHmac("sha512", String(k), String(t)),
  base64Encode: (t) => __hostB64Encode(String(t)),
  base64Decode: (t) => __hostB64Decode(String(t)),
  hexEncode: (t) => __hostHexEncode(String(t)),
  hexDecode: (t) => __hostHexDecode(String(t)),
};
const __word = (s) => ({ __str: String(s), toString: () => String(s) });
const __algoName = (a) => {
  const l = String(__cw(a)).toLowerCase();
  if (l.includes("512")) return "sha512";
  if (l.includes("md5")) return "md5";
  if (l.includes("sha1")) return "sha1";
  return "sha256";
};
globalThis.CryptoJS = {
  MD5: (m) => __word(__hostHash("md5", __cw(m))),
  SHA1: (m) => __word(__hostHash("sha1", __cw(m))),
  SHA256: (m) => __word(__hostHash("sha256", __cw(m))),
  SHA512: (m) => __word(__hostHash("sha512", __cw(m))),
  HMAC: (m, k, algo) => __word(__hostHmac(__algoName(algo), __cw(k), __cw(m))),
  AES: {
    encrypt: (text, pass) => __word(__hostAesEncryptPass(__cw(text), __cw(pass))),
    decrypt: (cipher, pass) => __word(__hostAesDecryptPass(__cw(cipher), __cw(pass))),
  },
  enc: {
    Hex: { parse: (h) => __word(__hostHexDecode(String(h))), stringify: (w) => __hostHexEncode(__cw(w)) },
    Utf8: { parse: (s) => __word(String(s)), stringify: (w) => __cw(w) },
    Base64: { parse: (b) => __word(__hostB64Decode(String(b))), stringify: (w) => __hostB64Encode(__cw(w)) },
  },
};
if (typeof globalThis.btoa !== "function") globalThis.btoa = (t) => __hostB64Encode(String(t));
if (typeof globalThis.atob !== "function") globalThis.atob = (t) => __hostB64Decode(String(t));
globalThis.xml2Json = (t) => JSON.parse(__hostXmlToJson(String(t)));
globalThis.parseXml = globalThis.xml2Json;
globalThis.setTimeout = (fn) => { fn(); return 0; };
globalThis.clearTimeout = () => {};
`
