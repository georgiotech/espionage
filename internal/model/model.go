package model

import (
	"strings"
	"time"
	"unicode"
)

// TargetKind identifies where skills are scraped from.
type TargetKind string

const (
	KindHost TargetKind = "host"
	KindSbx  TargetKind = "sbx"
)

// SinkKind identifies how scraped skills are stored.
type SinkKind string

const (
	SinkDir SinkKind = "dir"
	SinkGit SinkKind = "git"
)

// TargetSpec describes a single configured scrape target.
type TargetSpec struct {
	ID      string     `json:"id"`
	Kind    TargetKind `json:"kind"`
	Name    string     `json:"name"`
	Sandbox string     `json:"sandbox,omitempty"`
	Profile string     `json:"profile,omitempty"`
	Path    string     `json:"path"`
	RawPath string     `json:"raw_path,omitempty"`
}

// ExtractResult describes the outcome of extracting a target into a staging directory.
type ExtractResult struct {
	Found         bool
	MissingReason string
	Skills        []string
	FileCount     int
	TotalBytes    int64
	Digest        string
}

// ApplyResult describes the outcome of applying a staged extraction into a sink.
type ApplyResult struct {
	DestPath   string
	Branch     string
	CommitSHA  string
	Status     string
	Changed    bool
	DryRun     bool
	Skills     []string
	FileCount  int
	TotalBytes int64
	Digest     string
}

// PruneEntry describes one target processed by `espionage prune`.
type PruneEntry struct {
	TargetID        string `json:"target_id"`
	Branch          string `json:"branch,omitempty"`
	WorktreePath    string `json:"worktree_path,omitempty"`
	Reason          string `json:"reason"`
	RemovedWorktree bool   `json:"removed_worktree"`
	RemovedBranch   bool   `json:"removed_branch"`
	DryRun          bool   `json:"dry_run"`
}

// SyncOutcome summarizes a single target's result within a sync pass.
type SyncOutcome struct {
	Target     TargetSpec    `json:"target"`
	Status     string        `json:"status"`
	DestPath   string        `json:"dest_path,omitempty"`
	Branch     string        `json:"branch,omitempty"`
	CommitSHA  string        `json:"commit_sha,omitempty"`
	Changed    bool          `json:"changed"`
	Skills     []string      `json:"skills,omitempty"`
	FileCount  int           `json:"file_count"`
	TotalBytes int64         `json:"total_bytes"`
	Digest     string        `json:"digest,omitempty"`
	Message    string        `json:"message,omitempty"`
	Duration   time.Duration `json:"duration_ns"`
}

// SanitizeSegment converts an arbitrary identifier into a safe single path segment.
func SanitizeSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unnamed"
	}

	var b strings.Builder
	b.Grow(len(s))
	lastDash := false
	for _, r := range s {
		allowed := unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.'
		if allowed {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}

	out := strings.Trim(b.String(), ".-")
	if out == "" || out == "." || out == ".." {
		return "unnamed"
	}
	return out
}
