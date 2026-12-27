package tui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2/tree"
	"github.com/charmbracelet/x/ansi"

	"espionage/internal/model"
	"espionage/internal/scout"
	"espionage/internal/state"
)

// RenderSync prints a responsive sync view plus a per-target breakdown of added,
// modified, and removed skills when any changes occurred during this execution.
func (r *Renderer) RenderSync(outcomes []model.SyncOutcome, dryRun bool) {
	var b strings.Builder
	b.WriteString(renderHeader("sync", dryRun))
	b.WriteByte('\n')

	if dryRun {
		b.WriteString(r.fitLine(styleModifiedText.Render("Dry run — no files, git branches, or state were modified.")))
		b.WriteByte('\n')
	}

	if len(outcomes) == 0 {
		b.WriteString(styleMuted.Render("No targets synced."))
		b.WriteByte('\n')
		r.writeLine(b.String())
		return
	}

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
	changedOutcomes := make([]model.SyncOutcome, 0)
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
			if !o.Changes.Empty() {
				changedOutcomes = append(changedOutcomes, o)
			}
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

	b.WriteString(r.formatSummaryStrip(strings.Join(statusParts, styleMuted.Render(" · ")), deltaSummary))
	b.WriteString("\n\n")

	switch r.tier() {
	case tierNarrow:
		b.WriteString(r.renderSyncCards(outcomes))
	case tierMedium:
		rows := make([][]string, 0, len(outcomes))
		for _, o := range outcomes {
			rows = append(rows, []string{
				renderTargetID(o.Target.ID),
				renderStatus(o.Status),
				strconv.Itoa(len(o.Skills)),
				renderDeltaBadges(o.Changes, o.Changed),
				r.formatSyncDetail(o),
			})
		}
		b.WriteString(r.renderFittedTable(
			[]string{"TARGET", "STATUS", "SKILLS", "CHANGES", "DETAIL"},
			rows,
			map[int]bool{2: true},
			4,
		))
	default: // tierWide
		rows := make([][]string, 0, len(outcomes))
		for _, o := range outcomes {
			rows = append(rows, []string{
				renderTargetID(o.Target.ID),
				renderStatus(o.Status),
				strconv.Itoa(len(o.Skills)),
				strconv.Itoa(o.FileCount),
				renderDeltaBadges(o.Changes, o.Changed),
				r.formatSyncDetail(o),
			})
		}
		b.WriteString(r.renderFittedTable(
			[]string{"TARGET", "STATUS", "SKILLS", "FILES", "CHANGES", "DETAIL"},
			rows,
			map[int]bool{2: true, 3: true},
			5,
		))
	}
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

func (r *Renderer) renderSyncCards(outcomes []model.SyncOutcome) string {
	var b strings.Builder
	for i, o := range outcomes {
		if i > 0 {
			b.WriteByte('\n')
		}
		left := renderStatusIcon(o.Status) + " " + renderTargetID(o.Target.ID)
		right := ""
		if (o.Changes != nil && !o.Changes.Empty()) || o.Changed {
			right = renderDeltaBadges(o.Changes, o.Changed)
		}
		b.WriteString(r.renderCardHeader(left, right))
		b.WriteByte('\n')

		meta := []string{styleMuted.Render(o.Status)}
		if len(o.Skills) > 0 || o.Status != "missing" {
			meta = append(meta, styleMuted.Render(pluralize(len(o.Skills), "skill", "skills")))
		}
		if detail := r.formatSyncDetail(o); ansi.Strip(detail) != "—" {
			meta = append(meta, detail)
		}
		b.WriteString(r.fitLine("  " + strings.Join(meta, styleMuted.Render(" · "))))
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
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
	rootLabel := renderTargetID(o.Target.ID)
	if r.tier() != tierNarrow {
		if o.Branch != "" {
			rootLabel += "  " + styleInfo.Render(o.Branch)
			if len(o.CommitSHA) >= 7 {
				rootLabel += styleMuted.Render(" @ " + o.CommitSHA[:7])
			}
		} else if o.DestPath != "" {
			rootLabel += "  " + styleMuted.Render(r.shortenPath(o.DestPath))
		}
	}
	rootLabel = r.fitLine(rootLabel)

	t := tree.Root(rootLabel).
		Enumerator(tree.RoundedEnumerator).
		EnumeratorStyle(styleBorder.PaddingRight(1))

	childBudget := 0
	if r.width > 0 {
		childBudget = r.width - 4 // "├── " enumerator width
		if childBudget < 16 {
			childBudget = 16
		}
	}
	addChild := func(badge, name string) {
		line := badge + "  " + name
		if childBudget > 0 && ansi.StringWidth(line) > childBudget {
			line = ansi.Truncate(line, childBudget, "…")
		}
		t.Child(line)
	}

	for _, skill := range o.Changes.Added {
		addChild(styleAdded.Render("+ added   "), styleAddedText.Render(skill))
	}
	for _, skill := range o.Changes.Modified {
		addChild(styleModified.Render("~ modified"), styleModifiedText.Render(skill))
	}
	for _, skill := range o.Changes.Removed {
		addChild(styleRemoved.Render("- removed "), styleRemovedText.Render(skill))
	}

	return t.String()
}

// RenderStatus prints a responsive status view matching `espionage sync`.
func (r *Renderer) RenderStatus(st *state.State, statePath string) {
	var b strings.Builder
	b.WriteString(renderHeader("status", false))
	b.WriteByte('\n')

	if st == nil || len(st.Targets) == 0 {
		b.WriteString(r.fitLine(styleMuted.Render(fmt.Sprintf("No targets tracked yet (state file: %s)", r.shortenPath(statePath)))))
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
	b.WriteString(r.wrapSummaryParts(summaryParts))
	b.WriteString("\n\n")

	now := r.now()

	switch r.tier() {
	case tierNarrow:
		b.WriteString(r.renderStatusCards(st, ids, now))
	case tierMedium:
		headers := []string{"TARGET", "STATUS", "SKILLS"}
		rightAlign := map[int]bool{2: true}
		if hasDeltas {
			headers = append(headers, "DELTA")
		}
		if hasBranches {
			headers = append(headers, "BRANCH")
		} else {
			headers = append(headers, "DEST")
		}
		flexCol := len(headers) - 1
		headers = append(headers, "SEEN")

		rows := make([][]string, 0, len(ids))
		for _, id := range ids {
			ts := st.Targets[id]
			row := []string{
				renderTargetID(ts.ID),
				renderStatus(ts.Status),
				strconv.Itoa(len(ts.Skills)),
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
			} else {
				row = append(row, styleMuted.Render(r.shortenPath(ts.DestPath)))
			}
			row = append(row, styleMuted.Render(formatRelativeTime(ts.LastSeen, now)))
			rows = append(rows, row)
		}
		b.WriteString(r.renderFittedTable(headers, rows, rightAlign, flexCol))
	default: // tierWide
		showDest := !hasBranches || r.width == 0 || r.width >= 140
		headers := []string{"TARGET", "STATUS", "SKILLS", "FILES"}
		rightAlign := map[int]bool{2: true, 3: true}
		if hasDeltas {
			headers = append(headers, "LAST DELTA")
		}
		flexCol := len(headers)
		if hasBranches {
			headers = append(headers, "BRANCH")
		}
		headers = append(headers, "LAST SEEN")
		if showDest {
			flexCol = len(headers)
			headers = append(headers, "DEST")
		}

		rows := make([][]string, 0, len(ids))
		for _, id := range ids {
			ts := st.Targets[id]
			row := []string{
				renderTargetID(ts.ID),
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
			row = append(row, styleMuted.Render(formatRelativeTime(ts.LastSeen, now)))
			if showDest {
				row = append(row, styleMuted.Render(r.shortenPath(ts.DestPath)))
			}
			rows = append(rows, row)
		}
		b.WriteString(r.renderFittedTable(headers, rows, rightAlign, flexCol))
	}

	r.writeLine(b.String())
}

func (r *Renderer) renderStatusCards(st *state.State, ids []string, now time.Time) string {
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte('\n')
		}
		ts := st.Targets[id]
		left := renderStatusIcon(ts.Status) + " " + renderTargetID(ts.ID)
		right := ""
		if ts.LastChanges != nil && !ts.LastChanges.Empty() {
			right = renderDeltaBadges(ts.LastChanges, false)
		}
		b.WriteString(r.renderCardHeader(left, right))
		b.WriteByte('\n')

		meta := []string{
			styleMuted.Render(ts.Status),
			styleMuted.Render(pluralize(len(ts.Skills), "skill", "skills")),
			styleMuted.Render(pluralize(ts.FileCount, "file", "files")),
		}
		if seen := formatRelativeTime(ts.LastSeen, now); seen != "—" {
			meta = append(meta, styleMuted.Render(seen))
		}
		b.WriteString(r.fitLine("  " + strings.Join(meta, styleMuted.Render(" · "))))
		b.WriteByte('\n')

		if ts.Branch != "" {
			b.WriteString(r.fitLine("  " + styleInfo.Render(ts.Branch)))
			b.WriteByte('\n')
		} else if ts.DestPath != "" {
			b.WriteString(r.fitLine("  " + styleMuted.Render(r.shortenPath(ts.DestPath))))
			b.WriteByte('\n')
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// RenderScout prints a responsive discovery view matching `espionage sync`.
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
	b.WriteString(r.wrapSummaryParts(summaryParts))
	b.WriteString("\n\n")

	switch r.tier() {
	case tierNarrow:
		b.WriteString(r.renderScoutCards(findings))
	case tierMedium:
		rows := make([][]string, 0, len(findings))
		for _, f := range findings {
			rows = append(rows, []string{
				renderKind(f.Kind),
				styleBold.Render(f.Name),
				styleMuted.Render(f.Path),
				strconv.Itoa(f.SkillCount),
				renderConfigured(f.Configured),
				renderStatus(f.Status),
			})
		}
		b.WriteString(r.renderFittedTable(
			[]string{"KIND", "TARGET", "PATH", "SKILLS", "CFG", "STATUS"},
			rows,
			map[int]bool{3: true},
			2,
		))
	default: // tierWide
		showNotes := r.width == 0 || r.width >= 135
		rows := make([][]string, 0, len(findings))
		for _, f := range findings {
			status := renderStatus(f.Status)
			if showNotes && f.Note != "" {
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
		flexCol := 2
		if showNotes {
			flexCol = 5
		}
		b.WriteString(r.renderFittedTable(
			[]string{"KIND", "TARGET", "PATH", "SKILLS", "CONFIGURED", "STATUS"},
			rows,
			map[int]bool{3: true},
			flexCol,
		))
	}

	r.writeLine(b.String())
}

func (r *Renderer) renderScoutCards(findings []scout.Finding) string {
	var b strings.Builder
	for i, f := range findings {
		if i > 0 {
			b.WriteByte('\n')
		}
		left := renderStatusIcon(f.Status) + " " + renderKind(f.Kind) + " " + styleBold.Render(f.Name)
		right := renderConfigured(f.Configured)
		b.WriteString(r.renderCardHeader(left, right))
		b.WriteByte('\n')

		meta := []string{
			styleMuted.Render(f.Status),
			styleMuted.Render(pluralize(f.SkillCount, "skill", "skills")),
			styleMuted.Render(f.Path),
		}
		b.WriteString(r.fitLine("  " + strings.Join(meta, styleMuted.Render(" · "))))
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// RenderPrune prints a responsive prune report matching `espionage sync`.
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
		b.WriteString(r.fitLine(styleModifiedText.Render("Dry run — no worktrees, branches, or state entries were deleted.")))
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
	b.WriteString(r.fitLine(strings.Join(summaryParts, styleMuted.Render(" · "))))
	b.WriteString("\n\n")

	switch r.tier() {
	case tierNarrow:
		b.WriteString(r.renderPruneCards(entries))
	case tierMedium:
		rows := make([][]string, 0, len(entries))
		for _, e := range entries {
			br := styleMuted.Render("—")
			if e.Branch != "" {
				br = styleInfo.Render(e.Branch)
			}
			rows = append(rows, []string{
				renderTargetID(e.TargetID),
				br,
				renderPruneActions(e),
				styleMuted.Render(shortenReason(e.Reason)),
			})
		}
		b.WriteString(r.renderFittedTable(
			[]string{"TARGET", "BRANCH", "ACTION", "REASON"},
			rows,
			nil,
			1,
		))
	default: // tierWide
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
			rows = append(rows, []string{
				renderTargetID(e.TargetID),
				br,
				wt,
				renderPruneActions(e),
				styleMuted.Render(shortenReason(e.Reason)),
			})
		}
		b.WriteString(r.renderFittedTable(
			[]string{"TARGET", "BRANCH", "WORKTREE", "ACTION", "REASON"},
			rows,
			nil,
			2,
		))
	}

	r.writeLine(b.String())
}

func (r *Renderer) renderPruneCards(entries []model.PruneEntry) string {
	var b strings.Builder
	for i, e := range entries {
		if i > 0 {
			b.WriteByte('\n')
		}
		left := renderTargetID(e.TargetID)
		right := renderPruneActions(e)
		b.WriteString(r.renderCardHeader(left, right))
		b.WriteByte('\n')

		if e.Branch != "" {
			b.WriteString(r.fitLine("  " + styleInfo.Render(e.Branch)))
			b.WriteByte('\n')
		}
		if e.Reason != "" {
			b.WriteString(r.fitLine("  " + styleMuted.Render(shortenReason(e.Reason))))
			b.WriteByte('\n')
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderPruneActions(e model.PruneEntry) string {
	actions := make([]string, 0, 3)
	if e.RemovedBranch {
		actions = append(actions, styleRemoved.Render("-branch"))
	}
	if e.RemovedWorktree {
		actions = append(actions, styleRemoved.Render("-worktree"))
	}
	actions = append(actions, styleMuted.Render("-state"))
	return strings.Join(actions, " ")
}

// RenderInit prints a styled confirmation after creating a starter config file.
func (r *Renderer) RenderInit(targetPath string) {
	line := styleAdded.Render("✓") + " " + styleBold.Render("Wrote starter config to") + " " + styleInfo.Render(targetPath)
	r.writeLine(line)
}

func truncateEnd(s string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxRunes || maxRunes <= 1 {
		return string(runes)
	}
	return string(runes[:maxRunes-1]) + "…"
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
