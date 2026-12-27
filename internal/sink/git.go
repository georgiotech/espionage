package sink

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"espionage/internal/exclude"
	"espionage/internal/lock"
	"espionage/internal/model"
	"espionage/internal/state"
	"espionage/internal/tree"
)

// GitOptions configures a GitWorktreeSink.
type GitOptions struct {
	TargetDir            string
	StateFile            string
	WorktreesDir         string
	BaseBranch           string
	BranchPrefix         string
	CommitMode           string
	LazyWorktrees        *bool
	GracePeriod          *time.Duration
	FinalizeSquash       *bool
	FinalizeKeepWorktree *bool
	Exclude              *exclude.Matcher
	GitBinary            string
}

// PruneOptions controls which tracked branches/worktrees are pruned.
type PruneOptions struct {
	Merged       bool
	TargetID     string
	AllFinalized bool
	DryRun       bool
}

// GitWorktreeSink mirrors each scraped skill set into its own git worktree and branch
// rooted in an existing git repository. All skill sets map onto the same relative subdirectory
// (relSubdir) inside their respective worktrees so conflicting edits surface as Git merge conflicts.
type GitWorktreeSink struct {
	gitBin               string
	repoRoot             string
	relSubdir            string
	worktreesDir         string
	statePath            string
	baseBranch           string
	branchPrefix         string
	commitMode           string
	lazyWorktrees        bool
	gracePeriod          time.Duration
	finalizeSquash       bool
	finalizeKeepWorktree bool
	exclude              *exclude.Matcher
	state                *state.State
	now                  func() time.Time
}

// DiscoverGitRepo locates the enclosing git repository for targetDir without initializing one,
// returning the canonical repository root and targetDir's relative path inside that repo ("." if at root).
func DiscoverGitRepo(ctx context.Context, gitBin, targetDir string) (repoRoot string, relSubdir string, err error) {
	if strings.TrimSpace(gitBin) == "" {
		gitBin = "git"
	}
	if strings.TrimSpace(targetDir) == "" {
		return "", "", errors.New("target directory is required for git sink")
	}

	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		return "", "", fmt.Errorf("resolve target directory %q: %w", targetDir, err)
	}

	// Walk up to the nearest existing ancestor so targetDir can point to a not-yet-created subdirectory.
	existing := absTarget
	var trailing []string
	for {
		info, statErr := os.Stat(existing)
		if statErr == nil {
			if !info.IsDir() {
				return "", "", fmt.Errorf("target path %q is not a directory", existing)
			}
			break
		}
		if !errors.Is(statErr, os.ErrNotExist) {
			return "", "", fmt.Errorf("stat %q: %w", existing, statErr)
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", "", fmt.Errorf("no existing parent directory found for %q", targetDir)
		}
		trailing = append([]string{filepath.Base(existing)}, trailing...)
		existing = parent
	}

	// Resolve symlinks (e.g. /tmp -> /private/tmp on macOS) so filepath.Rel matches git's toplevel.
	canonicalExisting, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", "", fmt.Errorf("resolve symlinks for %q: %w", existing, err)
	}
	canonicalTarget := canonicalExisting
	for _, seg := range trailing {
		canonicalTarget = filepath.Join(canonicalTarget, seg)
	}

	isBare, _, err := runGit(ctx, gitBin, canonicalExisting, "rev-parse", "--is-bare-repository")
	if err != nil {
		return "", "", fmt.Errorf("target directory %q is not inside an existing git repository (espionage will not initialize one): %w", targetDir, err)
	}
	if strings.TrimSpace(isBare) == "true" {
		return "", "", fmt.Errorf("target directory %q points to a bare repository; expected a non-bare git repository", targetDir)
	}

	topLevel, _, err := runGit(ctx, gitBin, canonicalExisting, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", fmt.Errorf("resolve git repository root for %q: %w", targetDir, err)
	}
	canonicalRoot, err := filepath.EvalSymlinks(strings.TrimSpace(topLevel))
	if err != nil {
		canonicalRoot = filepath.Clean(strings.TrimSpace(topLevel))
	}

	rel, err := filepath.Rel(canonicalRoot, canonicalTarget)
	if err != nil {
		return "", "", fmt.Errorf("compute relative target path inside repo %q: %w", canonicalRoot, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("target directory %q escapes git repository root %q", targetDir, canonicalRoot)
	}

	return canonicalRoot, filepath.Clean(rel), nil
}

// DefaultWorktreesDir returns the default per-repo worktrees directory under ~/.local/share/espionage/worktrees.
func DefaultWorktreesDir(repoRoot string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory for git worktrees: %w", err)
	}
	sum := sha256.Sum256([]byte(repoRoot))
	slug := fmt.Sprintf("%s-%s", model.SanitizeSegment(filepath.Base(repoRoot)), hex.EncodeToString(sum[:4]))
	return filepath.Join(home, ".local", "share", "espionage", "worktrees", slug), nil
}

