package apiclient

import (
	"fmt"
	"strconv"
	"strings"
)

// Block is one .bru text block: a header ("body:json", "auth:bearer",
// "vars:pre-request") and its indented content lines.
type Block struct {
	Name  string   // before ':'
	Sub   string   // after ':' ("" when none)
	Lines []string // content lines (leading indent stripped)
	List  bool     // [ ] list block (vars:secret)
	Raw   string   // original header line for unknown blocks
}

// Header renders the block header.
func (b *Block) Header() string {
	if b.Sub != "" {
		return b.Name + ":" + b.Sub
	}
	return b.Name
}

// KVLines parses "key: value" lines preserving order (lines without a
// colon are skipped — they belong to raw blocks).
func (b *Block) KVLines() []KV {
	var out []KV
	for _, ln := range b.Lines {
		k, v, ok := strings.Cut(ln, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		out = append(out, KV{Key: key, Value: strings.TrimSpace(v), Enabled: true})
	}
	return out
}

// Text joins raw content lines.
func (b *Block) Text() string { return strings.Join(b.Lines, "\n") }

// ParseBru parses .bru text into blocks. Tolerates CRLF, blank lines
// between blocks and unknown blocks (preserved by callers).
func ParseBru(data string) ([]*Block, error) {
	data = strings.ReplaceAll(data, "\r\n", "\n")
	lines := strings.Split(data, "\n")
	var blocks []*Block
	var cur *Block
	flush := func() {
		if cur != nil {
			blocks = append(blocks, cur)
			cur = nil
		}
	}
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if cur == nil {
			if trimmed == "" {
				continue
			}
			name, sub, list, err := parseBlockHeader(trimmed)
			if err != nil {
				return nil, fmt.Errorf("bru: %s", err)
			}
			cur = &Block{Name: name, Sub: sub, List: list, Raw: trimmed}
			continue
		}
		// Inside a block: a line "{" index? Blocks end with "}" or "]"
		// at column 0 (no leading whitespace).
		if ln == "}" || ln == "]" {
			flush()
			continue
		}
		content := ln
		if strings.HasPrefix(content, "  ") {
			content = content[2:]
		} else if strings.HasPrefix(content, "\t") {
			content = content[1:]
		}
		cur.Lines = append(cur.Lines, content)
	}
	flush()
	return blocks, nil
}

func parseBlockHeader(line string) (name, sub string, list bool, err error) {
	opensBrace := strings.HasSuffix(line, "{")
	opensList := strings.HasSuffix(line, "[")
	if !opensBrace && !opensList {
		return "", "", false, fmt.Errorf("expected block header ending in { or [, got %q", line)
	}
	h := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(line, "{"), "["))
	h = strings.TrimSpace(h)
	if h == "" {
		return "", "", false, fmt.Errorf("empty block header")
	}
	if n, s, ok := strings.Cut(h, ":"); ok {
		return strings.TrimSpace(n), strings.TrimSpace(s), opensList, nil
	}
	return h, "", opensList, nil
}

// WriteBru serializes blocks: header line, 2-space indented content,
// closing brace, blank line between blocks.
func WriteBru(blocks []*Block) string {
	var b strings.Builder
	for i, blk := range blocks {
		if i > 0 {
			b.WriteString("\n")
		}
		open := "{"
		closeMark := "}"
		if blk.List {
			open = "["
			closeMark = "]"
		}
		b.WriteString(blk.Header())
		b.WriteString(" ")
		b.WriteString(open)
		b.WriteString("\n")
		for _, ln := range blk.Lines {
			if ln == "" {
				b.WriteString("\n")
			} else {
				b.WriteString("  ")
				b.WriteString(ln)
				b.WriteString("\n")
			}
		}
		b.WriteString(closeMark)
		b.WriteString("\n")
	}
	return b.String()
}

func kvBlock(name, sub string, kvs []KV) *Block {
	lines := make([]string, 0, len(kvs))
	for _, kv := range kvs {
		if !kv.Enabled {
			lines = append(lines, "# "+kv.Key+": "+kv.Value)
			continue
		}
		lines = append(lines, kv.Key+": "+kv.Value)
	}
	return &Block{Name: name, Sub: sub, Lines: lines}
}

func textBlock(name, sub, text string) *Block {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return &Block{Name: name, Sub: sub, Lines: strings.Split(text, "\n")}
}

func findBlock(blocks []*Block, name, sub string) *Block {
	for _, b := range blocks {
		if b.Name == name && (sub == "" || b.Sub == sub) {
			return b
		}
	}
	return nil
}

