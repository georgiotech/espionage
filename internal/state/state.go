package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"espionage/internal/model"
)

// CurrentVersion is the on-disk schema version for state.json.
const CurrentVersion = 1

// TargetState tracks persistence metadata for a single target across runs.
type TargetState struct {
	ID          string           `json:"id"`
	Kind        model.TargetKind `json:"kind"`
	Name        string           `json:"name"`
	Sandbox     string           `json:"sandbox,omitempty"`
	Profile     string           `json:"profile,omitempty"`
	SourcePath   string           `json:"source_path"`
	DestPath     string           `json:"dest_path,omitempty"`
	Branch       string           `json:"branch,omitempty"`
	WorktreePath string           `json:"worktree_path,omitempty"`
	BaseSHA      string           `json:"base_sha,omitempty"`
	CommitSHA    string           `json:"commit_sha,omitempty"`
	Status       string              `json:"status"`
	Digest       string              `json:"digest,omitempty"`
	Skills       []string            `json:"skills,omitempty"`
	SkillDigests map[string]string   `json:"skill_digests,omitempty"`
	LastChanges  *model.SkillChanges `json:"last_changes,omitempty"`
	FileCount    int                 `json:"file_count"`
	TotalBytes   int64               `json:"total_bytes"`
	FirstSeen    time.Time        `json:"first_seen,omitempty"`
	LastSeen     time.Time        `json:"last_seen,omitempty"`
	LastSynced   time.Time        `json:"last_synced,omitempty"`
	LastChanged  time.Time        `json:"last_changed,omitempty"`
	MissingSince time.Time        `json:"missing_since,omitempty"`
	FinalizedAt  time.Time        `json:"finalized_at,omitempty"`
	LastError    string           `json:"last_error,omitempty"`
}

// State is the root structure serialized to state.json.
type State struct {
	Version   int                     `json:"version"`
	UpdatedAt time.Time               `json:"updated_at"`
	Targets   map[string]*TargetState `json:"targets"`
}

// New creates an initialized empty State.
func New() *State {
	return &State{
		Version: CurrentVersion,
		Targets: make(map[string]*TargetState),
	}
}

// Load reads State from path, returning an empty initialized State if the file does not exist.
func Load(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return New(), nil
		}
		return nil, fmt.Errorf("read state %q: %w", path, err)
	}

	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("parse state %q: %w", path, err)
	}
	if st.Version == 0 {
		st.Version = CurrentVersion
	}
	if st.Targets == nil {
		st.Targets = make(map[string]*TargetState)
	}
	return &st, nil
}

// Save atomically persists State to path via a temp file and rename.
func Save(path string, st *State) error {
	if st == nil {
		st = New()
	}
	if st.Version == 0 {
		st.Version = CurrentVersion
	}
	if st.Targets == nil {
		st.Targets = make(map[string]*TargetState)
	}
	st.UpdatedAt = time.Now().UTC()

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create state directory %q: %w", dir, err)
	}

	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp state file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp state file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp state file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace state file %q: %w", path, err)
	}
	cleanup = false
	return nil
}
