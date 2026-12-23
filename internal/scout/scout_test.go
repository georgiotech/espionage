package scout

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"espionage/internal/config"
	"espionage/internal/model"
)

func TestParseSbxListJSONShapes(t *testing.T) {
	// 1. JSON array
	arr := []byte(`[
		{"name": "hermes-dev", "agent": "hermes", "status": "Running"},
		{"name": "hermes-old", "agent": "hermes", "status": "stopped"}
	]`)
	sbs, err := ParseSbxListJSON(arr)
	if err != nil {
		t.Fatalf("ParseSbxListJSON array failed: %v", err)
	}
	if len(sbs) != 2 || sbs[0].Name != "hermes-dev" || sbs[0].Status != "running" || sbs[1].Status != "stopped" {
		t.Fatalf("unexpected array parse result: %+v", sbs)
	}

	// 2. Wrapped JSON object
	wrapped := []byte(`{"sandboxes": [{"name": "box-1", "state": "running", "kit": "hermes"}]}`)
	sbs, err = ParseSbxListJSON(wrapped)
	if err != nil {
		t.Fatalf("ParseSbxListJSON wrapped failed: %v", err)
	}
	if len(sbs) != 1 || sbs[0].Name != "box-1" || sbs[0].Agent != "hermes" {
		t.Fatalf("unexpected wrapped parse result: %+v", sbs)
	}

	// 3. NDJSON
	ndjson := []byte("{\"name\":\"n1\",\"status\":\"running\"}\n{\"name\":\"n2\",\"status\":\"stopped\"}\n")
	sbs, err = ParseSbxListJSON(ndjson)
	if err != nil {
		t.Fatalf("ParseSbxListJSON ndjson failed: %v", err)
	}
	if len(sbs) != 2 || sbs[0].Name != "n1" || sbs[1].Name != "n2" {
		t.Fatalf("unexpected ndjson parse result: %+v", sbs)
	}
}

func TestParseProbeOutput(t *testing.T) {
	out := "DIR\tdefault\t/home/agent/.hermes/skills/\tweb-search,git-helper\nDIR\tresearch\t/home/agent/.hermes/profiles/research/skills/\tdeep-dive\n"
	dirs := ParseProbeOutput(out)
	if len(dirs) != 2 {
		t.Fatalf("expected 2 dirs, got %d", len(dirs))
	}
	if dirs[0].Profile != "default" || len(dirs[0].Skills) != 2 || dirs[0].Skills[0] != "git-helper" {
		t.Fatalf("unexpected first dir: %+v", dirs[0])
	}
	if dirs[1].Profile != "research" || len(dirs[1].Skills) != 1 || dirs[1].Skills[0] != "deep-dive" {
		t.Fatalf("unexpected second dir: %+v", dirs[1])
	}
}

type fakeScoutRunner struct {
	sandboxes []SandboxInfo
	probed    map[string][]RemoteSkillDir
}

func (f fakeScoutRunner) ListSandboxes(_ context.Context, _ string) ([]SandboxInfo, error) {
	return f.sandboxes, nil
}

func (f fakeScoutRunner) ProbeHermesSkills(_ context.Context, _, sandbox string) ([]RemoteSkillDir, error) {
	return f.probed[sandbox], nil
}

func TestScoutRunHostAndSbxWithConfiguredFlags(t *testing.T) {
	tmp := t.TempDir()
	agyDir := filepath.Join(tmp, "agy-skills")
	codexDir := filepath.Join(tmp, "codex-skills")
	for _, p := range []string{
		filepath.Join(agyDir, "skill-1", "SKILL.md"),
		filepath.Join(agyDir, "skill-2", "SKILL.md"),
		filepath.Join(codexDir, "code-review", "SKILL.md"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# skill\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	disabled := false
	cfg := config.Config{
		HostTargets: []config.HostTargetConfig{
			{Name: "agy-global", Path: agyDir},
		},
		SbxTargets: []config.SbxTargetConfig{
			{Sandbox: "hermes-1", Path: "/home/agent/.hermes/skills/"},
			{Sandbox: "hermes-2", Path: "/home/agent/.hermes/skills/", Enabled: &disabled},
		},
	}

	runner := fakeScoutRunner{
		sandboxes: []SandboxInfo{
			{Name: "hermes-1", Agent: "hermes", Status: "running"},
			{Name: "hermes-2", Agent: "hermes", Status: "running"},
			{Name: "hermes-paused", Agent: "hermes", Status: "stopped"},
		},
		probed: map[string][]RemoteSkillDir{
			"hermes-1": {
				{Profile: "default", Path: "/home/agent/.hermes/skills/", Skills: []string{"alpha", "beta", "gamma"}},
				{Profile: "research", Path: "/home/agent/.hermes/profiles/research/skills/", Skills: []string{"delta"}},
			},
			"hermes-2": {
				{Profile: "default", Path: "/home/agent/.hermes/skills/", Skills: []string{"solo"}},
			},
		},
	}

	findings, warnings, err := Run(context.Background(), cfg, Options{
		IncludeHost: true,
		IncludeSbx:  true,
		HostPresets: []HostPreset{
			{Name: "agy-global", Agent: "agy", Path: agyDir},
			{Name: "codex-global", Agent: "codex", Path: codexDir},
			{Name: "missing-preset", Agent: "claude", Path: filepath.Join(tmp, "missing")},
		},
		Runner: runner,
	})
	if err != nil {
		t.Fatalf("scout.Run failed: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}

	// Expected: agy-global (yes, 2), codex-global (no, 1), hermes-1/default (yes, 3),
	// hermes-1/research (no, 1), hermes-2/default (disabled, 1), hermes-paused (no, stopped).
	if len(findings) != 6 {
		t.Fatalf("expected 6 findings, got %d: %+v", len(findings), findings)
	}

	byName := make(map[string]Finding)
	for _, f := range findings {
		byName[f.Name] = f
	}

	if f := byName["agy-global"]; f.Kind != model.KindHost || f.SkillCount != 2 || f.Configured != "yes" {
		t.Errorf("unexpected agy-global finding: %+v", f)
	}
	if f := byName["codex-global"]; f.Kind != model.KindHost || f.SkillCount != 1 || f.Configured != "no" {
		t.Errorf("unexpected codex-global finding: %+v", f)
	}
	if f := byName["hermes-1/default"]; f.Kind != model.KindSbx || f.SkillCount != 3 || f.Configured != "yes" {
		t.Errorf("unexpected hermes-1/default finding: %+v", f)
	}
	if f := byName["hermes-1/research"]; f.Kind != model.KindSbx || f.SkillCount != 1 || f.Configured != "no" {
		t.Errorf("unexpected hermes-1/research finding: %+v", f)
	}
	if f := byName["hermes-2/default"]; f.Configured != "disabled" || f.SkillCount != 1 {
		t.Errorf("unexpected hermes-2/default finding: %+v", f)
	}
	if f := byName["hermes-paused"]; f.Status != "stopped" || f.Configured != "no" {
		t.Errorf("unexpected hermes-paused finding: %+v", f)
	}
}
