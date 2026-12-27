package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"espionage/internal/model"
)

func TestCLIInitSyncAndStatus(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	outDir := filepath.Join(tmp, "extracted")
	hostSkills := filepath.Join(tmp, "my-skills")

	if err := os.MkdirAll(filepath.Join(hostSkills, "sample-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostSkills, "sample-skill", "SKILL.md"), []byte("# sample\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"init", "--config", cfgPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("init failed (code %d): %s", code, stderr.String())
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("expected config file at %s: %v", cfgPath, err)
	}

	stdout.Reset()
	stderr.Reset()
	args := []string{"sync", "--config", cfgPath, "--out", outDir, "--host-path", hostSkills}
	if code := Run(context.Background(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("sync failed (code %d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "sample-skill") {
		t.Errorf("expected sample-skill in sync output, got:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"status", "--config", cfgPath, "--out", outDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("status failed (code %d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "synced") {
		t.Errorf("expected synced status in output, got:\n%s", stdout.String())
	}
}

func TestCLIGitSinkSubdir(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	wtDir := filepath.Join(tmp, "worktrees")
	hostSkills := filepath.Join(tmp, "skills-src")

	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repoDir, "init").CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, out)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repoDir, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("git add failed: %v (%s)", err, out)
	}
	if out, err := exec.Command("git", "-C", repoDir,
		"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
		"commit", "-m", "init",
	).CombinedOutput(); err != nil {
		t.Fatalf("git commit failed: %v (%s)", err, out)
	}

	if err := os.MkdirAll(filepath.Join(hostSkills, "my-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostSkills, "my-skill", "SKILL.md"), []byte("# my-skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	targetSubdir := filepath.Join(repoDir, "curated", "skills")
	cfgPath := filepath.Join(tmp, "git-config.json")
	cfgJSON := `{"sink":"git","output_dir":` + quoteJSON(targetSubdir) + `,"git":{"worktrees_dir":` + quoteJSON(wtDir) + `},"host_targets":[{"name":"skills-src","path":` + quoteJSON(hostSkills) + `}]}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	syncArgs := []string{"sync", "--config", cfgPath}
	if code := Run(context.Background(), syncArgs, &stdout, &stderr); code != 0 {
		t.Fatalf("git sink sync failed (code %d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "espionage/host/skills-src") || !strings.Contains(stdout.String(), "my-skill") {
		t.Errorf("expected branch and skill in sync output, got:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	statusArgs := []string{"status", "--config", cfgPath}
	if code := Run(context.Background(), statusArgs, &stdout, &stderr); code != 0 {
		t.Fatalf("git sink status failed (code %d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "BRANCH") || !strings.Contains(stdout.String(), "espionage/host/skills-src") {
		t.Errorf("expected BRANCH column in status output, got:\n%s", stdout.String())
	}

	// Verify `espionage scout --no-sbx` discovers configured host target cleanly.
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"scout", "--config", cfgPath, "--no-sbx"}, &stdout, &stderr); code != 0 {
		t.Fatalf("scout failed (code %d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "skills-src") || !strings.Contains(stdout.String(), "yes") {
		t.Errorf("expected configured skills-src in scout output, got:\n%s", stdout.String())
	}

	// Verify `espionage prune --target ... --dry-run` previews pruning without deleting.
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"prune", "--config", cfgPath, "--target", "host/skills-src", "--dry-run"}, &stdout, &stderr); code != 0 {
		t.Fatalf("prune dry-run failed (code %d): %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "espionage/host/skills-src") {
		t.Errorf("expected branch in prune dry-run output, got:\n%s", stdout.String())
	}
}

func TestCLISyncSkillChangeLifecycleAndColorFlag(t *testing.T) {
	tmp := t.TempDir()
	outDir := filepath.Join(tmp, "extracted")
	hostSkills := filepath.Join(tmp, "skills-src")
	cfgPath := filepath.Join(tmp, "config.json")
	cfgJSON := `{"sink":"dir","output_dir":` + quoteJSON(outDir) + `,"host_targets":[{"name":"local","path":` + quoteJSON(hostSkills) + `}]}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	writeSkill := func(name, content string) {
		t.Helper()
		dir := filepath.Join(hostSkills, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Pass 1: initial sync adds alpha and beta.
	writeSkill("alpha", "# alpha v1\n")
	writeSkill("beta", "# beta v1\n")

	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"sync", "--config", cfgPath, "--color", "never"}, &stdout, &stderr); code != 0 {
		t.Fatalf("sync 1 failed (code %d): %s", code, stderr.String())
	}
	out1 := stdout.String()
	for _, want := range []string{"+2 added", "+ added", "alpha", "beta"} {
		if !strings.Contains(out1, want) {
			t.Errorf("sync 1 missing %q in:\n%s", want, out1)
		}
	}
	if strings.Contains(out1, "\x1b[") {
		t.Errorf("expected no ANSI codes with --color never")
	}

	// Pass 2: unchanged sync reports no skill changes.
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"sync", "--config", cfgPath, "--color", "never"}, &stdout, &stderr); code != 0 {
		t.Fatalf("sync 2 failed (code %d): %s", code, stderr.String())
	}
	out2 := stdout.String()
	if !strings.Contains(out2, "no skill changes") || strings.Contains(out2, "Skill Changes") {
		t.Errorf("sync 2 expected no skill changes without detail tree, got:\n%s", out2)
	}

	// Mutate skills: modify alpha, remove beta, add gamma.
	writeSkill("alpha", "# alpha v2\n")
	if err := os.RemoveAll(filepath.Join(hostSkills, "beta")); err != nil {
		t.Fatal(err)
	}
	writeSkill("gamma", "# gamma v1\n")

	// Pass 3a: dry-run JSON includes structured changes without modifying state.
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"sync", "--config", cfgPath, "--dry-run", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("sync 3a json dry-run failed (code %d): %s", code, stderr.String())
	}
	var outcomes []model.SyncOutcome
	if err := json.Unmarshal(stdout.Bytes(), &outcomes); err != nil {
		t.Fatalf("unmarshal json outcomes failed: %v\n%s", err, stdout.String())
	}
	if len(outcomes) != 1 || outcomes[0].Changes == nil {
		t.Fatalf("expected 1 outcome with changes, got %+v", outcomes)
	}
	if got := outcomes[0].Changes; strings.Join(got.Added, ",") != "gamma" || strings.Join(got.Modified, ",") != "alpha" || strings.Join(got.Removed, ",") != "beta" {
		t.Fatalf("unexpected JSON changes: %+v", got)
	}

	// Pass 3b: real sync with --color always emits colored add/modify/remove indicators.
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"sync", "--config", cfgPath, "--color", "always"}, &stdout, &stderr); code != 0 {
		t.Fatalf("sync 3b failed (code %d): %s", code, stderr.String())
	}
	out3 := stdout.String()
	if !strings.Contains(out3, "\x1b[") {
		t.Errorf("expected ANSI escape sequences with --color always")
	}
	for _, want := range []string{"+1 added", "~1 modified", "-1 removed", "gamma", "alpha", "beta"} {
		if !strings.Contains(out3, want) {
			t.Errorf("sync 3b missing %q in:\n%s", want, out3)
		}
	}

	// Invalid --color flag returns exit code 2.
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"sync", "--config", cfgPath, "--color", "rainbow"}, &stdout, &stderr); code != 2 {
		t.Fatalf("expected exit code 2 for invalid --color, got %d", code)
	}
}

func quoteJSON(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + replacer.Replace(s) + `"`
}