// NewGit initializes a GitWorktreeSink for an existing git repository containing opts.TargetDir.
func NewGit(ctx context.Context, opts GitOptions) (*GitWorktreeSink, error) {
	gitBin := strings.TrimSpace(opts.GitBinary)
	if gitBin == "" {
		gitBin = "git"
	}

	repoRoot, relSubdir, err := DiscoverGitRepo(ctx, gitBin, opts.TargetDir)
	if err != nil {
		return nil, err
	}

	worktreesDir := strings.TrimSpace(opts.WorktreesDir)
	if worktreesDir == "" {
		worktreesDir, err = DefaultWorktreesDir(repoRoot)
		if err != nil {
			return nil, err
		}
	} else {
		worktreesDir, err = filepath.Abs(worktreesDir)
		if err != nil {
			return nil, fmt.Errorf("resolve worktrees_dir %q: %w", opts.WorktreesDir, err)
		}
	}

	statePath := strings.TrimSpace(opts.StateFile)
	if statePath == "" {
		// Keep state.json alongside worktrees rather than polluting the git working tree.
		statePath = filepath.Join(worktreesDir, "state.json")
	}

	branchPrefix := strings.Trim(filepath.ToSlash(strings.TrimSpace(opts.BranchPrefix)), "/")
	if branchPrefix == "" {
		branchPrefix = "espionage"
	}

	commitMode := strings.ToLower(strings.TrimSpace(opts.CommitMode))
	if commitMode == "" {
		commitMode = "commit"
	}
	if commitMode != "commit" && commitMode != "amend" {
		return nil, fmt.Errorf("unsupported git commit_mode %q (expected \"commit\" or \"amend\")", opts.CommitMode)
	}

	lazyWorktrees := true
	if opts.LazyWorktrees != nil {
		lazyWorktrees = *opts.LazyWorktrees
	}

	gracePeriod := 2 * time.Hour
	if opts.GracePeriod != nil {
		if *opts.GracePeriod < 0 {
			return nil, fmt.Errorf("git grace_period must be non-negative, got %s", *opts.GracePeriod)
		}
		gracePeriod = *opts.GracePeriod
	}

	finalizeSquash := true
	if opts.FinalizeSquash != nil {
		finalizeSquash = *opts.FinalizeSquash
	}

	finalizeKeepWorktree := false
	if opts.FinalizeKeepWorktree != nil {
		finalizeKeepWorktree = *opts.FinalizeKeepWorktree
	}

	st, err := state.Load(statePath)
	if err != nil {
		return nil, err
	}

	return &GitWorktreeSink{
		gitBin:               gitBin,
		repoRoot:             repoRoot,
		relSubdir:            relSubdir,
		worktreesDir:         worktreesDir,
		statePath:            statePath,
		baseBranch:           strings.TrimSpace(opts.BaseBranch),
		branchPrefix:         branchPrefix,
		commitMode:           commitMode,
		lazyWorktrees:        lazyWorktrees,
		gracePeriod:          gracePeriod,
		finalizeSquash:       finalizeSquash,
		finalizeKeepWorktree: finalizeKeepWorktree,
		exclude:              opts.Exclude,
		state:                st,
		now:                  func() time.Time { return time.Now().UTC() },
	}, nil
}

// RepoRoot returns the discovered git repository root.
func (g *GitWorktreeSink) RepoRoot() string { return g.repoRoot }

// RelSubdir returns the target subdirectory relative to RepoRoot ("." when at repo root).
func (g *GitWorktreeSink) RelSubdir() string { return g.relSubdir }

// WorktreesDir returns the directory where per-target worktrees are created.
func (g *GitWorktreeSink) WorktreesDir() string { return g.worktreesDir }

// StatePath returns the state.json path used by this sink.
func (g *GitWorktreeSink) StatePath() string { return g.statePath }

// LockPath returns the advisory lock file path for serializing concurrent git syncs.
func (g *GitWorktreeSink) LockPath() string {
	return filepath.Join(g.worktreesDir, "espionage.lock")
}

// BranchName returns the git branch name assigned to target.
func (g *GitWorktreeSink) BranchName(target model.TargetSpec) string {
	return g.branchPrefix + "/" + target.ID
}

// WorktreePath returns the checkout directory for target's git worktree.
func (g *GitWorktreeSink) WorktreePath(target model.TargetSpec) string {
	slug := strings.ReplaceAll(target.ID, "/", "__")
	return filepath.Join(g.worktreesDir, slug)
}

// DestPath returns the directory inside target's worktree where skills are mirrored.
func (g *GitWorktreeSink) DestPath(target model.TargetSpec) string {
	wt := g.WorktreePath(target)
	if g.relSubdir == "." {
		return wt
	}
	return filepath.Join(wt, g.relSubdir)
}

