package tui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2/tree"

	"espionage/internal/model"
	"espionage/internal/scout"
	"espionage/internal/state"
)

// RenderSync prints a styled sync summary table plus a per-target breakdown of added,
// modified, and removed skills when any changes occurred during this execution.
func (r *Renderer) RenderSync(outcomes []model.SyncOutcome, dryRun bool) {
	var b strings.Builder
	b.WriteString(renderHeader("sync", dryRun))
	b.WriteByte('\n')

	if dryRun {
		b.WriteString(styleModifiedText.Render("Dry run — no files, git branches, or state were modified."))
		b.WriteByte('\n')
	}

	if len(outcomes) == 0 {
		b.WriteString(styleMuted.Render("No targets synced."))
		b.WriteByte('\n')
		r.writeLine(b.String())
		return
	}

	// Aggregate execution totals for the top summary strip.
	var (
		syncedCount    int
		unchangedCount int
		cleanCount     int
		missingCount   int
		errorCount     int
		otherCount     int
		totalAdded     int
		totalModified  int
		totalRemoved   int
		anyFileChanged bool
	)
	for _, o := range outcomes {
		switch o.Status {
		case "synced":
			syncedCount++
		case "unchanged":
			unchangedCount++
		case "clean":
			cleanCount++
		case "missing":
			missingCount++
		case "error":
			errorCount++
		default:
			otherCount++
		}
		if o.Changed {
			anyFileChanged = true
		}
		if o.Changes != nil {
			totalAdded += len(o.Changes.Added)
			totalModified += len(o.Changes.Modified)
			totalRemoved += len(o.Changes.Removed)
		}
	}

	statusParts := []string{pluralize(len(outcomes), "target", "targets")}
	if syncedCount > 0 {
		statusParts = append(statusParts, styleAddedText.Render(fmt.Sprintf("%d synced", syncedCount)))
	}
	if cleanCount > 0 {
		statusParts = append(statusParts, styleInfo.Render(fmt.Sprintf("%d clean", cleanCount)))
	}
	if unchangedCount > 0 {
		statusParts = append(statusParts, styleMuted.Render(fmt.Sprintf("%d unchanged", unchangedCount)))
	}
	if missingCount > 0 {
		statusParts = append(statusParts, styleModifiedText.Render(fmt.Sprintf("%d missing", missingCount)))
	}
	if errorCount > 0 {
		statusParts = append(statusParts, styleRemovedText.Render(fmt.Sprintf("%d error", errorCount)))
	}
	if otherCount > 0 {
		statusParts = append(statusParts, styleMuted.Render(fmt.Sprintf("%d other", otherCount)))
	}

	deltaParts := make([]string, 0, 3)
	if totalAdded > 0 {
		deltaParts = append(deltaParts, styleAdded.Render(fmt.Sprintf("+%d added", totalAdded)))
	}
	if totalModified > 0 {
		deltaParts = append(deltaParts, styleModified.Render(fmt.Sprintf("~%d modified", totalModified)))
	}
	if totalRemoved > 0 {
		deltaParts = append(deltaParts, styleRemoved.Render(fmt.Sprintf("-%d removed", totalRemoved)))
	}
	var deltaSummary string
	switch {
	case len(deltaParts) > 0:
		deltaSummary = strings.Join(deltaParts, "  ")
	case anyFileChanged:
		deltaSummary = styleModifiedText.Render("~files updated")
	default:
		deltaSummary = styleMuted.Render("no skill changes")
	}

	b.WriteString(strings.Join(statusParts, styleMuted.Render(" · ")) + styleMuted.Render("  │  ") + deltaSummary)
	b.WriteString("\n\n")

	rows := make([][]string, 0, len(outcomes))
	changedOutcomes := make([]model.SyncOutcome, 0)
	for _, o := range outcomes {
		detail := r.formatSyncDetail(o)
		rows = append(rows, []string{
			styleBold.Render(o.Target.ID),
			renderKind(o.Target.Kind),
			renderStatus(o.Status),
			strconv.Itoa(len(o.Skills)),
			strconv.Itoa(o.FileCount),
			renderDeltaBadges(o.Changes, o.Changed),
			detail,
		})
		if o.Changes != nil && !o.Changes.Empty() {
			changedOutcomes = append(changedOutcomes, o)
		}
	}

	b.WriteString(newStyledTable(
		[]string{"TARGET", "KIND", "STATUS", "SKILLS", "FILES", "CHANGES", "DETAIL"},
		rows,
		map[int]bool{3: true, 4: true},
	))
	b.WriteByte('\n')

	if len(changedOutcomes) > 0 {
		heading := "Skill Changes"
		if dryRun {
			heading = "Planned Skill Changes"
		}
		b.WriteByte('\n')
		b.WriteString(styleSectionHeading.Render(heading))
		b.WriteByte('\n')

		for i, o := range changedOutcomes {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(r.renderSkillChangeTree(o))
			b.WriteByte('\n')
		}
	}

	r.writeLine(strings.TrimRight(b.String(), "\n"))
}

