package sink

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"espionage/internal/model"
	"espionage/internal/state"
	"espionage/internal/tree"
)

func boolP(v bool) *bool               { return &v }
func durP(v time.Duration) *time.Duration { return &v }

func TestGitSinkRejectsNonGitDir(t *testing.T) {
	nonRepo := t.TempDir()
	_, err := NewGit(context.Background(), GitOptions{
		TargetDir:    filepath.Join(nonRepo, "skills"),
		WorktreesDir: filepath.Join(t.TempDir(), "worktrees"),
	})
	if err == nil || !strings.Contains(err.Error(), "not inside an existing git repository") {
		t.Fatalf("expected non-git error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(nonRepo, ".git")); !os.IsNotExist(statErr) {
		t.Fatalf("expected espionage not to initialize .git")
	}
}

func TestGitSinkUnbornRepoAtRoot(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	if _, stderr, err := runGit(ctx, "git", repoDir, "init"); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, stderr)
	}

	wtDir := filepath.Join(t.TempDir(), "worktrees")
	gs, err := NewGit(ctx, GitOptions{
		TargetDir:    repoDir,
		WorktreesDir: wtDir,
	})
	if err != nil {
		t.Fatalf("NewGit failed: %v", err)
	}
	if gs.RelSubdir() != "." {
		t.Fatalf("RelSubdir() = %q, want \".\"", gs.RelSubdir())
	}

	target := model.TargetSpec{
		ID:   "host/agy-global",
		Kind: model.KindHost,
		Name: "agy-global",
		Path: "/fake/agy",
	}

	stage := t.TempDir()
	writeTestFile(t, filepath.Join(stage, "alpha", "SKILL.md"), "# alpha\n")

	res, err := gs.Apply(ctx, target, stage, model.ExtractResult{
		Found:     true,
		Skills:    []string{"alpha"},
		FileCount: 1,
		Digest:    "d1",
	}, false)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if !res.Changed || res.Branch != "espionage/host/agy-global" || res.CommitSHA == "" {
		t.Fatalf("unexpected ApplyResult: %+v", res)
	}
	if err := gs.Flush(false); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(gs.WorktreePath(target), ".git")); err != nil {
		t.Fatalf("expected .git pointer in worktree root: %v", err)
	}
	mainStatus, _, err := runGit(ctx, "git", repoDir, "status", "--porcelain")
	if err != nil {
		t.Fatalf("git status failed: %v", err)
	}
	if strings.TrimSpace(mainStatus) != "" {
		t.Fatalf("expected clean main repo, got status:\n%s", mainStatus)
	}
}