// Apply synchronizes stagedDir into target's worktree/branch, honoring lazy_worktrees,
// dirty-worktree protection, and commit_mode.
func (g *GitWorktreeSink) Apply(
	ctx context.Context,
	target model.TargetSpec,
	stagedDir string,
	res model.ExtractResult,
	dryRun bool,
) (model.ApplyResult, error) {
	wtPath := g.WorktreePath(target)
	dest := g.DestPath(target)
	branch := g.BranchName(target)
	prev := g.state.Targets[target.ID]

	_, wtStatErr := os.Stat(filepath.Join(wtPath, ".git"))
	wtExists := wtStatErr == nil
	_, destStatErr := os.Stat(dest)
	destExists := destStatErr == nil
	branchExists := g.branchExists(ctx, branch)

	var baseSHA, commitSHA string
	if prev != nil {
		baseSHA = prev.BaseSHA
		commitSHA = prev.CommitSHA
	}

	nextDigests := resolveNextSkillDigests(stagedDir, res, g.exclude)
	var baseSum tree.Summary
	hasBaseSum := false

	// Lazy worktree path: if neither worktree nor branch exists yet and lazy_worktrees is enabled,
	// skip materializing a worktree/branch when scraped content matches base_sha:<relSubdir>.
	if g.lazyWorktrees && !wtExists && !branchExists {
		resolvedBase, orphan, err := g.resolveBaseCommit(ctx)
		if err != nil {
			return model.ApplyResult{}, err
		}
		if baseSHA == "" {
			baseSHA = resolvedBase
		}
		var baseExists bool
		baseSum, baseExists, err = g.scanBaseTree(ctx, resolvedBase, orphan)
		if err != nil {
			return model.ApplyResult{}, err
		}
		hasBaseSum = true
		matchesBase := res.FileCount == 0
		if baseExists {
			matchesBase = baseSum.Digest == res.Digest
		}
		if matchesBase {
			if !dryRun {
				now := g.now()
				ts := g.ensureTargetState(target, prev, now)
				ts.BaseSHA = baseSHA
				ts.Status = "clean"
				ts.Digest = res.Digest
				ts.Skills = append([]string(nil), res.Skills...)
				ts.SkillDigests = cloneStringMap(nextDigests)
				ts.FileCount = res.FileCount
				ts.TotalBytes = res.TotalBytes
				ts.LastSeen = now
				ts.LastSynced = now
				ts.MissingSince = time.Time{}
				ts.LastError = ""
			}
			return model.ApplyResult{
				Status:     "clean",
				Changed:    false,
				DryRun:     dryRun,
				Skills:     res.Skills,
				FileCount:  res.FileCount,
				TotalBytes: res.TotalBytes,
				Digest:     res.Digest,
			}, nil
		}
	}

	changed := prev == nil || prev.Digest != res.Digest || !wtExists || !destExists

	var changes model.SkillChanges
	if changed {
		var prevDigests map[string]string
		var prevSkills []string
		switch {
		case prev != nil && len(prev.SkillDigests) > 0:
			prevDigests, prevSkills = prev.SkillDigests, prev.Skills
		case destExists:
			prevDigests, prevSkills = resolvePrevSkillDigests(prev, dest, true, g.exclude)
		case prev == nil && !wtExists:
			if !hasBaseSum {
				if resolvedBase, orphan, err := g.resolveBaseCommit(ctx); err == nil {
					if sum, _, scanErr := g.scanBaseTree(ctx, resolvedBase, orphan); scanErr == nil {
						baseSum = sum
						hasBaseSum = true
					}
				}
			}
			prevDigests, prevSkills = baseSum.SkillDigests, baseSum.Skills
		case prev != nil && prev.Status == "clean" && prev.BaseSHA != "":
			if sum, _, scanErr := g.scanBaseTree(ctx, prev.BaseSHA, false); scanErr == nil {
				prevDigests, prevSkills = sum.SkillDigests, sum.Skills
			} else {
				prevSkills = prev.Skills
			}
		case prev != nil:
			prevSkills = prev.Skills
		}
		changes = model.DiffSkills(prevDigests, nextDigests, prevSkills, res.Skills)
	}

	if dryRun {
		status := "unchanged"
		if changed && (!changes.Empty() || res.FileCount > 0) {
			status = "synced"
		} else if res.FileCount == 0 {
			status = "empty"
		}
		return model.ApplyResult{
			DestPath:   dest,
			Branch:     branch,
			CommitSHA:  commitSHA,
			Status:     status,
			Changed:    changed,
			DryRun:     true,
			Skills:     res.Skills,
			Changes:    changes,
			FileCount:  res.FileCount,
			TotalBytes: res.TotalBytes,
			Digest:     res.Digest,
		}, nil
	}

	if changed {
		// Guard against overwriting unexpected manual edits inside an existing managed worktree.
		if wtExists {
			if err := g.checkWorktreeClean(ctx, wtPath); err != nil {
				return model.ApplyResult{}, err
			}
		}

		ensuredBase, err := g.ensureWorktree(ctx, target, baseSHA)
		if err != nil {
			return model.ApplyResult{}, err
		}
		if baseSHA == "" {
			baseSHA = ensuredBase
		}

		if err := mirrorDir(ctx, stagedDir, dest); err != nil {
			return model.ApplyResult{}, fmt.Errorf("mirror %q into worktree %q: %w", target.ID, dest, err)
		}

		msg := fmt.Sprintf("espionage: sync %s (%d skills, %d files)", target.ID, len(res.Skills), res.FileCount)
		committedSHA, err := g.stageAndCommit(ctx, wtPath, baseSHA, msg, g.commitMode == "amend")
		if err != nil {
			return model.ApplyResult{}, err
		}
		if committedSHA != "" {
			commitSHA = committedSHA
		}
	}

	now := g.now()
	ts := g.ensureTargetState(target, prev, now)
	ts.DestPath = dest
	ts.Branch = branch
	ts.WorktreePath = wtPath
	ts.BaseSHA = baseSHA
	ts.CommitSHA = commitSHA
	if res.FileCount == 0 {
		ts.Status = "empty"
	} else {
		ts.Status = "active"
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
	ts.MissingSince = time.Time{}
	if changed {
		ts.LastChanged = now
	}
	ts.LastError = ""

	status := "unchanged"
	if changed && (!changes.Empty() || res.FileCount > 0) {
		status = "synced"
	} else if res.FileCount == 0 {
		status = "empty"
	}

	return model.ApplyResult{
		DestPath:   dest,
		Branch:     branch,
		CommitSHA:  commitSHA,
		Status:     status,
		Changed:    changed,
		DryRun:     false,
		Skills:     res.Skills,
		Changes:    changes,
		FileCount:  res.FileCount,
		TotalBytes: res.TotalBytes,
		Digest:     res.Digest,
	}, nil
}

// MarkMissing tracks disappearance for target. Ephemeral (sbx) targets are finalized once they
// remain missing for at least grace_period; long-lived host targets never auto-finalize.
func (g *GitWorktreeSink) MarkMissing(ctx context.Context, target model.TargetSpec, reason string, dryRun bool) (string, error) {
	if dryRun {
		return "missing", nil
	}
	now := g.now()
	wtPath := g.WorktreePath(target)
	dest := g.DestPath(target)
	branch := g.BranchName(target)

	ts := g.state.Targets[target.ID]
	if ts == nil {
		ts = &state.TargetState{
			ID:           target.ID,
			Kind:         target.Kind,
			Name:         target.Name,
			Sandbox:      target.Sandbox,
			Profile:      target.Profile,
			SourcePath:   target.Path,
			MissingSince: now,
		}
		g.state.Targets[target.ID] = ts
	}

	// Already finalized targets stay in their terminal review/pruned state.
	if ts.Status == "ready_for_review" || ts.Status == "pruned" {
		ts.LastSynced = now
		return ts.Status, nil
	}

	ts.Kind = target.Kind
	ts.Name = target.Name
	ts.Sandbox = target.Sandbox
	ts.Profile = target.Profile
	ts.SourcePath = target.Path
	if ts.MissingSince.IsZero() {
		ts.MissingSince = now
	}

	// Checkpoint any stray uncommitted changes inside an existing worktree before marking missing.
	if _, err := os.Stat(filepath.Join(wtPath, ".git")); err == nil {
		msg := fmt.Sprintf("espionage: checkpoint %s (target missing)", target.ID)
		if sha, err := g.stageAndCommit(ctx, wtPath, ts.BaseSHA, msg, false); err == nil && sha != "" {
			ts.CommitSHA = sha
		}
		if ts.DestPath == "" {
			ts.DestPath = dest
		}
		if ts.Branch == "" {
			ts.Branch = branch
		}
		if ts.WorktreePath == "" {
			ts.WorktreePath = wtPath
		}
	}

	ts.Status = "missing"
	ts.LastSynced = now
	ts.LastError = reason

	// Only ephemeral sbx targets participate in grace-period finalization.
	if target.Kind == model.KindSbx && now.Sub(ts.MissingSince) >= g.gracePeriod {
		if err := g.finalizeTarget(ctx, target, ts, now); err != nil {
			return "missing", err
		}
		return ts.Status, nil
	}

	return "missing", nil
}

// Prune removes worktrees, branches, and state entries matching opts.
func (g *GitWorktreeSink) Prune(ctx context.Context, opts PruneOptions) ([]model.PruneEntry, error) {
	if !opts.DryRun {
		fl, err := lock.Acquire(g.LockPath())
		if err != nil {
			return nil, err
		}
		defer func() { _ = fl.Release() }()
		// Reload state under lock so we don't clobber concurrent updates.
		st, err := state.Load(g.statePath)
		if err != nil {
			return nil, err
		}
		g.state = st
	}

	baseRef := g.baseBranch
	if baseRef == "" {
		if head, _, err := runGit(ctx, g.gitBin, g.repoRoot, "rev-parse", "--verify", "HEAD^{commit}"); err == nil {
			baseRef = strings.TrimSpace(head)
		}
	}

	ids := make([]string, 0, len(g.state.Targets))
	for id := range g.state.Targets {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var entries []model.PruneEntry
	for _, id := range ids {
		if opts.TargetID != "" && id != opts.TargetID {
			continue
		}
		ts := g.state.Targets[id]

		prunable, reason := g.shouldPrune(ctx, ts, baseRef, opts)
		if !prunable {
			continue
		}

		entry := model.PruneEntry{
			TargetID:     id,
			Branch:       ts.Branch,
			WorktreePath: ts.WorktreePath,
			Reason:       reason,
			DryRun:       opts.DryRun,
		}

		if !opts.DryRun {
			if ts.WorktreePath != "" {
				if _, err := os.Stat(ts.WorktreePath); err == nil {
					if err := g.removeWorktree(ctx, ts.WorktreePath); err != nil {
						return entries, err
					}
					entry.RemovedWorktree = true
				}
			}
			if ts.Branch != "" && g.branchExists(ctx, ts.Branch) {
				if _, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, "branch", "-D", ts.Branch); err != nil {
					return entries, fmt.Errorf("delete branch %q: %w (%s)", ts.Branch, err, stderr)
				}
				entry.RemovedBranch = true
			}
			delete(g.state.Targets, id)
		} else {
			if ts.WorktreePath != "" {
				if _, err := os.Stat(ts.WorktreePath); err == nil {
					entry.RemovedWorktree = true
				}
			}
			if ts.Branch != "" && g.branchExists(ctx, ts.Branch) {
				entry.RemovedBranch = true
			}
		}

		entries = append(entries, entry)
	}

	if !opts.DryRun && len(entries) > 0 {
		if err := state.Save(g.statePath, g.state); err != nil {
			return entries, err
		}
	}

	return entries, nil
}

// Flush persists state.json atomically to disk.
func (g *GitWorktreeSink) Flush(dryRun bool) error {
	if dryRun {
		return nil
	}
	return state.Save(g.statePath, g.state)
}

func (g *GitWorktreeSink) ensureTargetState(target model.TargetSpec, prev *state.TargetState, now time.Time) *state.TargetState {
	ts := prev
	if ts == nil {
		ts = &state.TargetState{
			ID:        target.ID,
			FirstSeen: now,
		}
		g.state.Targets[target.ID] = ts
	}
	if ts.FirstSeen.IsZero() {
		ts.FirstSeen = now
	}
	ts.Kind = target.Kind
	ts.Name = target.Name
	ts.Sandbox = target.Sandbox
	ts.Profile = target.Profile
	ts.SourcePath = target.Path
	return ts
}

func (g *GitWorktreeSink) finalizeTarget(ctx context.Context, target model.TargetSpec, ts *state.TargetState, now time.Time) error {
	branch := ts.Branch
	if branch == "" {
		branch = g.BranchName(target)
	}
	wtPath := ts.WorktreePath
	if wtPath == "" {
		wtPath = g.WorktreePath(target)
	}

	if !g.branchExists(ctx, branch) {
		ts.Status = "pruned"
		ts.FinalizedAt = now
		ts.Branch = ""
		ts.WorktreePath = ""
		ts.CommitSHA = ""
		return nil
	}

	hasDiff, err := g.branchHasNetDiff(ctx, ts.BaseSHA, branch)
	if err != nil {
		return err
	}

	if !hasDiff {
		if _, err := os.Stat(wtPath); err == nil {
			if err := g.removeWorktree(ctx, wtPath); err != nil {
				return err
			}
		}
		if _, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, "branch", "-D", branch); err != nil {
			return fmt.Errorf("delete clean branch %q: %w (%s)", branch, err, stderr)
		}
		ts.Status = "pruned"
		ts.FinalizedAt = now
		ts.Branch = ""
		ts.WorktreePath = ""
		ts.CommitSHA = ""
		return nil
	}

	// Non-empty net diff: optionally squash multiple commits ahead of baseSHA into one clean review commit.
	if g.finalizeSquash && ts.BaseSHA != "" {
		countOut, _, err := runGit(ctx, g.gitBin, g.repoRoot, "rev-list", "--count", ts.BaseSHA+".."+branch)
		if err == nil {
			if n, convErr := strconv.Atoi(strings.TrimSpace(countOut)); convErr == nil && n > 1 {
				if _, err := g.ensureWorktree(ctx, target, ts.BaseSHA); err != nil {
					return err
				}
				if _, stderr, err := runGit(ctx, g.gitBin, wtPath, "reset", "--soft", ts.BaseSHA); err != nil {
					return fmt.Errorf("soft-reset %q for squash: %w (%s)", wtPath, err, stderr)
				}
				reviewMsg := fmt.Sprintf("espionage: review %s (%d skills, %d files)", target.ID, len(ts.Skills), ts.FileCount)
				args := []string{"-c", "commit.gpgsign=false"}
				if !g.hasGitIdentity(ctx, wtPath) {
					args = append(args, "-c", "user.name=espionage", "-c", "user.email=espionage@localhost")
				}
				args = append(args, "commit", "-m", reviewMsg)
				if _, stderr, err := runGit(ctx, g.gitBin, wtPath, args...); err != nil {
					return fmt.Errorf("create squashed review commit in %q: %w (%s)", wtPath, err, stderr)
				}
				if head, _, err := runGit(ctx, g.gitBin, wtPath, "rev-parse", "--verify", "HEAD^{commit}"); err == nil {
					ts.CommitSHA = strings.TrimSpace(head)
				}
			}
		}
	}

	// Remove the worktree checkout unless configured to keep it, preserving the git branch.
	if !g.finalizeKeepWorktree {
		if _, err := os.Stat(wtPath); err == nil {
			if err := g.removeWorktree(ctx, wtPath); err != nil {
				return err
			}
		}
		ts.WorktreePath = ""
	}

	ts.Branch = branch
	ts.Status = "ready_for_review"
	ts.FinalizedAt = now
	return nil
}

