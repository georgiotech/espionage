package tui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"espionage/internal/model"
	"espionage/internal/scout"
	"espionage/internal/state"
)

func TestRenderSyncShowsAddedModifiedRemoved(t *testing.T) {
	outcomes := []model.SyncOutcome{
		{
			Target:    model.TargetSpec{ID: "host/agy-global", Kind: model.KindHost},
			Status:    "synced",
			Branch:    "espionage/host/agy-global",
			CommitSHA: "8f3a2c1999999",
			Changed:   true,
			Skills:    []string{"code-review", "deploy-check", "release-notes"},
			Changes: &model.SkillChanges{
				Added:    []string{"code-review", "release-notes"},
				Modified: []string{"deploy-check"},
				Removed:  []string{"legacy-lint"},
			},
			FileCount: 7,
		},
		{
			Target:    model.TargetSpec{ID: "sbx/hermes-dev/default", Kind: model.KindSbx},
			Status:    "unchanged",
			Branch:    "espionage/sbx/hermes-dev/default",
			CommitSHA: "1122334455",
			Changed:   false,
			Skills:    []string{"web-research"},
			FileCount: 2,
		},
	}

	var plain bytes.Buffer
	New(&plain, ColorNever).RenderSync(outcomes, false)
	out := plain.String()

	if strings.Contains(out, "\x1b[") {
		t.Fatalf("expected no ANSI escape sequences in ColorNever mode, got:\n%q", out)
	}
	for _, want := range []string{
		"espionage sync",
		"+2 added",
		"~1 modified",
		"-1 removed",
		"host/agy-global",
		"Skill Changes",
		"+ added",
		"code-review",
		"release-notes",
		"~ modified",
		"deploy-check",
		"- removed",
		"legacy-lint",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in sync output, got:\n%s", want, out)
		}
	}

	var colored bytes.Buffer
	New(&colored, ColorAlways).RenderSync(outcomes, true)
	colOut := colored.String()
	if !strings.Contains(colOut, "\x1b[") {
		t.Fatalf("expected ANSI escape sequences in ColorAlways mode")
	}
	if !strings.Contains(colOut, "DRY RUN") || !strings.Contains(colOut, "Planned Skill Changes") {
		t.Fatalf("expected dry-run banner and planned heading, got:\n%s", colOut)
	}
}

func TestRenderStatusScoutPruneAndInit(t *testing.T) {
	now := time.Date(2026, 12, 27, 14, 30, 0, 0, time.UTC)
	st := &state.State{
		Version: 1,
		Targets: map[string]*state.TargetState{
			"host/agy-global": {
				ID:        "host/agy-global",
				Kind:      model.KindHost,
				Status:    "active",
				Branch:    "espionage/host/agy-global",
				DestPath:  "/tmp/wt/host__agy-global/skills",
				Skills:    []string{"alpha", "beta"},
				FileCount: 4,
				LastSeen:  now,
				LastChanges: &model.SkillChanges{
					Added:   []string{"beta"},
					Removed: []string{"old"},
				},
			},
		},
	}

	var buf bytes.Buffer
	New(&buf, ColorNever).RenderStatus(st, "/tmp/state.json")
	if out := buf.String(); !strings.Contains(out, "LAST DELTA") || !strings.Contains(out, "+1") || !strings.Contains(out, "-1") {
		t.Errorf("unexpected status output:\n%s", out)
	}

	buf.Reset()
	New(&buf, ColorNever).RenderScout([]scout.Finding{
		{Kind: model.KindHost, Name: "agy-global", Path: "~/.gemini/config/skills", SkillCount: 3, Configured: "yes", Status: "exists"},
		{Kind: model.KindSbx, Name: "hermes-1", Path: "/home/agent/.hermes/skills/", Configured: "no", Status: "stopped", Note: "sandbox not running"},
	})
	if out := buf.String(); !strings.Contains(out, "✓ yes") || !strings.Contains(out, "○ stopped") {
		t.Errorf("unexpected scout output:\n%s", out)
	}

	buf.Reset()
	New(&buf, ColorNever).RenderPrune([]model.PruneEntry{
		{TargetID: "sbx/hermes-1/default", Branch: "espionage/sbx/hermes-1/default", Reason: "merged into main", RemovedBranch: true, DryRun: true},
	}, true)
	if out := buf.String(); !strings.Contains(out, "DRY RUN") || !strings.Contains(out, "-branch") {
		t.Errorf("unexpected prune output:\n%s", out)
	}

	buf.Reset()
	New(&buf, ColorNever).RenderInit("/tmp/config.json")
	if out := buf.String(); !strings.Contains(out, "Wrote starter config to /tmp/config.json") {
		t.Errorf("unexpected init output:\n%s", out)
	}
}
