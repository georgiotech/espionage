package sink

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"espionage/internal/model"
	"espionage/internal/state"
)

// DirSink mirrors each scraped target into a dedicated directory under OutputDir
// while tracking metadata in state.json. Previously scraped directories are preserved
// when a target goes missing.
type DirSink struct {
	outputDir string
	statePath string
	state     *state.State
	now       func() time.Time
}

// NewDir initializes a DirSink and loads any existing state from statePath.
func NewDir(outputDir, statePath string) (*DirSink, error) {
	st, err := state.Load(statePath)
	if err != nil {
		return nil, err
	}
	return &DirSink{
		outputDir: outputDir,
		statePath: statePath,
		state:     st,
		now:       func() time.Time { return time.Now().UTC() },
	}, nil
}

// DestPath returns the destination directory under OutputDir for target.
func (d *DirSink) DestPath(target model.TargetSpec) string {
	return filepath.Join(d.outputDir, filepath.FromSlash(target.ID))
}

// LockPath returns the advisory lock file path for serializing concurrent syncs.
func (d *DirSink) LockPath() string {
	return filepath.Join(filepath.Dir(d.statePath), ".espionage.lock")
}

// Apply mirrors stagedDir into target's destination directory if content has changed.
func (d *DirSink) Apply(
	ctx context.Context,
	target model.TargetSpec,
	stagedDir string,
	res model.ExtractResult,
	dryRun bool,
) (model.ApplyResult, error) {
	dest := d.DestPath(target)
	prev := d.state.Targets[target.ID]

	_, statErr := os.Stat(dest)
	destExists := statErr == nil
	changed := prev == nil || prev.Digest != res.Digest || !destExists

	nextDigests := resolveNextSkillDigests(stagedDir, res, nil)
	var changes model.SkillChanges
	if changed {
		prevDigests, prevSkills := resolvePrevSkillDigests(prev, dest, destExists, nil)
		changes = model.DiffSkills(prevDigests, nextDigests, prevSkills, res.Skills)
	}

	if !dryRun && changed {
		if err := mirrorDir(ctx, stagedDir, dest); err != nil {
			return model.ApplyResult{}, fmt.Errorf("mirror %q into %q: %w", target.ID, dest, err)
		}
	}

	if !dryRun {
		now := d.now()
		ts := prev
		if ts == nil {
			ts = &state.TargetState{
				ID:        target.ID,
				FirstSeen: now,
			}
			d.state.Targets[target.ID] = ts
		}
		if ts.FirstSeen.IsZero() {
			ts.FirstSeen = now
		}
		ts.Kind = target.Kind
		ts.Name = target.Name
		ts.Sandbox = target.Sandbox
		ts.Profile = target.Profile
		ts.SourcePath = target.Path
		ts.DestPath = dest
		if res.FileCount == 0 {
			ts.Status = "empty"
		} else {
			ts.Status = "synced"
		}
		ts.Digest = res.Digest
		ts.Skills = append([]string(nil), res.Skills...)
		ts.SkillDigests = cloneStringMap(nextDigests)
		if changed && !changes.Empty() {
			c := changes
			ts.LastChanges = &c
		}
		ts.FileCount = res.FileCount
		ts.TotalBytes = res.TotalBytes
		ts.LastSeen = now
		ts.LastSynced = now
		if changed {
			ts.LastChanged = now
		}
		ts.MissingSince = time.Time{}
		ts.LastError = ""
	}

	status := "unchanged"
	if changed && (!changes.Empty() || res.FileCount > 0) {
		status = "synced"
	} else if res.FileCount == 0 {
		status = "empty"
	}

	return model.ApplyResult{
		DestPath:   dest,
		Status:     status,
		Changed:    changed,
		DryRun:     dryRun,
		Skills:     res.Skills,
		Changes:    changes,
		FileCount:  res.FileCount,
		TotalBytes: res.TotalBytes,
		Digest:     res.Digest,
	}, nil
}

// MarkMissing records that target could not be reached while preserving any previously extracted files.
func (d *DirSink) MarkMissing(_ context.Context, target model.TargetSpec, reason string, dryRun bool) (string, error) {
	if dryRun {
		return "missing", nil
	}
	now := d.now()
	dest := d.DestPath(target)
	ts := d.state.Targets[target.ID]
	if ts == nil {
		ts = &state.TargetState{
			ID:       target.ID,
			DestPath: dest,
		}
		d.state.Targets[target.ID] = ts
	}
	ts.Kind = target.Kind
	ts.Name = target.Name
	ts.Sandbox = target.Sandbox
	ts.Profile = target.Profile
	ts.SourcePath = target.Path
	if ts.DestPath == "" {
		ts.DestPath = dest
	}
	if ts.MissingSince.IsZero() {
		ts.MissingSince = now
	}
	ts.Status = "missing"
	ts.LastSynced = now
	ts.LastError = reason
	return "missing", nil
}

// Flush writes state.json atomically to disk.
func (d *DirSink) Flush(dryRun bool) error {
	if dryRun {
		return nil
	}
	return state.Save(d.statePath, d.state)
}

func mirrorDir(ctx context.Context, srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}

	// Track every relative path present in srcDir so removed files can be pruned from dstDir.
	presentDirs := make(map[string]struct{})
	presentFiles := make(map[string]struct{})

	err := filepath.WalkDir(srcDir, func(srcPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if srcPath == srcDir {
			return nil
		}

		rel, err := filepath.Rel(srcDir, srcPath)
		if err != nil {
			return err
		}
		dstPath := filepath.Join(dstDir, rel)

		if d.IsDir() {
			presentDirs[rel] = struct{}{}
			// If a regular file previously occupied this path, remove it first.
			if info, err := os.Lstat(dstPath); err == nil && !info.IsDir() {
				if err := os.Remove(dstPath); err != nil {
					return err
				}
			}
			return os.MkdirAll(dstPath, 0o755)
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		presentFiles[rel] = struct{}{}
		// If a directory previously occupied this file path, remove it first.
		if dstInfo, err := os.Lstat(dstPath); err == nil && dstInfo.IsDir() {
			if err := os.RemoveAll(dstPath); err != nil {
				return err
			}
		}

		return copyFile(srcPath, dstPath, info.Mode().Perm())
	})
	if err != nil {
		return err
	}

	// Collect stale entries in dstDir and delete them deepest-first.
	var stale []string
	err = filepath.WalkDir(dstDir, func(dstPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if dstPath == dstDir {
			return nil
		}

		rel, err := filepath.Rel(dstDir, dstPath)
		if err != nil {
			return err
		}
		// Never delete git metadata if mirroring directly into a git worktree root.
		if rel == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if _, ok := presentDirs[rel]; !ok {
				stale = append(stale, dstPath)
				return filepath.SkipDir
			}
			return nil
		}
		if _, ok := presentFiles[rel]; !ok {
			stale = append(stale, dstPath)
		}
		return nil
	})
	if err != nil {
		return err
	}

	sort.Slice(stale, func(i, j int) bool {
		return len(stale[i]) > len(stale[j])
	})
	for _, p := range stale {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}

	return nil
}

func copyFile(srcPath, dstPath string, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	safePerm := (perm & 0o777) | 0o600
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, safePerm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