func (g *GitWorktreeSink) shouldPrune(ctx context.Context, ts *state.TargetState, baseRef string, opts PruneOptions) (bool, string) {
	if opts.TargetID != "" {
		return true, "explicitly requested"
	}
	if opts.AllFinalized {
		if ts.Status == "ready_for_review" || ts.Status == "pruned" {
			return true, "finalized"
		}
		return false, ""
	}
	// Default: --merged mode.
	if ts.Status == "pruned" && ts.Branch == "" {
		return true, "already pruned"
	}
	if ts.Branch == "" {
		return false, ""
	}
	if !g.branchExists(ctx, ts.Branch) {
		return true, "branch already deleted"
	}
	if baseRef != "" {
		if _, _, err := runGit(ctx, g.gitBin, g.repoRoot, "merge-base", "--is-ancestor", ts.Branch, baseRef); err == nil {
			return true, fmt.Sprintf("merged into %s", baseRef)
		}
	}
	return false, ""
}

func (g *GitWorktreeSink) branchExists(ctx context.Context, branch string) bool {
	if strings.TrimSpace(branch) == "" {
		return false
	}
	_, _, err := runGit(ctx, g.gitBin, g.repoRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

func (g *GitWorktreeSink) branchHasNetDiff(ctx context.Context, baseSHA, branch string) (bool, error) {
	if strings.TrimSpace(baseSHA) == "" {
		// No pinned base SHA: treat as having changes if branch resolves to a commit with any files.
		return true, nil
	}
	args := []string{"diff", "--quiet", baseSHA, branch}
	if g.relSubdir != "." {
		args = append(args, "--", g.relSubdir)
	}
	_, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, args...)
	if err == nil {
		return false, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return true, nil
	}
	return false, fmt.Errorf("diff %s..%s: %w (%s)", baseSHA, branch, err, stderr)
}

func (g *GitWorktreeSink) scanBaseTree(ctx context.Context, baseSHA string, orphan bool) (tree.Summary, bool, error) {
	if orphan || baseSHA == "" {
		return tree.Summary{}, false, nil
	}

	slashSub := filepath.ToSlash(g.relSubdir)
	if g.relSubdir != "." {
		if _, _, err := runGit(ctx, g.gitBin, g.repoRoot, "cat-file", "-e", baseSHA+":"+slashSub); err != nil {
			// Subdirectory does not exist at baseSHA.
			return tree.Summary{}, false, nil
		}
	}

	tmpDir, err := os.MkdirTemp("", "espionage-base-*")
	if err != nil {
		return tree.Summary{}, false, fmt.Errorf("create temp dir for base comparison: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	args := []string{"-C", g.repoRoot, "archive", "--format=tar", baseSHA}
	if g.relSubdir != "." {
		args = append(args, "--", slashSub)
	}
	cmd := exec.CommandContext(ctx, g.gitBin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return tree.Summary{}, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return tree.Summary{}, false, fmt.Errorf("start git archive: %w", err)
	}

	extractErr := extractArchiveSubdir(stdout, tmpDir, slashSub)
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	if waitErr != nil {
		return tree.Summary{}, false, fmt.Errorf("git archive %s: %w (%s)", baseSHA, waitErr, strings.TrimSpace(stderr.String()))
	}
	if extractErr != nil {
		return tree.Summary{}, false, fmt.Errorf("extract base archive: %w", extractErr)
	}

	baseSummary, err := tree.Scan(tmpDir, g.exclude)
	if err != nil {
		return tree.Summary{}, false, fmt.Errorf("scan base tree: %w", err)
	}
	return baseSummary, true, nil
}

func extractArchiveSubdir(r io.Reader, destRoot, slashSubdir string) error {
	tr := tar.NewReader(r)
	prefix := ""
	if slashSubdir != "" && slashSubdir != "." {
		prefix = strings.Trim(slashSubdir, "/") + "/"
	}

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(filepath.ToSlash(hdr.Name), "./")
		name = strings.Trim(name, "/")
		if prefix != "" {
			if name == strings.TrimSuffix(prefix, "/") {
				continue
			}
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			name = strings.TrimPrefix(name, prefix)
		}
		if name == "" || name == "." {
			continue
		}
		dstPath := filepath.Join(destRoot, filepath.FromSlash(name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
				return err
			}
			safePerm := (os.FileMode(hdr.Mode) & 0o777) | 0o600
			out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, safePerm)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
	}
}

func (g *GitWorktreeSink) checkWorktreeClean(ctx context.Context, wtPath string) error {
	out, stderr, err := runGit(ctx, g.gitBin, wtPath, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("check git status in worktree %q: %w (%s)", wtPath, err, stderr)
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Errorf("worktree %q has uncommitted manual changes; commit or discard them before syncing", wtPath)
	}
	return nil
}

func (g *GitWorktreeSink) removeWorktree(ctx context.Context, wtPath string) error {
	_, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, "worktree", "remove", "--force", wtPath)
	if err != nil {
		// Fall back to direct removal + prune if worktree metadata was already stale.
		if rmErr := os.RemoveAll(wtPath); rmErr != nil {
			return fmt.Errorf("remove worktree %q: %w (%s)", wtPath, err, stderr)
		}
		_, _, _ = runGit(ctx, g.gitBin, g.repoRoot, "worktree", "prune")
	}
	return nil
}

func (g *GitWorktreeSink) ensureWorktree(ctx context.Context, target model.TargetSpec, pinnedBase string) (baseSHA string, err error) {
	wtPath := g.WorktreePath(target)
	branch := g.BranchName(target)

	// Reuse existing worktree if already initialized.
	if _, err := os.Stat(filepath.Join(wtPath, ".git")); err == nil {
		if _, _, err := runGit(ctx, g.gitBin, wtPath, "rev-parse", "--is-inside-work-tree"); err == nil {
			if pinnedBase != "" {
				return pinnedBase, nil
			}
			head, _, _ := runGit(ctx, g.gitBin, wtPath, "rev-parse", "--verify", "HEAD^{commit}")
			return strings.TrimSpace(head), nil
		}
	}

	if err := os.MkdirAll(g.worktreesDir, 0o755); err != nil {
		return "", fmt.Errorf("create worktrees directory %q: %w", g.worktreesDir, err)
	}

	// Prune stale worktree entries in case a previous worktree folder was manually deleted.
	_, _, _ = runGit(ctx, g.gitBin, g.repoRoot, "worktree", "prune")

	// If the branch already exists in the repo, attach it directly.
	if g.branchExists(ctx, branch) {
		if _, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, "worktree", "add", wtPath, branch); err != nil {
			return "", fmt.Errorf("attach worktree for branch %q at %q: %w (%s)", branch, wtPath, err, stderr)
		}
		if pinnedBase != "" {
			return pinnedBase, nil
		}
		head, _, _ := runGit(ctx, g.gitBin, wtPath, "rev-parse", "--verify", "HEAD^{commit}")
		return strings.TrimSpace(head), nil
	}

	// Resolve base commit for a new branch, falling back to an empty-tree root commit on unborn repos.
	resolvedBase := pinnedBase
	orphan := false
	if resolvedBase == "" {
		resolvedBase, orphan, err = g.resolveBaseCommit(ctx)
		if err != nil {
			return "", err
		}
	}

	if orphan {
		rootSHA, err := g.createEmptyRootBranch(ctx, branch)
		if err != nil {
			return "", err
		}
		if _, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, "worktree", "add", wtPath, branch); err != nil {
			return "", fmt.Errorf("create worktree %q on branch %q: %w (%s)", wtPath, branch, err, stderr)
		}
		return rootSHA, nil
	}

	if _, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, "worktree", "add", "-b", branch, wtPath, resolvedBase); err != nil {
		return "", fmt.Errorf("create worktree %q on branch %q from %s: %w (%s)", wtPath, branch, resolvedBase, err, stderr)
	}
	return resolvedBase, nil
}

