package sink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"espionage/internal/model"
	"espionage/internal/state"
)

// GitOptions configures a GitWorktreeSink.
type GitOptions struct {
	TargetDir    string
	StateFile    string
	WorktreesDir string
	BaseBranch   string
	BranchPrefix string
	CommitMode   string
	GitBinary    string
}

// GitWorktreeSink mirrors each scraped target into its own git worktree and branch
// rooted in an existing git repository. TargetDir may be the repository root or any
// subdirectory inside the repository.
type GitWorktreeSink struct {
	gitBin       string
	repoRoot     string
	relSubdir    string
	worktreesDir string
	statePath    string
	baseBranch   string
	branchPrefix string
	commitMode   string
	state        *state.State
	now          func() time.Time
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

	st, err := state.Load(statePath)
	if err != nil {
		return nil, err
	}

	return &GitWorktreeSink{
		gitBin:       gitBin,
		repoRoot:     repoRoot,
		relSubdir:    relSubdir,
		worktreesDir: worktreesDir,
		statePath:    statePath,
		baseBranch:   strings.TrimSpace(opts.BaseBranch),
		branchPrefix: branchPrefix,
		commitMode:   commitMode,
		state:        st,
		now:          func() time.Time { return time.Now().UTC() },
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

// Apply ensures a dedicated worktree exists for target, mirrors stagedDir into the target
// subdirectory inside that worktree, and commits changes on the target's branch.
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
	_, destStatErr := os.Stat(dest)
	changed := prev == nil || prev.Digest != res.Digest || wtStatErr != nil || destStatErr != nil

	var baseSHA, commitSHA string
	if prev != nil {
		baseSHA = prev.BaseSHA
		commitSHA = prev.CommitSHA
	}

	if dryRun {
		return model.ApplyResult{
			DestPath:   dest,
			Branch:     branch,
			CommitSHA:  commitSHA,
			Changed:    changed,
			DryRun:     true,
			Skills:     res.Skills,
			FileCount:  res.FileCount,
			TotalBytes: res.TotalBytes,
			Digest:     res.Digest,
		}, nil
	}

	if changed {
		ensuredBase, err := g.ensureWorktree(ctx, target)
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
	ts.DestPath = dest
	ts.Branch = branch
	ts.WorktreePath = wtPath
	ts.BaseSHA = baseSHA
	ts.CommitSHA = commitSHA
	if res.FileCount == 0 {
		ts.Status = "empty"
	} else {
		ts.Status = "synced"
	}
	ts.Digest = res.Digest
	ts.Skills = append([]string(nil), res.Skills...)
	ts.FileCount = res.FileCount
	ts.TotalBytes = res.TotalBytes
	ts.LastSeen = now
	ts.LastSynced = now
	if changed {
		ts.LastChanged = now
	}
	ts.LastError = ""

	return model.ApplyResult{
		DestPath:   dest,
		Branch:     branch,
		CommitSHA:  commitSHA,
		Changed:    changed,
		DryRun:     false,
		Skills:     res.Skills,
		FileCount:  res.FileCount,
		TotalBytes: res.TotalBytes,
		Digest:     res.Digest,
	}, nil
}

// MarkMissing preserves the worktree and branch when a target disappears and commits any
// leftover staged/unstaged changes inside the target's worktree subdirectory.
func (g *GitWorktreeSink) MarkMissing(ctx context.Context, target model.TargetSpec, reason string, dryRun bool) error {
	if dryRun {
		return nil
	}
	now := g.now()
	wtPath := g.WorktreePath(target)
	dest := g.DestPath(target)
	branch := g.BranchName(target)

	ts := g.state.Targets[target.ID]
	if ts == nil {
		ts = &state.TargetState{
			ID:           target.ID,
			DestPath:     dest,
			Branch:       branch,
			WorktreePath: wtPath,
		}
		g.state.Targets[target.ID] = ts
	}

	if _, err := os.Stat(filepath.Join(wtPath, ".git")); err == nil {
		msg := fmt.Sprintf("espionage: finalize %s (target missing)", target.ID)
		if sha, err := g.stageAndCommit(ctx, wtPath, ts.BaseSHA, msg, false); err == nil && sha != "" {
			ts.CommitSHA = sha
		}
	}

	ts.Kind = target.Kind
	ts.Name = target.Name
	ts.Sandbox = target.Sandbox
	ts.Profile = target.Profile
	ts.SourcePath = target.Path
	if ts.DestPath == "" {
		ts.DestPath = dest
	}
	if ts.Branch == "" {
		ts.Branch = branch
	}
	if ts.WorktreePath == "" {
		ts.WorktreePath = wtPath
	}
	ts.Status = "missing"
	ts.LastSynced = now
	ts.LastError = reason
	return nil
}

// Flush persists state.json atomically to disk.
func (g *GitWorktreeSink) Flush(dryRun bool) error {
	if dryRun {
		return nil
	}
	return state.Save(g.statePath, g.state)
}

func (g *GitWorktreeSink) ensureWorktree(ctx context.Context, target model.TargetSpec) (baseSHA string, err error) {
	wtPath := g.WorktreePath(target)
	branch := g.BranchName(target)

	// Reuse existing worktree if already initialized.
	if _, err := os.Stat(filepath.Join(wtPath, ".git")); err == nil {
		if _, _, err := runGit(ctx, g.gitBin, wtPath, "rev-parse", "--is-inside-work-tree"); err == nil {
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
	if _, _, err := runGit(ctx, g.gitBin, g.repoRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		if _, stderr, err := runGit(ctx, g.gitBin, g.repoRoot, "worktree", "add", wtPath, branch); err != nil {
			return "", fmt.Errorf("attach worktree for branch %q at %q: %w (%s)", branch, wtPath, err, stderr)
		}
		head, _, _ := runGit(ctx, g.gitBin, wtPath, "rev-parse", "--verify", "HEAD^{commit}")
		return strings.TrimSpace(head), nil
	}

	// Resolve base commit for a new branch, falling back to --orphan on an unborn repository.
	resolvedBase, orphan, err := g.resolveBaseCommit(ctx)
	if err != nil {
		return "", err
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
		// If the repository itself has no commits yet, allow creating an orphan worktree branch.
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
