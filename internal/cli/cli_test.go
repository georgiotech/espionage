package cli

import (
	"bytes"
	"context"
	"os"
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
