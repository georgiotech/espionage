package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

func quoteJSON(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + replacer.Replace(s) + `"`
}
