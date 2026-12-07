package apiclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Prepared is a fully-resolved request ready to send.
type Prepared struct {
	Method        string
	URL           string // final URL incl. query
	Headers       []KV   // resolved headers (incl. auth/content-type)
	Body          []byte
	BodyIsGraphQL bool
}

// Prepare resolves templates, auth inheritance, path/query params and
// the body into a Prepared request. authChain is folder→collection auth
// (first match wins after the request's own). Nothing is sent.
func Prepare(req *Request, authChain []*Auth, scopes Scopes) (*Prepared, error) {
	if req == nil {
		return nil, fmt.Errorf("no request")
	}
	resolve := func(s string) string { return ResolveTemplate(s, scopes) }

	method := strings.ToUpper(req.Method)
	if method == "" {
		method = "GET"
	}
	rawURL := resolve(req.URL)

	// Path params: :name segments replaced from enabled path Params,
	// then from variables.
	for _, p := range req.Params {
		if p.Type != "path" || !p.Enabled {
			continue
		}
		rawURL = strings.ReplaceAll(rawURL, ":"+p.Key, url.PathEscape(resolve(p.Value)))
	}
	// Remaining :name tokens from variables.
	rawURL = pathTokenRe.ReplaceAllStringFunc(rawURL, func(m string) string {
		name := m[1:]
		if v, ok := scopes.Lookup(name); ok {
			return url.PathEscape(ResolveTemplate(v, scopes))
		}
		return m
	})

	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %w", rawURL, err)
	}
	q := u.Query()
	for _, p := range req.Params {
		if p.Type == "path" || !p.Enabled {
			continue
		}
		q.Set(resolve(p.Key), resolve(p.Value))
	}
	u.RawQuery = q.Encode()

	// Headers (request wins over chain headers were merged by the UI;
	// here just the request's own, resolved).
	var headers []KV
	for _, h := range req.Headers {
		if h.Enabled {
			headers = append(headers, KV{Key: resolve(h.Key), Value: resolve(h.Value), Enabled: true})
		}
	}

	// Body per kind.
	var body []byte
	isGraphQL := req.Body.Kind == BodyGraphQL
	switch req.Body.Kind {
	case BodyNone:
	case BodyRaw:
		body = []byte(resolve(req.Body.Content))
		ct := req.Body.ContentType
		if ct == "" {
			ct = inferContentType(req.Body.Content, headers)
		}
		if ct != "" && !hasHeader(headers, "Content-Type") {
			headers = append(headers, KV{Key: "Content-Type", Value: ct, Enabled: true})
		}
	case BodyGraphQL:
		vars := resolve(strings.TrimSpace(req.Body.Variables))
		if vars == "" {
			vars = "{}"
		}
		payload := map[string]any{"query": resolve(req.Body.Content)}
		var varObj any
		if err := json.Unmarshal([]byte(vars), &varObj); err != nil {
			return nil, fmt.Errorf("graphql variables: %w", err)
		}
		payload["variables"] = varObj
		body, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		if !hasHeader(headers, "Content-Type") {
			headers = append(headers, KV{Key: "Content-Type", Value: "application/json", Enabled: true})
		}
	case BodyForm:
		vals := url.Values{}
		for _, f := range req.Body.Form {
			if f.Enabled {
				vals.Set(resolve(f.Key), resolve(f.Value))
			}
		}
		body = []byte(vals.Encode())
		if !hasHeader(headers, "Content-Type") {
			headers = append(headers, KV{Key: "Content-Type", Value: "application/x-www-form-urlencoded", Enabled: true})
		}
	case BodyMultipart:
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for _, part := range req.Body.Multipart {
			if !part.Enabled {
				continue
			}
			key := resolve(part.Key)
			if part.Type == "file" {
				path := resolve(part.FilePath)
				data, rerr := os.ReadFile(path)
				if rerr != nil {
					return nil, fmt.Errorf("multipart file %q: %w", part.Key, rerr)
				}
				fw, cerr := w.CreateFormFile(key, filepath.Base(path))
				if cerr != nil {
					return nil, cerr
				}
				if _, werr := fw.Write(data); werr != nil {
					return nil, werr
				}
			} else {
				if werr := w.WriteField(key, resolve(part.Value)); werr != nil {
					return nil, werr
				}
			}
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		body = buf.Bytes()
		headers = append(headers, KV{Key: "Content-Type", Value: w.FormDataContentType(), Enabled: true})
	case BodyFile:
		path := resolve(req.Body.FilePath)
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, fmt.Errorf("body file: %w", rerr)
		}
		body = data
	default:
		body = []byte(resolve(req.Body.Content))
	}

	// Auth (request → chain).
	auth := EffectiveAuth(req.Auth, authChain...)
	var authHeaders []KV
	var authQuery [][2]string
	switch auth.Type {
	case AuthBasic:
		cred := base64.StdEncoding.EncodeToString([]byte(resolve(auth.Username) + ":" + resolve(auth.Password)))
		authHeaders = append(authHeaders, KV{Key: "Authorization", Value: "Basic " + cred, Enabled: true})
	case AuthBearer:
		authHeaders = append(authHeaders, KV{Key: "Authorization", Value: "Bearer " + resolve(auth.Token), Enabled: true})
	case AuthAPIKey:
		if strings.EqualFold(auth.In, "query") {
			authQuery = append(authQuery, [2]string{resolve(auth.Key), resolve(auth.Value)})
		} else {
			authHeaders = append(authHeaders, KV{Key: resolve(auth.Key), Value: resolve(auth.Value), Enabled: true})
		}
	case AuthOAuth2:
		// Fetched at Execute time (needs ctx/http); Prepare only notes it
		// via a placeholder header replaced there.
		authHeaders = append(authHeaders, KV{Key: "Authorization", Value: oauthPlaceholder, Enabled: true})
	}
	if !hasHeader(headers, "Authorization") {
		headers = append(headers, authHeaders...)
	} else if auth.Type == AuthOAuth2 {
		// OAuth2 overrides an existing Authorization header.
		for i := range headers {
			if strings.EqualFold(headers[i].Key, "Authorization") {
				headers[i].Value = oauthPlaceholder
			}
		}
	}
	if len(authQuery) > 0 {
		qq := u.Query()
		for _, kv := range authQuery {
			qq.Set(kv[0], kv[1])
		}
		u.RawQuery = qq.Encode()
	}

	return &Prepared{Method: method, URL: u.String(), Headers: headers, Body: body, BodyIsGraphQL: isGraphQL}, nil
}

