package sink

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"espionage/internal/model"
	"espionage/internal/state"
)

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

	// Ensure .git pointer survived mirroring at worktree root and main repo stayed untouched.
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

func TestGitSinkSubdirectoryAndCommitModes(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	if _, stderr, err := runGit(ctx, "git", repoDir, "init"); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, stderr)
	}
	writeTestFile(t, filepath.Join(repoDir, "README.md"), "# mixin repo\n")
	writeTestFile(t, filepath.Join(repoDir, "spec.yaml"), "kind: mixin\n")
	if _, stderr, err := runGit(ctx, "git", repoDir, "add", "-A"); err != nil {
		t.Fatalf("git add failed: %v (%s)", err, stderr)
	}
	if _, stderr, err := runGit(ctx, "git", repoDir,
		"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
		"commit", "-m", "initial commit",
	); err != nil {
		t.Fatalf("initial git commit failed: %v (%s)", err, stderr)
	}
	baseSHAOut, _, err := runGit(ctx, "git", repoDir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD failed: %v", err)
	}
	baseSHA := strings.TrimSpace(baseSHAOut)

	// Target directory is a not-yet-created nested subdirectory inside the repo.
	nestedTargetDir := filepath.Join(repoDir, "files", "home", ".hermes", "skills")
	wtDir := filepath.Join(t.TempDir(), "worktrees")

	gs, err := NewGit(ctx, GitOptions{
		TargetDir:    nestedTargetDir,
		WorktreesDir: wtDir,
		CommitMode:   "amend",
	})
	if err != nil {
		t.Fatalf("NewGit failed: %v", err)
	}
	wantRel := filepath.Join("files", "home", ".hermes", "skills")
	if gs.RelSubdir() != wantRel {
		t.Fatalf("RelSubdir() = %q, want %q", gs.RelSubdir(), wantRel)
	}

	target := model.TargetSpec{
		ID:      "sbx/hermes-1/default",
		Kind:    model.KindSbx,
		Name:    "hermes-1-default",
		Sandbox: "hermes-1",
		Profile: "default",
		Path:    "/home/agent/.hermes/skills/",
	}

	// First sync.
	stage1 := t.TempDir()
	writeTestFile(t, filepath.Join(stage1, "web", "SKILL.md"), "# web v1\n")
	res1, err := gs.Apply(ctx, target, stage1, model.ExtractResult{
		Found:     true,
		Skills:    []string{"web"},
		FileCount: 1,
		Digest:    "d1",
	}, false)
	if err != nil {
		t.Fatalf("first Apply failed: %v", err)
	}
	if !res1.Changed || res1.CommitSHA == "" || res1.CommitSHA == baseSHA {
		t.Fatalf("expected new commit off baseSHA %s, got %+v", baseSHA, res1)
	}

	// Verify unrelated repo files remain intact in the worktree.
	if _, err := os.Stat(filepath.Join(gs.WorktreePath(target), "spec.yaml")); err != nil {
		t.Fatalf("expected spec.yaml to remain intact in worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(res1.DestPath, "web", "SKILL.md")); err != nil {
		t.Fatalf("expected web/SKILL.md inside nested target dir: %v", err)
	}

	// Second sync with same digest -> unchanged.
	res2, err := gs.Apply(ctx, target, stage1, model.ExtractResult{
		Found:     true,
		Skills:    []string{"web"},
		FileCount: 1,
		Digest:    "d1",
	}, false)
	if err != nil {
		t.Fatalf("second Apply failed: %v", err)
	}
	if res2.Changed {
		t.Fatal("expected Changed=false on identical digest")
	}

	// Third sync with updated content -> amend keeps a single commit ahead of baseSHA.
	stage3 := t.TempDir()
	writeTestFile(t, filepath.Join(stage3, "web", "SKILL.md"), "# web v2\n")
	res3, err := gs.Apply(ctx, target, stage3, model.ExtractResult{
		Found:     true,
		Skills:    []string{"web"},
		FileCount: 1,
		Digest:    "d2",
	}, false)
	if err != nil {
		t.Fatalf("third Apply failed: %v", err)
	}
	if !res3.Changed || res3.CommitSHA == res1.CommitSHA {
		t.Fatalf("expected amended commit SHA to change from %s, got %+v", res1.CommitSHA, res3)
	}

	revCount, _, err := runGit(ctx, "git", gs.WorktreePath(target), "rev-list", "--count", baseSHA+"..HEAD")
	if err != nil {
		t.Fatalf("rev-list failed: %v", err)
	}
	if strings.TrimSpace(revCount) != "1" {
		t.Fatalf("amend mode commit count ahead of base = %q, want 1", strings.TrimSpace(revCount))
	}

	// Target disappears -> worktree & branch preserved, state updated.
	if err := gs.MarkMissing(ctx, target, "sandbox stopped", false); err != nil {
		t.Fatalf("MarkMissing failed: %v", err)
	}
	if err := gs.Flush(false); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	loaded, err := state.Load(gs.StatePath())
	if err != nil {
		t.Fatalf("state.Load failed: %v", err)
	}
	ts := loaded.Targets[target.ID]
	if ts == nil || ts.Status != "missing" || ts.Branch != "espionage/sbx/hermes-1/default" || ts.BaseSHA != baseSHA {
		t.Fatalf("unexpected persisted state: %+v", ts)
	}

	// Main repo working tree must remain spotless (state.json is stored in wtDir, not repoDir).
	mainStatus, _, err := runGit(ctx, "git", repoDir, "status", "--porcelain")
	if err != nil {
		t.Fatalf("git status failed: %v", err)
	}
	if strings.TrimSpace(mainStatus) != "" {
		t.Fatalf("expected spotless main repo working tree, got:\n%s", mainStatus)
	}
}
