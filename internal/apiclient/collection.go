package apiclient

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/FlameInTheDark/flint/internal/secrets"
)

// readFirstFile reads the first existing file among names in dir.
func readFirstFile(dir string, names ...string) ([]byte, string, error) {
	var lastErr error
	for _, n := range names {
		data, err := os.ReadFile(filepath.Join(dir, n))
		if err == nil {
			return data, n, nil
		}
		lastErr = err
	}
	return nil, "", lastErr
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// hasAPIExt reports whether name is a native (.api) or legacy (.bru)
// request/environment file.
func hasAPIExt(name string) bool {
	return strings.HasSuffix(name, ".api") || strings.HasSuffix(name, ".bru")
}

// LoadCollection reads a Flint collection directory (native .api
// files; legacy .bru files from Bruno collections still read):
//
//	<root>/collection.api        inherited headers/auth/vars
//	<root>/environments/<n>.api  environment variables
//	<root>/<folder>/folder.api   folder inheritance (optional)
//	<root>/.../*.api             requests
func LoadCollection(root string) (*Collection, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", root)
	}
	c := &Collection{Root: root, Name: filepath.Base(root)}
	// collection.api (inheritance); legacy collection.bru still reads.
	if data, used, err := readFirstFile(root, "collection.api", "collection.bru"); err == nil {
		blocks, perr := ParseBru(string(data))
		if perr != nil {
			return nil, fmt.Errorf("%s: %w", used, perr)
		}
		parseInheritanceBlocks(blocks, &c.Headers, &c.Auth, &c.Vars, &c.Scripts)
		if m := findBlock(blocks, "meta", ""); m != nil {
			if n := kvMap(m.KVLines())["name"]; n != "" {
				c.Name = n
			}
		}
	}
	// Environments.
	envDir := filepath.Join(root, "environments")
	if entries, err := os.ReadDir(envDir); err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if e.IsDir() || !hasAPIExt(e.Name()) {
				continue
			}
			if strings.HasSuffix(e.Name(), ".bru") && fileExists(filepath.Join(envDir, strings.TrimSuffix(e.Name(), ".bru")+".api")) {
				continue // native .api twin wins over the legacy .bru copy
			}
			env, err := LoadEnvironment(filepath.Join(envDir, e.Name()))
			if err == nil {
				c.Environments = append(c.Environments, env)
			}
		}
	}
	items, err := loadDirItems(root, true)
	if err != nil {
		return nil, err
	}
	c.Items = items
	return c, nil
}

// EnvironmentByName finds an environment or nil.
func (c *Collection) EnvironmentByName(name string) *Environment {
	for _, e := range c.Environments {
		if e.Name == name {
			return e
		}
	}
	return nil
}

func loadDirItems(dir string, isRoot bool) ([]Item, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var items []Item
	for _, e := range entries {
		name := e.Name()
		if name == "environments" && isRoot {
			continue
		}
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		if e.IsDir() {
			folder, err := loadFolder(full)
			if err != nil {
				return nil, err
			}
			items = append(items, Item{Folder: folder})
			continue
		}
		isInherit := name == "collection.api" || name == "collection.bru" || name == "folder.api" || name == "folder.bru"
		if !hasAPIExt(name) || isInherit {
			continue
		}
		if strings.HasSuffix(name, ".bru") && fileExists(filepath.Join(dir, strings.TrimSuffix(name, ".bru")+".api")) {
			continue // native .api twin wins over the legacy .bru copy
		}
		items = append(items, Item{Request: loadRequestFile(full)})
	}
	// Order by meta seq where present, stable for ties: Bruno sorts by
	// seq within a directory. Requests without seq keep name order at
	// the end via their large sentinel.
	sort.SliceStable(items, func(i, j int) bool { return itemSeq(items[i]) < itemSeq(items[j]) })
	return items, nil
}

func itemSeq(it Item) int {
	if it.Request != nil && it.Request.Seq != 0 {
		return it.Request.Seq
	}
	return 1 << 30
}

func loadFolder(dir string) (*Folder, error) {
	f := &Folder{Name: filepath.Base(dir), DirPath: dir}
	if data, used, err := readFirstFile(dir, "folder.api", "folder.bru"); err == nil {
		blocks, perr := ParseBru(string(data))
		if perr != nil {
			return nil, fmt.Errorf("%s in %s: %w", used, dir, perr)
		}
		parseInheritanceBlocks(blocks, &f.Headers, &f.Auth, &f.Vars, &f.Scripts)
	}
	items, err := loadDirItems(dir, false)
	if err != nil {
		return nil, err
	}
	f.Items = items
	return f, nil
}

func parseInheritanceBlocks(blocks []*Block, headers *[]KV, auth **Auth, vars *[]KV, scripts *Scripts) {
	for _, blk := range blocks {
		switch strings.ToLower(blk.Name) {
		case "headers":
			*headers = append(*headers, blk.KVLines()...)
		case "auth":
			*auth = parseAuthBlock(blk)
		case "vars":
			// collection/folder vars blocks are either bare `vars` or
			// `vars:pre-request`; merge both into the scope.
			*vars = append(*vars, blk.KVLines()...)
		case "script":
			if scripts != nil {
				switch strings.ToLower(blk.Sub) {
				case "pre-request":
					scripts.PreRequest = blk.Text()
				case "post-response":
					scripts.PostResponse = blk.Text()
				}
			}
		case "tests":
			if scripts != nil {
				scripts.Tests = blk.Text()
			}
		}
	}
}