func (r *Renderer) formatSyncDetail(o model.SyncOutcome) string {
	if o.Message != "" {
		msg := truncateEnd(strings.ReplaceAll(o.Message, "\n", " "), 64)
		if o.Status == "error" {
			return styleRemovedText.Render(msg)
		}
		if o.Status == "missing" {
			return styleModifiedText.Render(msg)
		}
		return styleMuted.Render(msg)
	}
	if o.Branch != "" {
		ref := styleInfo.Render(o.Branch)
		if len(o.CommitSHA) >= 7 {
			ref += styleMuted.Render(" @ " + o.CommitSHA[:7])
		}
		return ref
	}
	if o.DestPath != "" {
		return styleMuted.Render(r.shortenPath(o.DestPath))
	}
	return styleMuted.Render("—")
}

func (r *Renderer) renderSkillChangeTree(o model.SyncOutcome) string {
	rootLabel := styleBold.Render(o.Target.ID)
	if o.Branch != "" {
		rootLabel += "  " + styleInfo.Render(o.Branch)
		if len(o.CommitSHA) >= 7 {
			rootLabel += styleMuted.Render(" @ " + o.CommitSHA[:7])
		}
	} else if o.DestPath != "" {
		rootLabel += "  " + styleMuted.Render(r.shortenPath(o.DestPath))
	}

	t := tree.Root(rootLabel).
		Enumerator(tree.RoundedEnumerator).
		EnumeratorStyle(styleBorder.PaddingRight(1))

	for _, skill := range o.Changes.Added {
		t.Child(styleAdded.Render("+ added   ") + "  " + styleAddedText.Render(skill))
	}
	for _, skill := range o.Changes.Modified {
		t.Child(styleModified.Render("~ modified") + "  " + styleModifiedText.Render(skill))
	}
	for _, skill := range o.Changes.Removed {
		t.Child(styleRemoved.Render("- removed ") + "  " + styleRemovedText.Render(skill))
	}

	return t.String()
}

func truncateEnd(s string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxRunes || maxRunes <= 1 {
		return string(runes)
	}
	return string(runes[:maxRunes-1]) + "…"
}

