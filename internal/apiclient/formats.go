package apiclient

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// --- Postman Collection v2.1 ---

type postmanCollection struct {
	Info struct {
		Name string `json:"name"`
	} `json:"info"`
	Item []postmanItem `json:"item"`
}

type postmanItem struct {
	Name     string          `json:"name"`
	Item     []postmanItem   `json:"item,omitempty"`
	Request  *postmanReq     `json:"request,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
}

type postmanReq struct {
	Method string          `json:"method"`
	Header []postmanKV     `json:"header,omitempty"`
	URL    json.RawMessage `json:"url,omitempty"`
	Body   *postmanBody    `json:"body,omitempty"`
	Auth   *postmanAuth    `json:"auth,omitempty"`
}

type postmanKV struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Enabled *bool  `json:"disabled"` // postman uses "disabled"
}

type postmanBody struct {
	Mode    string `json:"mode,omitempty"`
	Raw     string `json:"raw,omitempty"`
	GraphQL *struct {
		Query     string `json:"query"`
		Variables string `json:"variables"`
	} `json:"graphql,omitempty"`
	Form       []postmanForm `json:"form,omitempty"`
	URLencoded []postmanKV   `json:"urlencoded,omitempty"`
	File       struct {
		Src string `json:"src"`
	} `json:"file,omitempty"`
}

type postmanForm struct {
	Key     string `json:"key"`
	Value   string `json:"value,omitempty"`
	Type    string `json:"type,omitempty"` // text|file
	Src     string `json:"src,omitempty"`
	Enabled *bool  `json:"disabled"`
}

type postmanAuth struct {
	Type   string          `json:"type"`
	Basic  []postmanKVPair `json:"basic,omitempty"`
	Bearer []postmanKVPair `json:"bearer,omitempty"`
	APIKey []postmanKVPair `json:"apikey,omitempty"`
	OAuth2 []postmanKVPair `json:"oauth2,omitempty"`
}

type postmanKVPair struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
}

func pmKVEnabled(disabled *bool) bool {
	if disabled == nil {
		return true
	}
	return !*disabled
}

// ImportPostman parses a Postman Collection v2.1 JSON export into a
// Collection (in-memory; Root empty — the caller saves it to disk).
func ImportPostman(data []byte) (*Collection, error) {
	var pc postmanCollection
	if err := json.Unmarshal(data, &pc); err != nil {
		return nil, fmt.Errorf("postman: %w", err)
	}
	c := &Collection{Name: pc.Info.Name}
	c.Items = pmItems(pc.Item)
	return c, nil
}

func pmItems(items []postmanItem) []Item {
	var out []Item
	for _, it := range items {
		if it.Request != nil {
			out = append(out, Item{Request: pmRequest(it)})
			continue
		}
		f := &Folder{Name: it.Name}
		f.Items = pmItems(it.Item)
		out = append(out, Item{Folder: f})
	}
	return out
}

func pmRequest(it postmanItem) *Request {
	r := &Request{Name: it.Name, Method: strings.ToUpper(it.Request.Method)}
	if r.Method == "" {
		r.Method = "GET"
	}
	// URL: string or object {raw, query[], variable[]}
	var rawURL string
	var urlObj struct {
		Raw      string      `json:"raw"`
		Query    []postmanKV `json:"query"`
		Variable []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"variable"`
	}
	if len(it.Request.URL) > 0 {
		var s string
		if err := json.Unmarshal(it.Request.URL, &s); err == nil {
			rawURL = s
		} else if err := json.Unmarshal(it.Request.URL, &urlObj); err == nil {
			rawURL = urlObj.Raw
			for _, q := range urlObj.Query {
				r.Params = append(r.Params, Param{Key: q.Key, Value: q.Value, Type: "query", Enabled: pmKVEnabled(q.Enabled)})
			}
			for _, v := range urlObj.Variable {
				r.Params = append(r.Params, Param{Key: v.Key, Value: v.Value, Type: "path", Enabled: true})
			}
		}
	}
	r.URL = rawURL
	for _, h := range it.Request.Header {
		r.Headers = append(r.Headers, KV{Key: h.Key, Value: h.Value, Enabled: pmKVEnabled(h.Enabled)})
	}
	if it.Request.Auth != nil {
		r.Auth = pmAuth(it.Request.Auth)
	}
	if it.Request.Body != nil {
		b := it.Request.Body
		switch b.Mode {
		case "raw":
			r.Body = Body{Kind: BodyRaw, Content: b.Raw}
		case "graphql":
			r.Body = Body{Kind: BodyGraphQL}
			if b.GraphQL != nil {
				r.Body.Content = b.GraphQL.Query
				r.Body.Variables = b.GraphQL.Variables
			}
		case "urlencoded":
			r.Body.Kind = BodyForm
			for _, f := range b.URLencoded {
				r.Body.Form = append(r.Body.Form, KV{Key: f.Key, Value: f.Value, Enabled: pmKVEnabled(f.Enabled)})
			}
		case "formdata":
			r.Body.Kind = BodyMultipart
			for _, f := range b.Form {
				part := MultipartPart{Key: f.Key, Enabled: pmKVEnabled(f.Enabled), Type: f.Type}
				if part.Type == "" {
					part.Type = "text"
				}
				if part.Type == "file" {
					part.FilePath = f.Src
				} else {
					part.Value = f.Value
				}
				r.Body.Multipart = append(r.Body.Multipart, part)
			}
		case "file":
			r.Body = Body{Kind: BodyFile, FilePath: b.File.Src}
		}
	}
	return r
}