func loadRequestFile(path string) *Request {
	data, err := os.ReadFile(path)
	if err != nil {
		return &Request{FilePath: path, Method: "GET"}
	}
	req, err := ParseBruRequest(string(data))
	if err != nil {
		// Unparseable file: surface as an empty GET so the UI can show
		// the error via the tab instead of losing the file.
		req = &Request{Method: "GET", Docs: "// parse error: " + err.Error()}
	}
	req.FilePath = path
	if req.Name == "" {
		base := filepath.Base(path)
		req.Name = strings.TrimSuffix(strings.TrimSuffix(base, ".api"), ".bru")
	}
	return req
}

// SaveRequestFile writes the request's .api file (creating dirs).
func SaveRequestFile(req *Request, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(RequestToBru(req)), 0o644); err != nil {
		return err
	}
	req.FilePath = path
	return nil
}

// SaveCollectionBru writes collection.api / folder.api inheritance.
func SaveInheritanceFile(dir string, filename string, headers []KV, auth *Auth, vars []KV, scripts Scripts) error {
	var blocks []*Block
	if len(headers) > 0 {
		blocks = append(blocks, kvBlock("headers", "", headers))
	}
	if auth != nil && auth.Type != AuthNone {
		if blk := authToBruBlock(auth); blk != nil {
			blocks = append(blocks, blk)
		}
	}
	if len(vars) > 0 {
		blocks = append(blocks, kvBlock("vars", "", vars))
	}
	if strings.TrimSpace(scripts.PreRequest) != "" {
		blocks = append(blocks, textBlock("script", "pre-request", scripts.PreRequest))
	}
	if strings.TrimSpace(scripts.PostResponse) != "" {
		blocks = append(blocks, textBlock("script", "post-response", scripts.PostResponse))
	}
	if strings.TrimSpace(scripts.Tests) != "" {
		blocks = append(blocks, textBlock("tests", "", scripts.Tests))
	}
	if len(blocks) == 0 {
		// Nothing to inherit: remove a now-empty inheritance file (and
		// its legacy .bru twin, so stale content can't resurface).
		_ = os.Remove(filepath.Join(dir, filename))
		if strings.HasSuffix(filename, ".api") {
			_ = os.Remove(filepath.Join(dir, strings.TrimSuffix(filename, ".api")+".bru"))
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, filename), []byte(WriteBru(blocks)), 0o644)
}

// slugify converts a request name to a file-safe base name.
func slugify(name string) string {
	name = strings.TrimSpace(strings.ToLower(name))
	var b strings.Builder
	lastDash := false
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case r == ' ' || r == '-' || r == '_' || r == '.':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		s = "request"
	}
	return s
}

// UniqueRequestPath picks a free .api path for a new request in dir.
func UniqueRequestPath(dir, name string) string {
	base := slugify(name)
	candidate := filepath.Join(dir, base+".api")
	for i := 2; ; i++ {
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
		candidate = filepath.Join(dir, fmt.Sprintf("%s-%d.api", base, i))
	}
}

// --- environments ---

// LoadEnvironment reads a Flint environment .api file (legacy .bru still reads):
//
//	vars {
//	  baseUrl: http://localhost:3000
//	}
//	vars:secret [
//	  apiKey
//	]
//
// Secret values are resolved from the vault under
// "api/<collection>/<env>/<name>" when present (never from the file).
func LoadEnvironment(path string) (*Environment, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	env := &Environment{Name: strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".api"), ".bru"), Vars: map[string]Var{}}
	blocks, err := ParseBru(string(data))
	if err != nil {
		return nil, err
	}
	var secretNames []string
	for _, blk := range blocks {
		if blk.Name == "vars" && blk.Sub == "" {
			for _, kv := range blk.KVLines() {
				env.Vars[kv.Key] = Var{Value: kv.Value}
			}
		}
		if blk.Name == "vars" && blk.Sub == "secret" {
			for _, ln := range blk.Lines {
				if n := strings.TrimSpace(ln); n != "" {
					secretNames = append(secretNames, n)
				}
			}
		}
	}
	for _, n := range secretNames {
		v := env.Vars[n]
		v.Secret = true
		env.Vars[n] = v
	}
	return env, nil
}

// SaveEnvironment writes an environment file; secret values are written
// as names in vars:secret and values go to the vault (key shape
// api/<collection>/<env>/<name>).
func SaveEnvironment(dir, collection string, env *Environment, store secrets.SecretStore) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var blocks []*Block
	var plain []KV
	var secretNames []string
	for _, name := range env.SortedNames() {
		v := env.Vars[name]
		if v.Secret {
			secretNames = append(secretNames, name)
			if store != nil && v.Value != "" {
				_ = store.Set(EnvironmentSecretKey(collection, env.Name, name), v.Value)
			}
			continue
		}
		plain = append(plain, KV{Key: name, Value: v.Value, Enabled: true})
	}
	if len(plain) > 0 {
		blocks = append(blocks, kvBlock("vars", "", plain))
	}
	if len(secretNames) > 0 {
		blk := &Block{Name: "vars", Sub: "secret", List: true, Lines: secretNames}
		blocks = append(blocks, blk)
	}
	if err := os.WriteFile(filepath.Join(dir, env.Name+".api"), []byte(WriteBru(blocks)), 0o644); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(dir, env.Name+".bru")) // superseded legacy twin
	return nil
}

// EnvironmentSecretKey is the vault key shape for env secrets.
func EnvironmentSecretKey(collection, env, name string) string {
	return "api/" + collection + "/" + env + "/" + name
}

// collectionHash keys per-project local stores (mirrors config's
// launch-profile hashing: sha256 of the cleaned absolute root).
func collectionHash(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	sum := sha256.Sum256([]byte(abs))
	return fmt.Sprintf("%x", sum)
}
