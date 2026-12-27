package model

import (
	"sort"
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

// SkillChanges captures skills added, modified, or removed during a sync execution.
type SkillChanges struct {
	Added    []string `json:"added,omitempty"`
	Modified []string `json:"modified,omitempty"`
	Removed  []string `json:"removed,omitempty"`
}

// Empty reports whether any skills were added, modified, or removed.
func (c SkillChanges) Empty() bool {
	return len(c.Added) == 0 && len(c.Modified) == 0 && len(c.Removed) == 0
}

// Total returns the total count of skill-level changes.
func (c SkillChanges) Total() int {
	return len(c.Added) + len(c.Modified) + len(c.Removed)
}

// DiffSkills computes added, modified, and removed skills between a previous snapshot
// and a newly extracted snapshot. When prevDigests is empty but prevSkills is populated,
// additions and removals are still detected accurately.
func DiffSkills(prevDigests, nextDigests map[string]string, prevSkills, nextSkills []string) SkillChanges {
	nextSet := make(map[string]struct{}, len(nextSkills)+len(nextDigests))
	for _, s := range nextSkills {
		nextSet[s] = struct{}{}
	}
	for s := range nextDigests {
		nextSet[s] = struct{}{}
	}

	prevSet := make(map[string]struct{}, len(prevSkills)+len(prevDigests))
	for _, s := range prevSkills {
		prevSet[s] = struct{}{}
	}
	for s := range prevDigests {
		prevSet[s] = struct{}{}
	}

	var changes SkillChanges
	for s := range nextSet {
		if len(prevDigests) > 0 {
			oldDigest, existed := prevDigests[s]
			if !existed {
				if _, inPrevSkills := prevSet[s]; !inPrevSkills {
					changes.Added = append(changes.Added, s)
				}
				continue
			}
			if newDigest, ok := nextDigests[s]; ok && oldDigest != newDigest {
				changes.Modified = append(changes.Modified, s)
			}
			continue
		}
		if _, existed := prevSet[s]; !existed {
			changes.Added = append(changes.Added, s)
		}
	}

	for s := range prevSet {
		if _, exists := nextSet[s]; !exists {
			changes.Removed = append(changes.Removed, s)
		}
	}

	sort.Strings(changes.Added)
	sort.Strings(changes.Modified)
	sort.Strings(changes.Removed)
	return changes
}

// ExtractResult describes the outcome of extracting a target into a staging directory.
type ExtractResult struct {
	Found         bool
	MissingReason string
	Skills        []string
	SkillDigests  map[string]string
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
	Changes    SkillChanges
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
	Changes    *SkillChanges `json:"changes,omitempty"`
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
