package database

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Registry of engines, populated by driver packages' init() (blank
// imports from internal/database/all). Registration order never matters;
// Engines() sorts by display name.
var (
	registryMu sync.RWMutex
	registry   = map[string]*EngineDef{}
)

// RegisterEngine adds an engine definition (panics on duplicate id — a
// programming error, caught at startup like a bad keymap binding).
func RegisterEngine(def EngineDef) {
	if def.ID == "" {
		panic("database: engine with empty id")
	}
	d := def
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, dup := registry[def.ID]; dup {
		panic(fmt.Sprintf("database: duplicate engine id %q", def.ID))
	}
	registry[def.ID] = &d
}

// EngineByID returns the engine definition or nil.
func EngineByID(id string) *EngineDef {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return registry[id]
}

// Engines lists every registered engine sorted by name.
func Engines() []*EngineDef {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]*EngineDef, 0, len(registry))
	for _, d := range registry {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Connect opens a session for the profile on its engine.
func ConnectProfile(ctx context.Context, p Profile, secret SecretFunc) (Session, error) {
	def := EngineByID(p.Engine)
	if def == nil {
		return nil, fmt.Errorf("unknown database engine %q", p.Engine)
	}
	if def.Connect == nil {
		return nil, fmt.Errorf("engine %q has no connector", p.Engine)
	}
	return def.Connect(ctx, p, secret)
}