const oauthPlaceholder = "__FLINT_OAUTH2_TOKEN__"

var pathTokenRe = regexp.MustCompile(`:([A-Za-z_][A-Za-z0-9_]*)`)

func hasHeader(headers []KV, name string) bool {
	for _, h := range headers {
		if strings.EqualFold(h.Key, name) {
			return true
		}
	}
	return false
}

func inferContentType(content string, headers []KV) string {
	if hasHeader(headers, "Content-Type") {
		return ""
	}
	t := strings.TrimSpace(content)
	switch {
	case strings.HasPrefix(t, "{") || strings.HasPrefix(t, "["):
		return "application/json"
	case strings.HasPrefix(t, "<"):
		return "application/xml"
	}
	return "text/plain; charset=utf-8"
}

// Timing is the httptrace breakdown (zero fields = not observed).
type Timing struct {
	DNS     time.Duration
	Connect time.Duration
	TLS     time.Duration
	Wait    time.Duration // TTFB minus connect phases (approx)
	Total   time.Duration
}

// Cookie is one response cookie.
type Cookie struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	Expires  string
	HTTPOnly bool
	Secure   bool
}

// Response is one executed exchange.
type Response struct {
	StatusCode int
	Status     string
	Proto      string
	Headers    []KV // sorted by name for display stability
	Body       []byte
	BodyCapped bool // body exceeded the memory cap (prefix kept)
	Elapsed    time.Duration
	Timing     Timing
	Cookies    []Cookie
	FinalURL   string
	// TLS is filled for https responses ("subject / issuer / expires").
	TLS string
}

// ExecuteOptions tunes one send.
type ExecuteOptions struct {
	TimeoutMs      int // overrides request, 0 = request/30s
	Jar            http.CookieJar
	InsecureVerify bool
	ProxyURL       string
}