func kvMap(kvs []KV) map[string]string {
	m := map[string]string{}
	for _, kv := range kvs {
		m[kv.Key] = kv.Value
	}
	return m
}

// RequestToBru renders a request in Bruno .bru format.
func RequestToBru(req *Request) string {
	var blocks []*Block
	meta := &Block{Name: "meta"}
	meta.Lines = append(meta.Lines, "name: "+req.Name)
	typ := "http"
	if req.Body.Kind == BodyGraphQL {
		typ = "graphql"
	}
	meta.Lines = append(meta.Lines, "type: "+typ)
	if req.Seq != 0 {
		meta.Lines = append(meta.Lines, "seq: "+strconv.Itoa(req.Seq))
	}
	blocks = append(blocks, meta)

	method := strings.ToLower(req.Method)
	if method == "" {
		method = "get"
	}
	mb := &Block{Name: method}
	mb.Lines = append(mb.Lines, "url: "+req.URL)
	if req.Body.Kind != "" {
		mb.Lines = append(mb.Lines, "body: "+bruBodyName(req.Body))
	}
	if req.Auth != nil && req.Auth.Type != AuthNone {
		mb.Lines = append(mb.Lines, "auth: "+string(req.Auth.Type))
	}
	blocks = append(blocks, mb)

	// Path params first (Bruno puts them in their own block).
	var pathParams, queryParams []KV
	for _, p := range req.Params {
		kv := KV{Key: p.Key, Value: p.Value, Enabled: p.Enabled}
		if p.Type == "path" {
			pathParams = append(pathParams, kv)
		} else {
			queryParams = append(queryParams, kv)
		}
	}
	if len(pathParams) > 0 {
		blocks = append(blocks, kvBlock("path", "", pathParams))
	}
	if len(queryParams) > 0 {
		blocks = append(blocks, kvBlock("query", "", queryParams))
	}
	if len(req.Headers) > 0 {
		blocks = append(blocks, kvBlock("headers", "", req.Headers))
	}
	if req.Auth != nil && req.Auth.Type != AuthNone {
		if blk := authToBruBlock(req.Auth); blk != nil {
			blocks = append(blocks, blk)
		}
	}
	switch req.Body.Kind {
	case BodyRaw:
		sub := subForContentType(req.Body.ContentType)
		if req.Body.ContentType == "" {
			// No explicit type: JSON-looking content defaults to json,
			// anything else stays text (Bruno's own default choice).
			if LooksLikeJSON(req.Body.Content) {
				sub = "json"
			}
		}
		blocks = append(blocks, textBlock("body", sub, req.Body.Content))
	case BodyGraphQL:
		blocks = append(blocks, textBlock("body", "graphql", req.Body.Content))
		if req.Body.Variables != "" {
			blocks = append(blocks, textBlock("body", "graphql:vars", req.Body.Variables))
		}
	case BodyForm:
		blocks = append(blocks, kvBlock("body", "form-urlencoded", req.Body.Form))
	case BodyMultipart:
		mp := &Block{Name: "body", Sub: "multipart-form"}
		for _, part := range req.BodyMultipartLines() {
			mp.Lines = append(mp.Lines, part)
		}
		blocks = append(blocks, mp)
	case BodyFile:
		blocks = append(blocks, textBlock("body", "file", req.Body.FilePath))
	}
	if len(req.VarsPreRequest) > 0 {
		blocks = append(blocks, kvBlock("vars", "pre-request", req.VarsPreRequest))
	}
	if len(req.VarsPostResponse) > 0 {
		blocks = append(blocks, kvBlock("vars", "post-response", req.VarsPostResponse))
	}
	if req.ScriptPreRequest != "" {
		blocks = append(blocks, textBlock("script", "pre-request", req.ScriptPreRequest))
	}
	if req.ScriptPostResponse != "" {
		blocks = append(blocks, textBlock("script", "post-response", req.ScriptPostResponse))
	}
	if req.Tests != "" {
		blocks = append(blocks, textBlock("tests", "", req.Tests))
	}
	if sb := assertionsBlock(req); sb != nil {
		blocks = append(blocks, sb)
	}
	// Settings block when anything non-default is set.
	if req.TimeoutMs != 0 || req.FollowRedirects != nil || req.EncodeURL || req.InsecureVerify {
		sb := &Block{Name: "settings"}
		if req.TimeoutMs != 0 {
			sb.Lines = append(sb.Lines, "timeout: "+strconv.Itoa(req.TimeoutMs))
		}
		if req.FollowRedirects != nil {
			sb.Lines = append(sb.Lines, "followRedirects: "+strconv.FormatBool(*req.FollowRedirects))
		}
		if req.EncodeURL {
			sb.Lines = append(sb.Lines, "encodeUrl: true")
		}
		if req.InsecureVerify {
			sb.Lines = append(sb.Lines, "insecureVerifyTLS: true")
		}
		blocks = append(blocks, sb)
	}
	if req.Docs != "" {
		blocks = append(blocks, textBlock("docs", "", req.Docs))
	}
	// Unknown blocks preserved (sorted by header for deterministic output).
	if len(req.ExtraBlocks) > 0 {
		keys := make([]string, 0, len(req.ExtraBlocks))
		for k := range req.ExtraBlocks {
			keys = append(keys, k)
		}
		sortStrings(keys)
		for _, k := range keys {
			blocks = append(blocks, req.ExtraBlocks[k])
		}
	}
	return WriteBru(blocks)
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// BodyMultipartLines renders parts as "key: value" / "key: @file(path)".
func (r *Request) BodyMultipartLines() []string {
	var out []string
	for _, part := range r.Body.Multipart {
		prefix := ""
		if !part.Enabled {
			prefix = "# "
		}
		if part.Type == "file" {
			out = append(out, prefix+part.Key+": @file("+part.FilePath+")")
		} else {
			out = append(out, prefix+part.Key+": "+part.Value)
		}
	}
	return out
}

func authToBruBlock(a *Auth) *Block {
	if a == nil {
		return nil
	}
	blk := &Block{Name: "auth", Sub: string(a.Type)}
	add := func(k, v string) {
		if v != "" {
			blk.Lines = append(blk.Lines, k+": "+v)
		}
	}
	switch a.Type {
	case AuthBasic:
		add("username", a.Username)
		add("password", a.Password)
	case AuthBearer:
		add("token", a.Token)
	case AuthAPIKey:
		add("key", a.Key)
		add("value", a.Value)
		add("in", a.In)
	case AuthOAuth2:
		add("grant_type", a.GrantType)
		add("token_url", a.TokenURL)
		add("client_id", a.ClientID)
		add("client_secret", a.ClientSecret)
		add("scope", a.Scope)
		add("access_token", a.Token)
	default:
		return nil
	}
	if len(blk.Lines) == 0 {
		return nil
	}
	return blk
}

// ParseBruRequest parses request .bru text into a Request.
func ParseBruRequest(data string) (*Request, error) {
	blocks, err := ParseBru(data)
	if err != nil {
		return nil, err
	}
	req := &Request{ExtraBlocks: map[string]*Block{}}
	methods := map[string]bool{"get": true, "post": true, "put": true, "patch": true, "delete": true, "head": true, "options": true}
	var methodBlock *Block
	for _, blk := range blocks {
		lname := strings.ToLower(blk.Name)
		switch {
		case lname == "meta":
			m := kvMap(blk.KVLines())
			req.Name = m["name"]
			if s, ok := m["seq"]; ok {
				req.Seq, _ = strconv.Atoi(s)
			}
		case methods[lname]:
			methodBlock = blk
			req.Method = strings.ToUpper(lname)
			m := kvMap(blk.KVLines())
			req.URL = m["url"]
			if b, ok := m["body"]; ok && b != "" && b != "none" {
				req.Body.Kind = bruBodyKind(b)
				if req.Body.Kind == BodyRaw {
					req.Body.ContentType = contentTypeForSub(b)
				}
			}
			if a, ok := m["auth"]; ok && a != "" && a != "none" {
				if req.Auth == nil {
					req.Auth = &Auth{}
				}
				req.Auth.Type = AuthKind(a)
			}
		case lname == "query":
			for _, kv := range blk.KVLines() {
				req.Params = append(req.Params, Param{Key: kv.Key, Value: kv.Value, Type: "query", Enabled: kv.Enabled})
			}
		case lname == "path":
			for _, kv := range blk.KVLines() {
				req.Params = append(req.Params, Param{Key: kv.Key, Value: kv.Value, Type: "path", Enabled: kv.Enabled})
			}
		case lname == "headers":
			req.Headers = append(req.Headers, blk.KVLines()...)
		case lname == "auth":
			req.Auth = parseAuthBlock(blk)
		case lname == "body":
			parseBodyBlock(req, blk)
		case lname == "vars" && blk.Sub == "pre-request":
			req.VarsPreRequest = append(req.VarsPreRequest, blk.KVLines()...)
		case lname == "vars" && blk.Sub == "post-response":
			req.VarsPostResponse = append(req.VarsPostResponse, blk.KVLines()...)
		case lname == "script" && blk.Sub == "pre-request":
			req.ScriptPreRequest = blk.Text()
		case lname == "script" && blk.Sub == "post-response":
			req.ScriptPostResponse = blk.Text()
		case lname == "tests" && blk.Sub == "":
			req.Tests = blk.Text()
		case lname == "assertions":
			parseAssertionsBlock(req, blk)
		case lname == "settings":
			m := kvMap(blk.KVLines())
			if v, ok := m["timeout"]; ok {
				req.TimeoutMs, _ = strconv.Atoi(v)
			}
			if v, ok := m["followRedirects"]; ok {
				b := v == "true"
				req.FollowRedirects = &b
			}
			if m["encodeUrl"] == "true" {
				req.EncodeURL = true
			}
			if m["insecureVerifyTLS"] == "true" {
				req.InsecureVerify = true
			}
		case lname == "docs":
			req.Docs = blk.Text()
		default:
			req.ExtraBlocks[blk.Header()] = blk
		}
	}
	_ = methodBlock
	if req.Method == "" {
		req.Method = "GET"
	}
	if req.Auth == nil {
		req.Auth = &Auth{}
	}
	return req, nil
}

func parseAuthBlock(blk *Block) *Auth {
	a := &Auth{Type: AuthKind(blk.Sub)}
	m := kvMap(blk.KVLines())
	a.Username = m["username"]
	a.Password = m["password"]
	a.Token = m["token"]
	if a.Token == "" {
		a.Token = m["access_token"]
	}
	a.Key = m["key"]
	a.Value = m["value"]
	a.In = m["in"]
	a.TokenURL = m["token_url"]
	a.ClientID = m["client_id"]
	a.ClientSecret = m["client_secret"]
	a.Scope = m["scope"]
	a.GrantType = m["grant_type"]
	return a
}

// bruBodyKind maps the method-block "body:" value to a BodyKind.
func bruBodyKind(s string) BodyKind {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "json", "xml", "text", "html", "spa", "raw":
		return BodyRaw
	case "form-urlencoded", "form":
		return BodyForm
	case "multipart-form", "multipart":
		return BodyMultipart
	case "graphql":
		return BodyGraphQL
	case "file":
		return BodyFile
	}
	return BodyKind(s)
}