func pmAuth(a *postmanAuth) *Auth {
	out := &Auth{Type: AuthKind(a.Type)}
	get := func(pairs []postmanKVPair, key string) string {
		for _, p := range pairs {
			if p.Key == key {
				return p.Value
			}
		}
		return ""
	}
	switch a.Type {
	case "basic":
		out.Username = get(a.Basic, "username")
		out.Password = get(a.Basic, "password")
	case "bearer":
		out.Token = get(a.Bearer, "token")
	case "apikey":
		out.Key = get(a.APIKey, "key")
		out.Value = get(a.APIKey, "value")
		out.In = get(a.APIKey, "in")
	case "oauth2":
		out.TokenURL = get(a.OAuth2, "accessTokenUrl")
		out.ClientID = get(a.OAuth2, "clientId")
		out.ClientSecret = get(a.OAuth2, "clientSecret")
		out.Scope = get(a.OAuth2, "scope")
		out.GrantType = get(a.OAuth2, "grantType")
		out.Token = get(a.OAuth2, "accessToken")
	}
	return out
}

// ExportPostman renders a Collection as Postman v2.1 JSON.
func ExportPostman(c *Collection) ([]byte, error) {
	pc := postmanCollection{}
	pc.Info.Name = c.Name
	pc.Item = pmExportItems(c.Items)
	return json.MarshalIndent(pc, "", "  ")
}

func pmExportItems(items []Item) []postmanItem {
	var out []postmanItem
	for _, it := range items {
		if it.Request != nil {
			out = append(out, postmanItem{Name: it.Request.Name, Request: pmExportReq(it.Request)})
		} else if it.Folder != nil {
			out = append(out, postmanItem{Name: it.Folder.Name, Item: pmExportItems(it.Folder.Items)})
		}
	}
	return out
}