func (g *GitWorktreeSink) resolveBaseCommit(ctx context.Context) (sha string, orphan bool, err error) {
	if g.baseBranch != "" {
		out, _, err := runGit(ctx, g.gitBin, g.repoRoot, "rev-parse", "--verify", g.baseBranch+"^{commit}")
		if err == nil {
			return strings.TrimSpace(out), false, nil
		}
		// If the repository itself has no commits yet, allow creating an empty-tree root branch.
		if _, _, headErr := runGit(ctx, g.gitBin, g.repoRoot, "rev-parse", "--verify", "HEAD^{commit}"); headErr != nil {
			return "", true, nil
		}
		return "", false, fmt.Errorf("base branch %q does not exist in repository %q", g.baseBranch, g.repoRoot)
	}

	out, _, err := runGit(ctx, g.gitBin, g.repoRoot, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", true, nil
	}
	return strings.TrimSpace(out), false, nil
}

func (g *GitWorktreeSink) stageAndCommit(
	ctx context.Context,
	wtPath string,
	baseSHA string,
	message string,
	allowAmend bool,
) (string, error) {
	if g.relSubdir == "." {
		if _, stderr, err := runGit(ctx, g.gitBin, wtPath, "add", "-A"); err != nil {
			return "", fmt.Errorf("git add in %q: %w (%s)", wtPath, err, stderr)
		}
	} else {
		// Stage only changes under the configured subdirectory, leaving unrelated repo files untouched.
		if _, err := os.Stat(filepath.Join(wtPath, g.relSubdir)); err == nil {
			if _, stderr, err := runGit(ctx, g.gitBin, wtPath, "add", "-A", "--", g.relSubdir); err != nil {
				return "", fmt.Errorf("git add %q in %q: %w (%s)", g.relSubdir, wtPath, err, stderr)
			}
		} else {
			// If the subdirectory was emptied/removed, still stage deletions under that pathspec.
			_, _, _ = runGit(ctx, g.gitBin, wtPath, "add", "-A", "--", g.relSubdir)
		}
	}

	// Check whether anything is staged.
	_, _, diffErr := runGit(ctx, g.gitBin, wtPath, "diff", "--cached", "--quiet")
	if diffErr == nil {
		head, _, _ := runGit(ctx, g.gitBin, wtPath, "rev-parse", "--verify", "HEAD^{commit}")
		return strings.TrimSpace(head), nil
	}

	currentHead, _, headErr := runGit(ctx, g.gitBin, wtPath, "rev-parse", "--verify", "HEAD^{commit}")
	hasHead := headErr == nil && strings.TrimSpace(currentHead) != ""
	shouldAmend := allowAmend && hasHead && (baseSHA == "" || strings.TrimSpace(currentHead) != baseSHA)

	args := []string{"-c", "commit.gpgsign=false"}
	if !g.hasGitIdentity(ctx, wtPath) {
		args = append(args, "-c", "user.name=espionage", "-c", "user.email=espionage@localhost")
	}
	args = append(args, "commit")
	if shouldAmend {
		args = append(args, "--amend")
	}
	args = append(args, "-m", message)

	if _, stderr, err := runGit(ctx, g.gitBin, wtPath, args...); err != nil {
		return "", fmt.Errorf("git commit in %q: %w (%s)", wtPath, err, stderr)
	}

	head, _, err := runGit(ctx, g.gitBin, wtPath, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", nil
	}
	return strings.TrimSpace(head), nil
}