// bruBodyName is the inverse for the method block.
func bruBodyName(b Body) string {
	switch b.Kind {
	case BodyRaw:
		return subForContentType(b.ContentType)
	case BodyGraphQL:
		return "graphql"
	case BodyForm:
		return "form-urlencoded"
	case BodyMultipart:
		return "multipart-form"
	case BodyFile:
		return "file"
	}
	return string(b.Kind)
}

func subForContentType(ct string) string {
	ct = strings.ToLower(strings.Split(ct, ";")[0])
	ct = strings.TrimSpace(ct)
	switch ct {
	case "application/json", "application/graphql":
		return "json"
	case "application/xml", "text/xml":
		return "xml"
	case "text/html":
		return "html"
	case "text/plain", "":
		return "text"
	}
	if strings.Contains(ct, "json") {
		return "json"
	}
	if strings.Contains(ct, "xml") {
		return "xml"
	}
	return "text"
}

func parseBodyBlock(req *Request, blk *Block) {
	sub := strings.ToLower(blk.Sub)
	switch {
	case sub == "form-urlencoded":
		req.Body.Kind = BodyForm
		req.Body.Form = blk.KVLines()
	case sub == "multipart-form":
		req.Body.Kind = BodyMultipart
		for _, ln := range blk.Lines {
			enabled := true
			line := ln
			if strings.HasPrefix(line, "# ") {
				enabled = false
				line = line[2:]
			}
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			part := MultipartPart{Key: k, Enabled: enabled, Type: "text"}
			if strings.HasPrefix(v, "@file(") && strings.HasSuffix(v, ")") {
				part.Type = "file"
				part.FilePath = v[len("@file(") : len(v)-1]
			} else {
				part.Value = v
			}
			req.Body.Multipart = append(req.Body.Multipart, part)
		}
	case sub == "graphql:vars":
		req.Body.Variables = blk.Text()
	case sub == "graphql":
		req.Body.Kind = BodyGraphQL
		req.Body.Content = blk.Text()
	case sub == "file":
		req.Body.Kind = BodyFile
		req.Body.FilePath = strings.TrimSpace(blk.Text())
	default:
		// body:json / body:xml / body:text … raw text bodies.
		if req.Body.Kind == "" {
			req.Body.Kind = BodyRaw
		}
		req.Body.Content = blk.Text()
		if req.Body.ContentType == "" {
			req.Body.ContentType = contentTypeForSub(sub)
		}
	}
}