func pmExportReq(r *Request) *postmanReq {
	pr := &postmanReq{Method: strings.ToUpper(r.Method)}
	for _, h := range r.Headers {
		d := !h.Enabled
		pr.Header = append(pr.Header, postmanKV{Key: h.Key, Value: h.Value, Enabled: &d})
	}
	// URL object with query/path params.
	type urlObj struct {
		Raw      string              `json:"raw"`
		Query    []postmanKV         `json:"query,omitempty"`
		Variable []map[string]string `json:"variable,omitempty"`
	}
	uo := urlObj{Raw: r.URL}
	for _, p := range r.Params {
		if p.Type == "path" {
			uo.Variable = append(uo.Variable, map[string]string{"key": p.Key, "value": p.Value})
		} else {
			d := !p.Enabled
			uo.Query = append(uo.Query, postmanKV{Key: p.Key, Value: p.Value, Enabled: &d})
		}
	}
	raw, _ := json.Marshal(uo)
	pr.URL = raw
	if r.Body.Kind == BodyRaw || r.Body.Kind == BodyGraphQL {
		pr.Body = &postmanBody{Mode: "raw", Raw: r.Body.Content}
		if r.Body.Kind == BodyGraphQL {
			pr.Body.Mode = "graphql"
			pr.Body.GraphQL = &struct {
				Query     string `json:"query"`
				Variables string `json:"variables"`
			}{Query: r.Body.Content, Variables: r.Body.Variables}
			pr.Body.Raw = ""
		}
	} else if r.Body.Kind == BodyForm {
		pr.Body = &postmanBody{Mode: "urlencoded"}
		for _, f := range r.Body.Form {
			d := !f.Enabled
			pr.Body.URLencoded = append(pr.Body.URLencoded, postmanKV{Key: f.Key, Value: f.Value, Enabled: &d})
		}
	} else if r.Body.Kind == BodyMultipart {
		pr.Body = &postmanBody{Mode: "formdata"}
		for _, p := range r.Body.Multipart {
			d := !p.Enabled
			f := postmanForm{Key: p.Key, Type: p.Type, Enabled: &d}
			if p.Type == "file" {
				f.Src = p.FilePath
			} else {
				f.Value = p.Value
			}
			pr.Body.Form = append(pr.Body.Form, f)
		}
	}
	if r.Auth != nil && r.Auth.Type != AuthNone {
		pa := &postmanAuth{Type: string(r.Auth.Type)}
		pair := func(pairs *[]postmanKVPair, k, v string) {
			*pairs = append(*pairs, postmanKVPair{Key: k, Value: v})
		}
		switch r.Auth.Type {
		case AuthBasic:
			pair(&pa.Basic, "username", r.Auth.Username)
			pair(&pa.Basic, "password", r.Auth.Password)
		case AuthBearer:
			pair(&pa.Bearer, "token", r.Auth.Token)
		case AuthAPIKey:
			pair(&pa.APIKey, "key", r.Auth.Key)
			pair(&pa.APIKey, "value", r.Auth.Value)
			pair(&pa.APIKey, "in", r.Auth.In)
		case AuthOAuth2:
			pair(&pa.OAuth2, "accessTokenUrl", r.Auth.TokenURL)
			pair(&pa.OAuth2, "clientId", r.Auth.ClientID)
			pair(&pa.OAuth2, "clientSecret", r.Auth.ClientSecret)
			pair(&pa.OAuth2, "scope", r.Auth.Scope)
			pair(&pa.OAuth2, "grantType", r.Auth.GrantType)
			pair(&pa.OAuth2, "accessToken", r.Auth.Token)
		}
		pr.Auth = pa
	}
	return pr
}

// --- cURL ---

