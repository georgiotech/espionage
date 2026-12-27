package tui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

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

func TestResponsiveBreakpointsNeverOverflowWidth(t *testing.T) {
	fixedNow := time.Date(2026, 12, 27, 15, 30, 0, 0, time.UTC)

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
			Target:  model.TargetSpec{ID: "sbx/old-sandbox/default", Kind: model.KindSbx},
			Status:  "missing",
			Message: `sandbox "old-sandbox" unreachable (exit 1): sandbox not found`,
		},
	}

	st := &state.State{
		Version: 1,
		Targets: map[string]*state.TargetState{
			"host/agy-global": {
				ID:        "host/agy-global",
				Kind:      model.KindHost,
				Status:    "active",
				Branch:    "espionage/host/agy-global",
				DestPath:  "/Users/demo/.local/share/espionage/worktrees/skills-repo-12345678/host__agy-global/skills",
				Skills:    []string{"alpha", "beta"},
				FileCount: 5,
				LastSeen:  fixedNow.Add(-5 * time.Minute),
				LastChanges: &model.SkillChanges{
					Added:    []string{"beta"},
					Modified: []string{"alpha"},
					Removed:  []string{"old"},
				},
			},
		},
	}

	findings := []scout.Finding{
		{Kind: model.KindHost, Name: "agy-global", Path: "~/.gemini/config/skills", SkillCount: 4, Configured: "yes", Status: "exists"},
		{Kind: model.KindSbx, Name: "hermes-dev/experimental", Path: "/home/agent/.hermes/profiles/experimental/skills/", SkillCount: 2, Configured: "no", Status: "running"},
		{Kind: model.KindSbx, Name: "staging-agent", Path: "/home/agent/.hermes/skills/", SkillCount: 0, Configured: "disabled", Status: "stopped", Note: "sandbox not running; skipped probe"},
	}

	pruneEntries := []model.PruneEntry{
		{
			TargetID:        "sbx/hermes-dev/research",
			Branch:          "espionage/sbx/hermes-dev/research",
			WorktreePath:    "/Users/demo/worktrees/sbx__hermes-dev__research",
			Reason:          "merged into fe284c53fc5902ce8090f433dc11a6fc776bd4f6",
			RemovedBranch:   true,
			RemovedWorktree: true,
			DryRun:          true,
		},
	}

	for _, width := range []int{140, 115, 90, 80, 65, 50} {
		checkWidth := func(name, out string) {
			t.Helper()
			for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				if w := ansi.StringWidth(line); w > width {
					t.Errorf("%s at width=%d: line %d has visible width %d > %d:\n%q\nfull output:\n%s", name, width, i+1, w, width, line, out)
				}
			}
			if width < mediumBreakpoint && strings.Contains(out, "╭") {
				t.Errorf("%s at narrow width=%d should use stacked cards instead of rounded table:\n%s", name, width, out)
			}
			if width >= mediumBreakpoint && !strings.Contains(out, "╭") {
				t.Errorf("%s at width=%d should render a rounded table:\n%s", name, width, out)
			}
		}

		var buf bytes.Buffer
		r := New(&buf, ColorAlways).WithWidth(width).WithNow(func() time.Time { return fixedNow })

		r.RenderSync(outcomes, false)
		checkWidth("sync", buf.String())

		buf.Reset()
		r.RenderStatus(st, "/tmp/state.json")
		checkWidth("status", buf.String())
		if !strings.Contains(buf.String(), "5m ago") {
			t.Errorf("status at width=%d expected relative time '5m ago', got:\n%s", width, buf.String())
		}

		buf.Reset()
		r.RenderScout(findings)
		checkWidth("scout", buf.String())

		buf.Reset()
		r.RenderPrune(pruneEntries, true)
		checkWidth("prune", buf.String())
		if !strings.Contains(buf.String(), "merged into fe284c5") {
			t.Errorf("prune at width=%d expected abbreviated SHA 'merged into fe284c5', got:\n%s", width, buf.String())
		}
		if strings.Contains(buf.String(), "fe284c53fc5902ce8090f433dc11a6fc776bd4f6") {
			t.Errorf("prune at width=%d should not render full 40-char SHA", width)
		}
	}
}

func TestFormatRelativeTimeAndShortenReason(t *testing.T) {
	now := time.Date(2026, 12, 27, 15, 30, 0, 0, time.UTC)
	cases := []struct {
		t    time.Time
		want string
	}{
		{time.Time{}, "—"},
		{now.Add(-20 * time.Second), "just now"},
		{now.Add(-7 * time.Minute), "7m ago"},
		{now.Add(-3 * time.Hour), "3h ago"},
		{now.Add(-5 * 24 * time.Hour), "5d ago"},
		{now.Add(-45 * 24 * time.Hour), "2026-11-12"},
	}
	for _, tc := range cases {
		if got := formatRelativeTime(tc.t, now); got != tc.want {
			t.Errorf("formatRelativeTime(%v) = %q, want %q", tc.t, got, tc.want)
		}
	}

	if got := shortenReason("merged into fe284c53fc5902ce8090f433dc11a6fc776bd4f6"); got != "merged into fe284c5" {
		t.Errorf("shortenReason full SHA = %q", got)
	}
	if got := shortenReason("merged into main"); got != "merged into main" {
		t.Errorf("shortenReason branch = %q", got)
	}
}