// RenderStatus prints a styled status view matching `espionage sync`.
func (r *Renderer) RenderStatus(st *state.State, statePath string) {
	var b strings.Builder
	b.WriteString(renderHeader("status", false))
	b.WriteByte('\n')

	if st == nil || len(st.Targets) == 0 {
		b.WriteString(styleMuted.Render(fmt.Sprintf("No targets tracked yet (state file: %s)", r.shortenPath(statePath))))
		r.writeLine(b.String())
		return
	}

	ids := make([]string, 0, len(st.Targets))
	hasBranches := false
	hasDeltas := false
	totalSkills := 0
	statusCounts := make(map[string]int)
	for id, ts := range st.Targets {
		ids = append(ids, id)
		totalSkills += len(ts.Skills)
		statusCounts[ts.Status]++
		if ts.Branch != "" {
			hasBranches = true
		}
		if ts.LastChanges != nil && !ts.LastChanges.Empty() {
			hasDeltas = true
		}
	}
	sort.Strings(ids)

	summaryParts := []string{
		pluralize(len(ids), "target", "targets"),
		pluralize(totalSkills, "skill", "skills"),
	}
	for _, key := range []string{"synced", "active", "clean", "ready_for_review", "missing", "empty", "pruned"} {
		if n := statusCounts[key]; n > 0 {
			summaryParts = append(summaryParts, formatStatusCount(key, n))
		}
	}
	b.WriteString(strings.Join(summaryParts, styleMuted.Render(" · ")))
	b.WriteString("\n\n")

	headers := []string{"TARGET", "KIND", "STATUS", "SKILLS", "FILES"}
	rightAlign := map[int]bool{3: true, 4: true}
	if hasDeltas {
		headers = append(headers, "LAST DELTA")
	}
	if hasBranches {
		headers = append(headers, "BRANCH")
	}
	headers = append(headers, "LAST SEEN", "DEST")

	rows := make([][]string, 0, len(ids))
	for _, id := range ids {
		ts := st.Targets[id]
		lastSeen := styleMuted.Render("—")
		if !ts.LastSeen.IsZero() {
			lastSeen = styleMuted.Render(ts.LastSeen.UTC().Format("2006-01-02 15:04Z"))
		}
		dest := styleMuted.Render(r.shortenPath(ts.DestPath))

		row := []string{
			styleBold.Render(ts.ID),
			renderKind(ts.Kind),
			renderStatus(ts.Status),
			strconv.Itoa(len(ts.Skills)),
			strconv.Itoa(ts.FileCount),
		}
		if hasDeltas {
			row = append(row, renderDeltaBadges(ts.LastChanges, false))
		}
		if hasBranches {
			if ts.Branch != "" {
				row = append(row, styleInfo.Render(ts.Branch))
			} else {
				row = append(row, styleMuted.Render("—"))
			}
		}
		row = append(row, lastSeen, dest)
		rows = append(rows, row)
	}

	b.WriteString(newStyledTable(headers, rows, rightAlign))
	r.writeLine(b.String())
}

// RenderScout prints a styled discovery table matching `espionage sync`.
func (r *Renderer) RenderScout(findings []scout.Finding) {
	var b strings.Builder
	b.WriteString(renderHeader("scout", false))
	b.WriteByte('\n')

	if len(findings) == 0 {
		b.WriteString(styleMuted.Render("No candidate skill targets found."))
		r.writeLine(b.String())
		return
	}

	var configured, disabled, unconfigured, totalSkills int
	for _, f := range findings {
		totalSkills += f.SkillCount
		switch f.Configured {
		case "yes":
			configured++
		case "disabled":
			disabled++
		default:
			unconfigured++
		}
	}

	summaryParts := []string{
		pluralize(len(findings), "candidate", "candidates"),
		pluralize(totalSkills, "skill", "skills"),
	}
	if configured > 0 {
		summaryParts = append(summaryParts, styleAddedText.Render(fmt.Sprintf("%d configured", configured)))
	}
	if disabled > 0 {
		summaryParts = append(summaryParts, styleModifiedText.Render(fmt.Sprintf("%d disabled", disabled)))
	}
	if unconfigured > 0 {
		summaryParts = append(summaryParts, styleMuted.Render(fmt.Sprintf("%d unconfigured", unconfigured)))
	}
	b.WriteString(strings.Join(summaryParts, styleMuted.Render(" · ")))
	b.WriteString("\n\n")

	rows := make([][]string, 0, len(findings))
	for _, f := range findings {
		status := renderStatus(f.Status)
		if f.Note != "" {
			status += " " + styleMuted.Render("("+f.Note+")")
		}
		rows = append(rows, []string{
			renderKind(f.Kind),
			styleBold.Render(f.Name),
			styleMuted.Render(f.Path),
			strconv.Itoa(f.SkillCount),
			renderConfigured(f.Configured),
			status,
		})
	}

	b.WriteString(newStyledTable(
		[]string{"KIND", "TARGET", "PATH", "SKILLS", "CONFIGURED", "STATUS"},
		rows,
		map[int]bool{3: true},
	))
	r.writeLine(b.String())
}