// ParseCurl parses a curl command line into a Request.
func ParseCurl(command string) (*Request, error) {
	args, err := splitShell(command)
	if err != nil {
		return nil, err
	}
	if len(args) == 0 || args[0] != "curl" {
		return nil, fmt.Errorf("expected a curl command")
	}
	args = args[1:]
	r := &Request{Method: "GET", Auth: &Auth{}}
	var dataParts []string
	var formParts []string
	i := 0
	next := func() (string, error) {
		if i+1 >= len(args) {
			return "", fmt.Errorf("flag %s needs a value", args[i])
		}
		i++
		return args[i], nil
	}
	for i = 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-X" || a == "--request":
			v, err := next()
			if err != nil {
				return nil, err
			}
			r.Method = strings.ToUpper(v)
		case strings.HasPrefix(a, "--request="):
			r.Method = strings.ToUpper(strings.TrimPrefix(a, "--request="))
		case a == "-H" || a == "--header":
			v, err := next()
			if err != nil {
				return nil, err
			}
			k, val, ok := strings.Cut(v, ":")
			if ok {
				r.Headers = append(r.Headers, KV{Key: strings.TrimSpace(k), Value: strings.TrimSpace(val), Enabled: true})
			}
		case strings.HasPrefix(a, "--header="):
			v := strings.TrimPrefix(a, "--header=")
			if k, val, ok := strings.Cut(v, ":"); ok {
				r.Headers = append(r.Headers, KV{Key: strings.TrimSpace(k), Value: strings.TrimSpace(val), Enabled: true})
			}
		case a == "-d" || a == "--data" || a == "--data-raw" || a == "--data-binary" || a == "--data-ascii":
			v, err := next()
			if err != nil {
				return nil, err
			}
			dataParts = append(dataParts, v)
			if strings.HasPrefix(v, "@") {
				r.Body.Kind = BodyFile
				r.Body.FilePath = v[1:]
			}
		case strings.HasPrefix(a, "--data=") || strings.HasPrefix(a, "--data-raw="):
			dataParts = append(dataParts, a[strings.IndexByte(a, '=')+1:])
		case a == "-F" || a == "--form":
			v, err := next()
			if err != nil {
				return nil, err
			}
			formParts = append(formParts, v)
		case a == "-u" || a == "--user":
			v, err := next()
			if err != nil {
				return nil, err
			}
			if u, p, ok := strings.Cut(v, ":"); ok {
				r.Auth = &Auth{Type: AuthBasic, Username: u, Password: p}
			}
		case a == "--url":
			v, err := next()
			if err != nil {
				return nil, err
			}
			r.URL = v
		case a == "-b" || a == "--cookie":
			v, err := next()
			if err != nil {
				return nil, err
			}
			r.Headers = append(r.Headers, KV{Key: "Cookie", Value: v, Enabled: true})
		case strings.HasPrefix(a, "-") && a != "-":
			// Flags we ignore (-s, -k, -L, --compressed, -v …) and
			// flags with =values: skip token only.
			continue
		default:
			if r.URL == "" {
				r.URL = a
			}
		}
	}
	if len(formParts) > 0 {
		r.Body.Kind = BodyMultipart
		r.Method = "POST"
		for _, f := range formParts {
			if strings.HasPrefix(f, "@") {
				continue
			}
			k, v, ok := strings.Cut(f, ";")
			_ = k
			_ = v
			_ = ok
			// key=value;type=… or key=@file
			if eq := strings.Index(f, "="); eq >= 0 {
				key := f[:eq]
				val := f[eq+1:]
				if strings.HasPrefix(val, "@") {
					r.Body.Multipart = append(r.Body.Multipart, MultipartPart{Key: key, Type: "file", FilePath: val[1:], Enabled: true})
				} else {
					if semi := strings.Index(val, ";"); semi >= 0 {
						val = val[:semi]
					}
					r.Body.Multipart = append(r.Body.Multipart, MultipartPart{Key: key, Type: "text", Value: val, Enabled: true})
				}
			}
		}
	} else if len(dataParts) > 0 && r.Body.Kind != BodyFile {
		r.Body.Kind = BodyRaw
		r.Body.Content = strings.Join(dataParts, "&")
		if r.Method == "GET" {
			r.Method = "POST"
		}
	}
	if r.URL == "" {
		return nil, fmt.Errorf("curl command has no URL")
	}
	// Name from the URL path tail.
	if r.Name == "" {
		r.Name = curlRequestName(r.Method, r.URL)
	}
	return r, nil
}

func curlRequestName(method, rawURL string) string {
	seg := rawURL
	if i := strings.IndexAny(seg, "?#"); i >= 0 {
		seg = seg[:i]
	}
	parts := strings.Split(strings.Trim(seg, "/"), "/")
	last := parts[len(parts)-1]
	if last == "" || strings.Contains(last, "://") {
		last = "request"
	}
	// Strip {{template}} noise.
	last = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, last)
	return method + " " + strings.Trim(last, "-")
}

