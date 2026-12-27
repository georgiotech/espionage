package sink

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"espionage/internal/model"
	"espionage/internal/state"
)

func TestDirSinkMirrorIdempotencyAndPreservation(t *testing.T) {
	outDir := t.TempDir()
	statePath := filepath.Join(outDir, "state.json")

	ds, err := NewDir(outDir, statePath)
	if err != nil {
		t.Fatalf("NewDir failed: %v", err)
	}

	target := model.TargetSpec{
		ID:      "sbx/hermes-1/default",
		Kind:    model.KindSbx,
		Name:    "hermes-1-default",
		Sandbox: "hermes-1",
		Profile: "default",
		Path:    "/home/agent/.hermes/skills/",
	}

	// First sync: two skills.
	stage1 := t.TempDir()
	writeTestFile(t, filepath.Join(stage1, "skill-a", "SKILL.md"), "# A v1\n")
	writeTestFile(t, filepath.Join(stage1, "skill-b", "SKILL.md"), "# B v1\n")

	res1, err := ds.Apply(context.Background(), target, stage1, model.ExtractResult{
		Found:     true,
		Skills:    []string{"skill-a", "skill-b"},
		FileCount: 2,
		Digest:    "digest-1",
	}, false)
	if err != nil {
		t.Fatalf("first Apply failed: %v", err)
	}
	if !res1.Changed {
		t.Fatal("expected Changed=true on first apply")
	}
	if !reflect.DeepEqual(res1.Changes, model.SkillChanges{Added: []string{"skill-a", "skill-b"}}) {
		t.Fatalf("res1.Changes = %+v, want added=[skill-a skill-b]", res1.Changes)
	}

	// Second sync with same digest: unchanged.
	res2, err := ds.Apply(context.Background(), target, stage1, model.ExtractResult{
		Found:     true,
		Skills:    []string{"skill-a", "skill-b"},
		FileCount: 2,
		Digest:    "digest-1",
	}, false)
	if err != nil {
		t.Fatalf("second Apply failed: %v", err)
	}
	if res2.Changed {
		t.Fatal("expected Changed=false on identical digest")
	}
	if !res2.Changes.Empty() {
		t.Fatalf("expected empty changes on unchanged sync, got %+v", res2.Changes)
	}

	// Third sync: skill-b deleted while sandbox is alive -> removed from dest, skill-a modified, skill-c added.
	stage3 := t.TempDir()
	writeTestFile(t, filepath.Join(stage3, "skill-a", "SKILL.md"), "# A v2\n")
	writeTestFile(t, filepath.Join(stage3, "skill-c", "SKILL.md"), "# C v1\n")

	// Verify dry-run reports the exact delta without mutating state.
	dryRes, err := ds.Apply(context.Background(), target, stage3, model.ExtractResult{
		Found:     true,
		Skills:    []string{"skill-a", "skill-c"},
		FileCount: 2,
		Digest:    "digest-2",
	}, true)
	if err != nil {
		t.Fatalf("dry-run Apply failed: %v", err)
	}
	wantChanges := model.SkillChanges{
		Added:    []string{"skill-c"},
		Modified: []string{"skill-a"},
		Removed:  []string{"skill-b"},
	}
	if !reflect.DeepEqual(dryRes.Changes, wantChanges) {
		t.Fatalf("dryRes.Changes = %+v, want %+v", dryRes.Changes, wantChanges)
	}

	res3, err := ds.Apply(context.Background(), target, stage3, model.ExtractResult{
		Found:     true,
		Skills:    []string{"skill-a", "skill-c"},
		FileCount: 2,
		Digest:    "digest-2",
	}, false)
	if err != nil {
		t.Fatalf("third Apply failed: %v", err)
	}
	if !res3.Changed {
		t.Fatal("expected Changed=true on updated digest")
	}
	if !reflect.DeepEqual(res3.Changes, wantChanges) {
		t.Fatalf("res3.Changes = %+v, want %+v", res3.Changes, wantChanges)
	}
	if _, err := os.Stat(filepath.Join(res3.DestPath, "skill-b")); !os.IsNotExist(err) {
		t.Fatalf("expected deleted skill-b to be pruned from %s", res3.DestPath)
	}

	// Sandbox disappears: MarkMissing must preserve skill-a on disk.
	if status, err := ds.MarkMissing(context.Background(), target, "sandbox stopped", false); err != nil || status != "missing" {
		t.Fatalf("MarkMissing failed: status=%q err=%v", status, err)
	}
	if err := ds.Flush(false); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(res3.DestPath, "skill-a", "SKILL.md")); err != nil {
		t.Fatalf("expected skill-a to be preserved after MarkMissing: %v", err)
	}

	loaded, err := state.Load(statePath)
	if err != nil {
		t.Fatalf("state.Load failed: %v", err)
	}
	ts := loaded.Targets[target.ID]
	if ts == nil || ts.Status != "missing" || ts.LastError != "sandbox stopped" {
		t.Fatalf("unexpected persisted target state: %+v", ts)
	}
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
