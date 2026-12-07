package database

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/FlameInTheDark/flint/internal/config"
)

// profilesFile is the on-disk shape shared by the global and project
// files (both are just a profile list; project files are secret-free by
// construction — see SaveProject).
type profilesFile struct {
	Profiles []Profile `json:"profiles"`
}

// GlobalPath is ~/.go-gpui/editor/connections.json.
func GlobalPath() string { return filepath.Join(config.Dir(), "connections.json") }

// ProjectPath is <root>/.flint/connections.json ("" for no project).
func ProjectPath(root string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(root, ".flint", "connections.json")
}

func loadProfiles(path string) ([]Profile, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f profilesFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return f.Profiles, nil
}

func saveProfiles(path string, profiles []Profile, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(profilesFile{Profiles: profiles}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "connections-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(name, perm)
	return os.Rename(name, path)
}

// LoadProfiles merges the global store with the project's shared file
// (project wins on id collision, marked Project=true). A missing or
// corrupt file contributes nothing rather than failing the editor open —
// the caller surfaces the error in the Database panel.
func LoadProfiles(root string) (profiles []Profile, err error) {
	global, gerr := loadProfiles(GlobalPath())
	byID := map[string]int{}
	for _, p := range global {
		byID[p.ID] = len(profiles)
		profiles = append(profiles, p)
	}
	if gp := ProjectPath(root); gp != "" {
		project, perr := loadProfiles(gp)
		if perr != nil && gerr == nil {
			gerr = perr
		}
		for _, p := range project {
			p.Project = true
			// Secret material must never be *read* from a shared file
			// even if someone hand-edits it in: drop it.
			p.DSN = ""
			if i, ok := byID[p.ID]; ok {
				profiles[i] = p
			} else {
				byID[p.ID] = len(profiles)
				profiles = append(profiles, p)
			}
		}
	}
	return profiles, gerr
}

// SaveGlobalProfiles persists the global (non-project) profiles.
func SaveGlobalProfiles(profiles []Profile) error {
	out := make([]Profile, 0, len(profiles))
	for _, p := range profiles {
		if !p.Project {
			out = append(out, p)
		}
	}
	return saveProfiles(GlobalPath(), out, 0o600)
}

// FoldersPath is ~/.go-gpui/editor/db-folders.json (data-source groups,
// including empty ones with no profiles yet).
func FoldersPath() string { return filepath.Join(config.Dir(), "db-folders.json") }

// LoadFolders reads the folder list (missing/corrupt = empty).
func LoadFolders() []string {
	data, err := os.ReadFile(FoldersPath())
	if err != nil {
		return nil
	}
	var f struct {
		Folders []string `json:"folders"`
	}
	if json.Unmarshal(data, &f) != nil {
		return nil
	}
	return f.Folders
}

// SaveFolders persists the folder list.
func SaveFolders(folders []string) error {
	data, err := json.MarshalIndent(struct {
		Folders []string `json:"folders"`
	}{Folders: folders}, "", "  ")
	if err != nil {
		return err
	}
	path := FoldersPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "db-folders-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(name, 0o600)
	return os.Rename(name, path)
}

// SaveProjectProfiles persists project profiles to .flint/connections.json
// with secret material stripped (DSN removed; password refs kept — they
// are names, and the vault is per-machine).
func SaveProjectProfiles(root string, profiles []Profile) error {
	path := ProjectPath(root)
	if path == "" {
		return fmt.Errorf("no project open")
	}
	out := make([]Profile, 0, len(profiles))
	for _, p := range profiles {
		if !p.Project {
			continue
		}
		cp := p
		cp.DSN = ""
		cp.Project = false
		out = append(out, cp)
	}
	return saveProfiles(path, out, 0o644)
}