// ToCurl renders a request (prepared with empty scopes if scopes nil)
// as a shell curl command.
func ToCurl(req *Request, scopes Scopes) (string, error) {
	prep, err := Prepare(req, nil, scopes)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("curl")
	if prep.Method != "GET" {
		b.WriteString(" -X ")
		b.WriteString(prep.Method)
	}
	b.WriteString(" ")
	b.WriteString(shellQuote(prep.URL))
	for _, h := range prep.Headers {
		b.WriteString(" \\\n  -H ")
		b.WriteString(shellQuote(h.Key + ": " + h.Value))
	}
	if len(prep.Body) > 0 {
		if req.Body.Kind == BodyMultipart {
			b.WriteString(" \\\n  --form-string") // note: files need -F; forms are approximated as strings
			// Rebuild from parts for file fidelity.
			b.Reset()
			var sb strings.Builder
			sb.WriteString("curl")
			if prep.Method != "GET" {
				sb.WriteString(" -X " + prep.Method)
			}
			sb.WriteString(" " + shellQuote(prep.URL))
			for _, h := range prep.Headers {
				if strings.HasPrefix(strings.ToLower(h.Key), "content-type") {
					continue
				}
				sb.WriteString(" \\\n  -H " + shellQuote(h.Key+": "+h.Value))
			}
			for _, part := range req.Body.Multipart {
				if !part.Enabled {
					continue
				}
				if part.Type == "file" {
					sb.WriteString(" \\\n  -F " + shellQuote(part.Key+"=@"+part.FilePath))
				} else {
					sb.WriteString(" \\\n  -F " + shellQuote(part.Key+"="+part.Value))
				}
			}
			return sb.String(), nil
		}
		b.WriteString(" \\\n  --data-raw ")
		b.WriteString(shellQuote(string(prep.Body)))
	}
	return b.String(), nil
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsAny(s, " \t\n'\"\\$`!#&|;()<>*?[]{}") {
		// Safe bare token (URLs with ://, =, {{}} need quotes for {}).
		if !strings.Contains(s, "{") {
			return s
		}
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// splitShell tokenizes a shell command line (quotes + backslash), enough
// for pasted curl commands (line continuations handled).
func splitShell(s string) ([]string, error) {
	s = strings.ReplaceAll(s, "\\\n", " ")
	var out []string
	var cur strings.Builder
	inTok := false
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
			i++
		case c == '\'':
			inTok = true
			i++
			for i < len(s) && s[i] != '\'' {
				cur.WriteByte(s[i])
				i++
			}
			if i >= len(s) {
				return nil, fmt.Errorf("unterminated single quote")
			}
			i++
		case c == '"':
			inTok = true
			i++
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				cur.WriteByte(s[i])
				i++
			}
			if i >= len(s) {
				return nil, fmt.Errorf("unterminated double quote")
			}
			i++
		case c == '\\' && i+1 < len(s):
			inTok = true
			cur.WriteByte(s[i+1])
			i += 2
		default:
			inTok = true
			cur.WriteByte(c)
			i++
		}
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out, nil
}

// --- HAR export ---

type harLog struct {
	Log struct {
		Version string     `json:"version"`
		Creator harCreator `json:"creator"`
		Entries []harEntry `json:"entries"`
	} `json:"log"`
}

type harCreator struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type harEntry struct {
	StartedDateTime string `json:"startedDateTime"`
	Time            int64  `json:"time"`
	Request         harMsg `json:"request"`
	Response        harMsg `json:"response"`
}

type harMsg struct {
	Method      string      `json:"method,omitempty"`
	URL         string      `json:"url,omitempty"`
	HTTPVersion string      `json:"httpVersion,omitempty"`
	Status      int         `json:"status,omitempty"`
	StatusText  string      `json:"statusText,omitempty"`
	Headers     []harKV     `json:"headers"`
	Content     *harContent `json:"content,omitempty"`
}

type harKV struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type harContent struct {
	Size     int    `json:"size"`
	MimeType string `json:"mimeType"`
	Text     string `json:"text,omitempty"`
	Encoding string `json:"encoding,omitempty"`
}

// ExportHAR renders history entries as HAR 1.2 (responses come from the
// entry metadata; bodies are included when the caller attaches them via
// ResponseBodies — empty otherwise).
func ExportHAR(entries []HistoryEntry) ([]byte, error) {
	log := harLog{}
	log.Log.Version = "1.2"
	log.Log.Creator = harCreator{Name: "Flint", Version: "1"}
	for _, e := range entries {
		he := harEntry{
			StartedDateTime: e.At.Format("2006-01-02T15:04:05.000Z"),
			Time:            e.DurationMs,
		}
		he.Request = harMsg{Method: e.Method, URL: e.URL, HTTPVersion: "HTTP/1.1"}
		if e.Request != nil {
			for _, h := range e.Request.Headers {
				if h.Enabled {
					he.Request.Headers = append(he.Request.Headers, harKV{Name: h.Key, Value: h.Value})
				}
			}
			if e.Request.Body.Content != "" {
				he.Request.Content = &harContent{Size: len(e.Request.Body.Content), MimeType: e.Request.Body.ContentType, Text: e.Request.Body.Content}
			}
			if e.Request.Auth != nil && e.Request.Auth.Type == AuthBasic {
				cred := base64.StdEncoding.EncodeToString([]byte(e.Request.Auth.Username + ":" + e.Request.Auth.Password))
				he.Request.Headers = append(he.Request.Headers, harKV{Name: "Authorization", Value: "Basic " + cred})
			}
		}
		he.Response = harMsg{Status: e.StatusCode, StatusText: e.Status, HTTPVersion: "HTTP/1.1"}
		log.Log.Entries = append(log.Log.Entries, he)
	}
	return json.MarshalIndent(log, "", "  ")
}