// RenderPrune prints a styled prune report matching `espionage sync`.
func (r *Renderer) RenderPrune(entries []model.PruneEntry, dryRun bool) {
	var b strings.Builder
	b.WriteString(renderHeader("prune", dryRun))
	b.WriteByte('\n')

	if len(entries) == 0 {
		b.WriteString(styleMuted.Render("Nothing to prune."))
		r.writeLine(b.String())
		return
	}

	if dryRun {
		b.WriteString(styleModifiedText.Render("Dry run — no worktrees, branches, or state entries were deleted."))
		b.WriteByte('\n')
	}

	var branches, worktrees int
	for _, e := range entries {
		if e.RemovedBranch {
			branches++
		}
		if e.RemovedWorktree {
			worktrees++
		}
	}

	verb := "pruned"
	if dryRun {
		verb = "to prune"
	}
	summaryParts := []string{
		styleRemoved.Render(fmt.Sprintf("-%d %s", len(entries), verb)),
	}
	if branches > 0 {
		summaryParts = append(summaryParts, styleRemovedText.Render(pluralize(branches, "branch", "branches")))
	}
	if worktrees > 0 {
		summaryParts = append(summaryParts, styleRemovedText.Render(pluralize(worktrees, "worktree", "worktrees")))
	}
	b.WriteString(strings.Join(summaryParts, styleMuted.Render(" · ")))
	b.WriteString("\n\n")

	rows := make([][]string, 0, len(entries))
	for _, e := range entries {
		br := styleMuted.Render("—")
		if e.Branch != "" {
			br = styleInfo.Render(e.Branch)
		}
		wt := styleMuted.Render("—")
		if e.WorktreePath != "" {
			wt = styleMuted.Render(r.shortenPath(e.WorktreePath))
		}
		actions := make([]string, 0, 3)
		if e.RemovedBranch {
			actions = append(actions, styleRemoved.Render("-branch"))
		}
		if e.RemovedWorktree {
			actions = append(actions, styleRemoved.Render("-worktree"))
		}
		actions = append(actions, styleMuted.Render("-state"))

		rows = append(rows, []string{
			styleBold.Render(e.TargetID),
			br,
			wt,
			strings.Join(actions, " "),
			styleMuted.Render(e.Reason),
		})
	}

	b.WriteString(newStyledTable(
		[]string{"TARGET", "BRANCH", "WORKTREE", "ACTION", "REASON"},
		rows,
		nil,
	))
	r.writeLine(b.String())
}

// RenderInit prints a styled confirmation after creating a starter config file.
func (r *Renderer) RenderInit(targetPath string) {
	line := styleAdded.Render("✓") + " " + styleBold.Render("Wrote starter config to") + " " + styleInfo.Render(targetPath)
	r.writeLine(line)
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func formatStatusCount(status string, n int) string {
	label := fmt.Sprintf("%d %s", n, status)
	switch status {
	case "synced", "active":
		return styleAddedText.Render(label)
	case "clean":
		return styleInfo.Render(label)
	case "ready_for_review":
		return styleSectionHeading.Render(label)
	case "missing":
		return styleModifiedText.Render(label)
	default:
		return styleMuted.Render(label)
	}
}
