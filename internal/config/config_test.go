package config

import (
	"os"
	"path/filepath"
	"testing"

	"espionage/internal/model"
)

func TestDefaultConfigPrePopulatesGlobalAgyOnly(t *testing.T) {
	cfg := DefaultConfig()
	if len(cfg.HostTargets) != 2 {
		t.Fatalf("expected 2 default agy host targets, got %d", len(cfg.HostTargets))
	}
	if cfg.HostTargets[0].Path != "~/.gemini/config/skills" {
		t.Errorf("unexpected first host target path: %q", cfg.HostTargets[0].Path)
	}
	if cfg.HostTargets[1].Path != "~/.gemini/antigravity/skills" {
		t.Errorf("unexpected second host target path: %q", cfg.HostTargets[1].Path)
	}
	if len(cfg.SbxTargets) != 0 {
		t.Errorf("expected no default sbx targets, got %d", len(cfg.SbxTargets))
	}
}

func TestLoadCustomConfigAndDefaults(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	content := `{
  "output_dir": "/tmp/out",
  "host_targets": [
    {"name": "custom-skills", "path": "/tmp/my-skills"}
  ],
  "sbx_targets": [
    {"sandbox": "hermes-dev"},
    {"sandbox": "hermes-disabled", "enabled": false}
  ]
}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !loaded {
		t.Fatal("expected loaded=true")
	}

	targets, err := cfg.ResolvedTargets()
	if err != nil {
		t.Fatalf("ResolvedTargets failed: %v", err)
	}
	if len(targets) != 2 {
		t.Fatalf("expected 2 enabled targets, got %d", len(targets))
	}

	if targets[0].Kind != model.KindHost || targets[0].ID != "host/custom-skills" {
		t.Errorf("unexpected host target: %+v", targets[0])
	}
	if targets[1].Kind != model.KindSbx || targets[1].Sandbox != "hermes-dev" {
		t.Errorf("unexpected sbx target: %+v", targets[1])
	}
	if targets[1].Path != DefaultSbxHermesPath {
		t.Errorf("sbx default path = %q, want %q", targets[1].Path, DefaultSbxHermesPath)
	}
}

func TestParseSbxFlag(t *testing.T) {
	st, err := ParseSbxFlag("hermes-1")
	if err != nil {
		t.Fatalf("ParseSbxFlag failed: %v", err)
	}
	if st.Sandbox != "hermes-1" || st.Path != DefaultSbxHermesPath {
		t.Errorf("unexpected parsed sbx target: %+v", st)
	}

	st2, err := ParseSbxFlag("hermes-2:/custom/hermes/skills")
	if err != nil {
		t.Fatalf("ParseSbxFlag with path failed: %v", err)
	}
	if st2.Sandbox != "hermes-2" || st2.Path != "/custom/hermes/skills" {
		t.Errorf("unexpected parsed sbx target: %+v", st2)
	}
}

func TestGitSinkConfigValidation(t *testing.T) {
	cfg := DefaultConfig()
	kind, err := cfg.ResolvedSinkKind()
	if err != nil || kind != model.SinkDir {
		t.Fatalf("default sink = (%q, %v), want (%q, nil)", kind, err, model.SinkDir)
	}

	cfg.Sink = model.SinkGit
	kind, err = cfg.ResolvedSinkKind()
	if err != nil || kind != model.SinkGit {
		t.Fatalf("git sink = (%q, %v), want (%q, nil)", kind, err, model.SinkGit)
	}
	if err := cfg.ValidateGitSink(); err != nil {
		t.Fatalf("expected valid default git sink config, got %v", err)
	}

	cfg.Git.CommitMode = "bogus"
	if err := cfg.ValidateGitSink(); err == nil {
		t.Fatal("expected error for invalid git.commit_mode")
	}

	cfg.Sink = "unknown"
	if _, err := cfg.ResolvedSinkKind(); err == nil {
		t.Fatal("expected error for invalid sink kind")
	}
}