func (g *GitWorktreeSink) hasGitIdentity(ctx context.Context, dir string) bool {
	name, _, err1 := runGit(ctx, g.gitBin, dir, "config", "--get", "user.name")
	email, _, err2 := runGit(ctx, g.gitBin, dir, "config", "--get", "user.email")
	return err1 == nil && err2 == nil && strings.TrimSpace(name) != "" && strings.TrimSpace(email) != ""
}

func (g *GitWorktreeSink) createEmptyRootBranch(ctx context.Context, branch string) (string, error) {
	emptyTree, stderr, err := runGitWithInput(ctx, g.gitBin, g.repoRoot, "", "mktree")
	if err != nil {
		return "", fmt.Errorf("create empty git tree in %q: %w (%s)", g.repoRoot, err, stderr)
	}
	treeSHA := strings.TrimSpace(emptyTree)

	args := []string{"-c", "commit.gpgsign=false"}
	if !g.hasGitIdentity(ctx, g.repoRoot) {
		args = append(args, "-c", "user.name=espionage", "-c", "user.email=espionage@localhost")
	}
	args = append(args, "commit-tree", treeSHA, "-m", fmt.Sprintf("espionage: initialize %s", branch))

	commitOut, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, args...)
	if err != nil {
		return "", fmt.Errorf("create root commit for branch %q: %w (%s)", branch, err, stderr)
	}
	commitSHA := strings.TrimSpace(commitOut)

	if _, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, "update-ref", "refs/heads/"+branch, commitSHA); err != nil {
		return "", fmt.Errorf("create branch ref %q: %w (%s)", branch, err, stderr)
	}
	return commitSHA, nil
}

func runGit(ctx context.Context, gitBin, dir string, args ...string) (string, string, error) {
	return runGitWithInput(ctx, gitBin, dir, "", args...)
}

func runGitWithInput(ctx context.Context, gitBin, dir, stdin string, args ...string) (string, string, error) {
	fullArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, gitBin, fullArgs...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	} else {
		cmd.Stdin = bytes.NewReader(nil)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}
