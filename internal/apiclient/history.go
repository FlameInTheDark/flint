package apiclient

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/FlameInTheDark/flint/internal/config"
)

// HistoryEntry is one sent request (local per project; bodies capped).
type HistoryEntry struct {
	At         time.Time `json:"at"`
	Method     string    `json:"method"`
	URL        string    `json:"url"`
	StatusCode int       `json:"status_code"`
	Status     string    `json:"status,omitempty"`
	DurationMs int64     `json:"duration_ms"`
	Error      string    `json:"error,omitempty"`
	Request    *Request  `json:"request,omitempty"`
}

const maxHistoryEntries = 500
const historyBodyCap = 256 << 10

// HistoryPath is the per-project history file (config dir).
func HistoryPath(root string) string {
	return filepath.Join(config.Dir(), "projects", "api-history-"+collectionHash(root)+".json")
}

// LoadHistory reads history (missing/corrupt = empty).
func LoadHistory(root string) []HistoryEntry {
	data, err := os.ReadFile(HistoryPath(root))
	if err != nil {
		return nil
	}
	var entries []HistoryEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil
	}
	return entries
}

// AppendHistory prepends an entry (newest first) and persists.
func AppendHistory(root string, e HistoryEntry) []HistoryEntry {
	entries := LoadHistory(root)
	// Cap request body snapshots so history stays small.
	if e.Request != nil && len(e.Request.Body.Content) > historyBodyCap {
		cp := *e.Request
		cp.Body = e.Request.Body
		cp.Body.Content = e.Request.Body.Content[:historyBodyCap]
		e.Request = &cp
	}
	entries = append([]HistoryEntry{e}, entries...)
	if len(entries) > maxHistoryEntries {
		entries = entries[:maxHistoryEntries]
	}
	SaveHistory(root, entries)
	return entries
}

// SaveHistory persists history (best-effort atomic write).
func SaveHistory(root string, entries []HistoryEntry) {
	path := HistoryPath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "api-history-*.tmp")
	if err != nil {
		return
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(name, path)
}