// Execute prepares and sends the request. OAuth2 client-credentials
// token fetch happens here (placeholder substitution).
func Execute(ctx context.Context, req *Request, authChain []*Auth, scopes Scopes, opts ExecuteOptions) (*Response, error) {
	prep, err := Prepare(req, authChain, scopes)
	if err != nil {
		return nil, err
	}
	// OAuth2 token substitution.
	auth := EffectiveAuth(req.Auth, authChain...)
	if auth.Type == AuthOAuth2 {
		token, terr := fetchOAuth2Token(ctx, auth, scopes, opts)
		if terr != nil {
			return nil, fmt.Errorf("oauth2 token: %w", terr)
		}
		for i := range prep.Headers {
			prep.Headers[i].Value = strings.ReplaceAll(prep.Headers[i].Value, oauthPlaceholder, "Bearer "+token)
		}
	}

	timeout := 30 * time.Second
	if req.TimeoutMs > 0 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	if opts.TimeoutMs > 0 {
		timeout = time.Duration(opts.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var dnsStart, connStart, tlsStart, wroteReq time.Time
	trace := &httptrace.ClientTrace{
		DNSStart:          func(httptrace.DNSStartInfo) { dnsStart = time.Now() },
		ConnectStart:      func(_, _ string) { connStart = time.Now() },
		TLSHandshakeStart: func() { tlsStart = time.Now() },
		WroteRequest:      func(httptrace.WroteRequestInfo) { wroteReq = time.Now() },
	}
	ctx = httptrace.WithClientTrace(ctx, trace)

	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: opts.InsecureVerify || req.InsecureVerify}, //nolint:gosec -- user opt-in per request
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        4,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	if opts.ProxyURL != "" {
		if pu, perr := url.Parse(opts.ProxyURL); perr == nil {
			transport.Proxy = http.ProxyURL(pu)
		}
	}
	follow := true
	if req.FollowRedirects != nil {
		follow = *req.FollowRedirects
	}
	client := &http.Client{Transport: transport, Jar: opts.Jar}
	if !follow {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	} else {
		client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
			if len(via) >= 20 {
				return fmt.Errorf("too many redirects (%d)", len(via))
			}
			return nil
		}
	}

	var bodyReader io.Reader
	if prep.Body != nil {
		bodyReader = bytes.NewReader(prep.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, prep.Method, prep.URL, bodyReader)
	if err != nil {
		return nil, err
	}
	for _, h := range prep.Headers {
		httpReq.Header.Set(h.Key, h.Value)
	}

	start := time.Now()
	resp, err := client.Do(httpReq)
	elapsed := time.Since(start)
	if err != nil {
		return &Response{Elapsed: elapsed}, err
	}
	defer resp.Body.Close()
	const maxBody = 16 << 20
	data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if rerr != nil {
		return &Response{Elapsed: elapsed, StatusCode: resp.StatusCode, Status: resp.Status}, rerr
	}
	out := &Response{
		StatusCode: resp.StatusCode,
		Status:     resp.Status,
		Proto:      resp.Proto,
		Body:       data,
		BodyCapped: len(data) > maxBody,
		Elapsed:    elapsed,
		FinalURL:   resp.Request.URL.String(),
	}
	if out.BodyCapped {
		out.Body = data[:maxBody]
	}
	// Headers sorted for stable display; multi-value joined with ", ".
	names := make([]string, 0, len(resp.Header))
	for k := range resp.Header {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		out.Headers = append(out.Headers, KV{Key: k, Value: strings.Join(resp.Header[k], ", "), Enabled: true})
	}
	for _, c := range resp.Cookies() {
		ck := Cookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, HTTPOnly: c.HttpOnly, Secure: c.Secure}
		if !c.Expires.IsZero() {
			ck.Expires = c.Expires.Format(time.RFC1123)
		}
		out.Cookies = append(out.Cookies, ck)
	}
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		cert := resp.TLS.PeerCertificates[0]
		out.TLS = fmt.Sprintf("%s · issuer %s · expires %s", cert.Subject.CommonName, cert.Issuer.CommonName, cert.NotAfter.Format("2006-01-02"))
		if cert.Subject.CommonName == "" {
			out.TLS = fmt.Sprintf("%s · expires %s", strings.Join(cert.DNSNames, ", "), cert.NotAfter.Format("2006-01-02"))
		}
	}
	out.Timing = timingOf(traceTimes{dnsStart, connStart, tlsStart, wroteReq, start}, elapsed)
	// Ensure the jar persisted cookies (client with Jar does it).
	_ = opts.Jar
	return out, nil
}

type traceTimes struct{ dns, conn, tls, wrote, start time.Time }

func timingOf(tt traceTimes, total time.Duration) Timing {
	tm := Timing{Total: total}
	// Durations are best-effort approximations from trace timestamps.
	sub := func(a, b time.Time) time.Duration {
		if a.IsZero() || b.IsZero() || !b.After(a) {
			return 0
		}
		return b.Sub(a)
	}
	tm.DNS = sub(tt.start, tt.dns)
	tm.Connect = sub(tt.dns, tt.conn)
	if tm.Connect == 0 {
		tm.Connect = sub(tt.start, tt.conn)
	}
	tm.TLS = sub(tt.conn, tt.tls)
	tm.Wait = sub(tt.wrote, tt.start)
	return tm
}

func fetchOAuth2Token(ctx context.Context, auth *Auth, scopes Scopes, opts ExecuteOptions) (string, error) {
	if auth.Token != "" {
		return ResolveTemplate(auth.Token, scopes), nil // static access token shortcut
	}
	tokenURL := ResolveTemplate(auth.TokenURL, scopes)
	if tokenURL == "" {
		return "", fmt.Errorf("token URL is empty")
	}
	grant := auth.GrantType
	if grant == "" {
		grant = "client_credentials"
	}
	form := url.Values{}
	form.Set("grant_type", grant)
	if grant == "password" {
		form.Set("username", ResolveTemplate(auth.Username, scopes))
		form.Set("password", ResolveTemplate(auth.Password, scopes))
	}
	if auth.Scope != "" {
		form.Set("scope", ResolveTemplate(auth.Scope, scopes))
	}
	req, err := http.NewRequestWithContext(ctx, "POST", tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	clientID := ResolveTemplate(auth.ClientID, scopes)
	clientSecret := ResolveTemplate(auth.ClientSecret, scopes)
	if clientID != "" {
		req.SetBasicAuth(clientID, clientSecret)
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: opts.InsecureVerify}}} //nolint:gosec
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("token endpoint HTTP %d: %s", resp.StatusCode, firstLine(string(data)))
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(data, &tok); err != nil {
		return "", err
	}
	if tok.AccessToken == "" {
		return "", fmt.Errorf("no access_token in response (error=%q)", tok.Error)
	}
	return tok.AccessToken, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// NewCookieJar returns a fresh jar (per collection/session).
func NewCookieJar() http.CookieJar {
	jar, _ := cookiejar.New(nil)
	return jar
}