func TestGitSinkLazyWorktreeAndDirtyGuard(t *testing.T) {
	ctx := context.Background()
	repoDir := initTestGitRepo(t, map[string]string{
		"README.md":          "# skills repo\n",
		"skills/a/SKILL.md":  "# skill a\n",
	})

	wtDir := filepath.Join(t.TempDir(), "worktrees")
	gs, err := NewGit(ctx, GitOptions{
		TargetDir:     filepath.Join(repoDir, "skills"),
		WorktreesDir:  wtDir,
		LazyWorktrees: boolP(true),
	})
	if err != nil {
		t.Fatalf("NewGit failed: %v", err)
	}

	target := model.TargetSpec{
		ID:      "sbx/hermes-clean/default",
		Kind:    model.KindSbx,
		Name:    "hermes-clean-default",
		Sandbox: "hermes-clean",
		Profile: "default",
		Path:    "/home/agent/.hermes/skills/",
	}

	// Stage identical content to base_sha:skills -> should stay clean with zero worktree/branch!
	stageClean := t.TempDir()
	writeTestFile(t, filepath.Join(stageClean, "a", "SKILL.md"), "# skill a\n")
	sumClean, err := tree.Scan(stageClean, nil)
	if err != nil {
		t.Fatal(err)
	}

	res1, err := gs.Apply(ctx, target, stageClean, model.ExtractResult{
		Found:      true,
		Skills:     sumClean.Skills,
		FileCount:  sumClean.FileCount,
		TotalBytes: sumClean.TotalBytes,
		Digest:     sumClean.Digest,
	}, false)
	if err != nil {
		t.Fatalf("lazy Apply failed: %v", err)
	}
	if res1.Status != "clean" || res1.Changed {
		t.Fatalf("expected clean unchanged result, got %+v", res1)
	}
	if gs.branchExists(ctx, gs.BranchName(target)) {
		t.Fatalf("expected no branch to be created for clean lazy target")
	}
	if _, err := os.Stat(gs.WorktreePath(target)); !os.IsNotExist(err) {
		t.Fatalf("expected no worktree directory for clean lazy target")
	}

	// Now skill changes -> worktree & branch materialize!
	stageDirty := t.TempDir()
	writeTestFile(t, filepath.Join(stageDirty, "a", "SKILL.md"), "# skill a v2\n")
	sumDirty, err := tree.Scan(stageDirty, nil)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := gs.Apply(ctx, target, stageDirty, model.ExtractResult{
		Found:      true,
		Skills:     sumDirty.Skills,
		FileCount:  sumDirty.FileCount,
		TotalBytes: sumDirty.TotalBytes,
		Digest:     sumDirty.Digest,
	}, false)
	if err != nil {
		t.Fatalf("divergent Apply failed: %v", err)
	}
	if !res2.Changed || res2.Branch == "" || res2.CommitSHA == "" {
		t.Fatalf("expected materialized branch & commit, got %+v", res2)
	}
	if !reflect.DeepEqual(res2.Changes, model.SkillChanges{Modified: []string{"a"}}) {
		t.Fatalf("res2.Changes = %+v, want modified=[a]", res2.Changes)
	}

	// Manual edit inside managed worktree must trigger dirty-worktree guard.
	writeTestFile(t, filepath.Join(gs.WorktreePath(target), "skills", "manual.txt"), "uncommitted\n")
	stageNext := t.TempDir()
	writeTestFile(t, filepath.Join(stageNext, "a", "SKILL.md"), "# skill a v3\n")
	sumNext, err := tree.Scan(stageNext, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = gs.Apply(ctx, target, stageNext, model.ExtractResult{
		Found:     true,
		Skills:    sumNext.Skills,
		FileCount: sumNext.FileCount,
		Digest:    sumNext.Digest,
	}, false)
	if err == nil || !strings.Contains(err.Error(), "uncommitted manual changes") {
		t.Fatalf("expected dirty-worktree protection error, got %v", err)
	}
}

func TestGitSinkFinalizationSquashAndPrune(t *testing.T) {
	ctx := context.Background()
	repoDir := initTestGitRepo(t, map[string]string{
		"README.md": "# repo\n",
		"spec.yaml": "kind: mixin\n",
	})
	baseSHAOut, _, err := runGit(ctx, "git", repoDir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	baseSHA := strings.TrimSpace(baseSHAOut)

	now := time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC)
	wtDir := filepath.Join(t.TempDir(), "worktrees")
	nestedDir := filepath.Join(repoDir, "files", "home", ".hermes", "skills")

	gs, err := NewGit(ctx, GitOptions{
		TargetDir:            nestedDir,
		WorktreesDir:         wtDir,
		CommitMode:           "commit",
		GracePeriod:          durP(2 * time.Hour),
		FinalizeSquash:       boolP(true),
		FinalizeKeepWorktree: boolP(false),
	})
	if err != nil {
		t.Fatalf("NewGit failed: %v", err)
	}
	gs.now = func() time.Time { return now }

	sbxTarget := model.TargetSpec{
		ID:      "sbx/hermes-1/default",
		Kind:    model.KindSbx,
		Name:    "hermes-1-default",
		Sandbox: "hermes-1",
		Profile: "default",
		Path:    "/home/agent/.hermes/skills/",
	}
	hostTarget := model.TargetSpec{
		ID:   "host/agy-global",
		Kind: model.KindHost,
		Name: "agy-global",
		Path: "/fake/agy",
	}

	// Create 2 incremental commits on sbxTarget and 1 commit on hostTarget.
	stage1 := t.TempDir()
	writeTestFile(t, filepath.Join(stage1, "web", "SKILL.md"), "# web v1\n")
	if _, err := gs.Apply(ctx, sbxTarget, stage1, model.ExtractResult{Found: true, Skills: []string{"web"}, FileCount: 1, Digest: "d1"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := gs.Apply(ctx, hostTarget, stage1, model.ExtractResult{Found: true, Skills: []string{"web"}, FileCount: 1, Digest: "d1"}, false); err != nil {
		t.Fatal(err)
	}

	stage2 := t.TempDir()
	writeTestFile(t, filepath.Join(stage2, "web", "SKILL.md"), "# web v2\n")
	if _, err := gs.Apply(ctx, sbxTarget, stage2, model.ExtractResult{Found: true, Skills: []string{"web"}, FileCount: 1, Digest: "d2"}, false); err != nil {
		t.Fatal(err)
	}

	// First miss at T+0: within grace period -> still "missing", worktree still present.
	status, err := gs.MarkMissing(ctx, sbxTarget, "sandbox removed", false)
	if err != nil || status != "missing" {
		t.Fatalf("expected missing at T+0, got (%q, %v)", status, err)
	}
	if _, err := gs.MarkMissing(ctx, hostTarget, "unmounted", false); err != nil {
		t.Fatal(err)
	}

	// Advance clock past grace_period (T+3h).
	now = now.Add(3 * time.Hour)

	// Host target is non-ephemeral: must remain "missing" and keep worktree/branch!
	hostStatus, err := gs.MarkMissing(ctx, hostTarget, "unmounted", false)
	if err != nil || hostStatus != "missing" {
		t.Fatalf("expected host target to remain missing, got (%q, %v)", hostStatus, err)
	}
	if _, err := os.Stat(gs.WorktreePath(hostTarget)); err != nil {
		t.Fatalf("expected host worktree to be preserved: %v", err)
	}

	// Ephemeral sbx target past grace_period: squashes 2 commits -> 1 commit, removes worktree, keeps branch!
	sbxStatus, err := gs.MarkMissing(ctx, sbxTarget, "sandbox removed", false)
	if err != nil || sbxStatus != "ready_for_review" {
		t.Fatalf("expected ready_for_review after grace period, got (%q, %v)", sbxStatus, err)
	}
	if _, err := os.Stat(gs.WorktreePath(sbxTarget)); !os.IsNotExist(err) {
		t.Fatalf("expected finalized worktree to be removed when finalize_keep_worktree=false")
	}
	branch := gs.BranchName(sbxTarget)
	if !gs.branchExists(ctx, branch) {
		t.Fatalf("expected review branch %q to be preserved", branch)
	}
	countOut, _, err := runGit(ctx, "git", repoDir, "rev-list", "--count", baseSHA+".."+branch)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(countOut) != "1" {
		t.Fatalf("expected squashed review branch to have 1 commit ahead of base, got %q", strings.TrimSpace(countOut))
	}
	if err := gs.Flush(false); err != nil {
		t.Fatal(err)
	}

	// Verify state.json recorded ready_for_review.
	loaded, err := state.Load(gs.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Targets[sbxTarget.ID].Status != "ready_for_review" {
		t.Fatalf("unexpected persisted state: %+v", loaded.Targets[sbxTarget.ID])
	}

	// Merge review branch into main, then run Prune(--merged) -> branch and state entry removed!
	if _, stderr, err := runGit(ctx, "git", repoDir,
		"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
		"merge", "--no-ff", branch, "-m", "merge reviewed skill",
	); err != nil {
		t.Fatalf("git merge failed: %v (%s)", err, stderr)
	}

	pruned, err := gs.Prune(ctx, PruneOptions{Merged: true})
	if err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	if len(pruned) != 1 || pruned[0].TargetID != sbxTarget.ID || !pruned[0].RemovedBranch {
		t.Fatalf("unexpected prune entries: %+v", pruned)
	}
	if gs.branchExists(ctx, branch) {
		t.Fatalf("expected merged branch %q to be deleted", branch)
	}
}

func TestGitSinkSkillChangesTracking(t *testing.T) {
	ctx := context.Background()
	repoDir := initTestGitRepo(t, map[string]string{
		"skills/keep/SKILL.md":   "# keep\n",
		"skills/edit/SKILL.md":   "# edit v1\n",
		"skills/remove/SKILL.md": "# remove\n",
	})

	wtDir := filepath.Join(t.TempDir(), "worktrees")
	gs, err := NewGit(ctx, GitOptions{
		TargetDir:     filepath.Join(repoDir, "skills"),
		WorktreesDir:  wtDir,
		LazyWorktrees: boolP(true),
	})
	if err != nil {
		t.Fatalf("NewGit failed: %v", err)
	}

	target := model.TargetSpec{
		ID:   "host/agy-global",
		Kind: model.KindHost,
		Name: "agy-global",
		Path: "/fake/agy",
	}

	// First sync: keep unchanged, edit modified, remove deleted, brand-new added (vs base_sha).
	stage1 := t.TempDir()
	writeTestFile(t, filepath.Join(stage1, "keep", "SKILL.md"), "# keep\n")
	writeTestFile(t, filepath.Join(stage1, "edit", "SKILL.md"), "# edit v2\n")
	writeTestFile(t, filepath.Join(stage1, "brand-new", "SKILL.md"), "# new\n")
	sum1, err := tree.Scan(stage1, nil)
	if err != nil {
		t.Fatal(err)
	}

	res1, err := gs.Apply(ctx, target, stage1, model.ExtractResult{
		Found:        true,
		Skills:       sum1.Skills,
		SkillDigests: sum1.SkillDigests,
		FileCount:    sum1.FileCount,
		TotalBytes:   sum1.TotalBytes,
		Digest:       sum1.Digest,
	}, false)
	if err != nil {
		t.Fatalf("first Apply failed: %v", err)
	}
	want1 := model.SkillChanges{
		Added:    []string{"brand-new"},
		Modified: []string{"edit"},
		Removed:  []string{"remove"},
	}
	if !reflect.DeepEqual(res1.Changes, want1) {
		t.Fatalf("res1.Changes = %+v, want %+v", res1.Changes, want1)
	}

	// Second sync: remove all remaining skills -> all 3 removed, status=synced (changed=true).
	stageEmpty := t.TempDir()
	sumEmpty, err := tree.Scan(stageEmpty, nil)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := gs.Apply(ctx, target, stageEmpty, model.ExtractResult{
		Found:        true,
		Skills:       sumEmpty.Skills,
		SkillDigests: sumEmpty.SkillDigests,
		FileCount:    sumEmpty.FileCount,
		TotalBytes:   sumEmpty.TotalBytes,
		Digest:       sumEmpty.Digest,
	}, false)
	if err != nil {
		t.Fatalf("empty Apply failed: %v", err)
	}
	want2 := model.SkillChanges{
		Removed: []string{"brand-new", "edit", "keep"},
	}
	if !reflect.DeepEqual(res2.Changes, want2) {
		t.Fatalf("res2.Changes = %+v, want %+v", res2.Changes, want2)
	}
	if res2.Status != "synced" || !res2.Changed {
		t.Fatalf("expected status=synced changed=true when skills removed, got status=%q changed=%v", res2.Status, res2.Changed)
	}
}

func initTestGitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	ctx := context.Background()
	repoDir := t.TempDir()
	if _, stderr, err := runGit(ctx, "git", repoDir, "init"); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, stderr)
	}
	for rel, content := range files {
		writeTestFile(t, filepath.Join(repoDir, filepath.FromSlash(rel)), content)
	}
	if _, stderr, err := runGit(ctx, "git", repoDir, "add", "-A"); err != nil {
		t.Fatalf("git add failed: %v (%s)", err, stderr)
	}
	if _, stderr, err := runGit(ctx, "git", repoDir,
		"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
		"commit", "-m", "initial commit",
	); err != nil {
		t.Fatalf("initial commit failed: %v (%s)", err, stderr)
	}
	return repoDir
}
