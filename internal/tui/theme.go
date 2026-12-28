package tui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"espionage/internal/model"
)

// ColorMode controls whether ANSI colors and styling are emitted.
type ColorMode string

const (
	ColorAuto   ColorMode = "auto"
	ColorAlways ColorMode = "always"
	ColorNever  ColorMode = "never"
)

// Responsive terminal width breakpoints.
const (
	wideBreakpoint   = 115
	mediumBreakpoint = 80
)

type layoutTier int

const (
	tierWide   layoutTier = iota // unconstrained (piped/non-TTY) or width >= 115
	tierMedium                   // 80 <= width < 115
	tierNarrow                   // 0 < width < 80
)

// ParseColorMode validates a --color flag value.
func ParseColorMode(raw string) (ColorMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return ColorAuto, nil
	case "always", "true", "yes", "on":
		return ColorAlways, nil
	case "never", "false", "no", "off":
		return ColorNever, nil
	default:
		return "", fmt.Errorf("invalid --color value %q (expected auto, always, or never)", raw)
	}
}

// Palette defines cohesive colors readable on both dark and light terminals.
var (
	colorAccent   = lipgloss.Color("#A78BFA") // soft violet
	colorAdded    = lipgloss.Color("#22C55E") // emerald green
	colorModified = lipgloss.Color("#F59E0B") // warm amber
	colorRemoved  = lipgloss.Color("#EF4444") // coral red
	colorInfo     = lipgloss.Color("#38BDF8") // sky cyan
	colorHost     = lipgloss.Color("#818CF8") // indigo
	colorMuted    = lipgloss.Color("#64748B") // slate gray
	colorBorder   = lipgloss.Color("#475569") // subtle border slate
	colorDarkText = lipgloss.Color("#0F172A") // high-contrast text for solid pills
)

// Reusable styles.
var (
	styleBrand = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)

	styleCmd = lipgloss.NewStyle().
			Bold(true)

	styleDryRunPill = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorDarkText).
			Background(colorModified).
			Padding(0, 1)

	styleSectionHeading = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorAccent)

	styleAdded     = lipgloss.NewStyle().Bold(true).Foreground(colorAdded)
	styleAddedText = lipgloss.NewStyle().Foreground(colorAdded)

	styleModified     = lipgloss.NewStyle().Bold(true).Foreground(colorModified)
	styleModifiedText = lipgloss.NewStyle().Foreground(colorModified)

	styleRemoved     = lipgloss.NewStyle().Bold(true).Foreground(colorRemoved)
	styleRemovedText = lipgloss.NewStyle().Foreground(colorRemoved)

	styleInfo  = lipgloss.NewStyle().Foreground(colorInfo)
	styleHost  = lipgloss.NewStyle().Foreground(colorHost)
	styleMuted = lipgloss.NewStyle().Foreground(colorMuted)
	styleBold  = lipgloss.NewStyle().Bold(true)

	styleHeaderCell = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent).
			Padding(0, 1)

	styleCell = lipgloss.NewStyle().
			Padding(0, 1)

	styleBorder = lipgloss.NewStyle().
			Foreground(colorBorder)
)

// Renderer writes styled, width-aware CLI views to an io.Writer.
type Renderer struct {
	out     io.Writer
	profile colorprofile.Profile
	homeDir string
	width   int // 0 means unconstrained (non-TTY / piped)
	now     func() time.Time
}

// New creates a Renderer for w respecting mode, terminal width (TTY or $COLUMNS),
// and standard terminal env vars (NO_COLOR, CLICOLOR_FORCE, etc.).
func New(w io.Writer, mode ColorMode) *Renderer {
	var prof colorprofile.Profile
	switch mode {
	case ColorNever:
		prof = colorprofile.NoTTY
	case ColorAlways:
		prof = colorprofile.TrueColor
	default:
		prof = colorprofile.Detect(w, os.Environ())
	}
	home, _ := os.UserHomeDir()
	return &Renderer{
		out:     w,
		profile: prof,
		homeDir: home,
		width:   detectWidth(w),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

// WithWidth returns a copy of r constrained to the given terminal width (0 = unconstrained).
func (r *Renderer) WithWidth(width int) *Renderer {
	cp := *r
	if width < 0 {
		width = 0
	}
	cp.width = width
	return &cp
}

// WithNow returns a copy of r using fn as the current clock (for deterministic relative timestamps).
func (r *Renderer) WithNow(fn func() time.Time) *Renderer {
	cp := *r
	if fn != nil {
		cp.now = fn
	}
	return &cp
}

func (r *Renderer) tier() layoutTier {
	if r.width == 0 || r.width >= wideBreakpoint {
		return tierWide
	}
	if r.width >= mediumBreakpoint {
		return tierMedium
	}
	return tierNarrow
}

func detectWidth(w io.Writer) int {
	if f, ok := w.(interface{ Fd() uintptr }); ok {
		fd := f.Fd()
		if term.IsTerminal(fd) {
			if cols, _, err := term.GetSize(fd); err == nil && cols > 0 {
				return cols
			}
		}
	}
	if raw := strings.TrimSpace(os.Getenv("COLUMNS")); raw != "" {
		if cols, err := strconv.Atoi(raw); err == nil && cols > 0 {
			return cols
		}
	}
	return 0
}

// writeLine outputs s downsampled to the renderer's color profile (or stripped completely for NoTTY).
func (r *Renderer) writeLine(s string) {
	if !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	if r.profile == colorprofile.NoTTY || r.profile == colorprofile.Ascii {
		_, _ = io.WriteString(r.out, ansi.Strip(s))
		return
	}
	cw := &colorprofile.Writer{
		Forward: r.out,
		Profile: r.profile,
	}
	_, _ = cw.WriteString(s)
}

func (r *Renderer) shortenPath(p string) string {
	if p == "" {
		return "—"
	}
	if r.homeDir != "" {
		cleanHome := filepath.Clean(r.homeDir)
		cleanPath := filepath.Clean(p)
		if cleanPath == cleanHome {
			return "~"
		}
		if strings.HasPrefix(cleanPath, cleanHome+string(filepath.Separator)) {
			return "~" + strings.TrimPrefix(cleanPath, cleanHome)
		}
	}
	return p
}

func (r *Renderer) wrapSummaryParts(parts []string) string {
	sep := styleMuted.Render(" · ")
	joined := strings.Join(parts, sep)
	if r.width <= 0 || ansi.StringWidth(joined) <= r.width {
		return joined
	}
	var lines []string
	cur := ""
	for _, p := range parts {
		if cur == "" {
			cur = p
			continue
		}
		candidate := cur + sep + p
		if ansi.StringWidth(candidate) > r.width {
			lines = append(lines, r.fitLine(cur))
			cur = p
		} else {
			cur = candidate
		}
	}
	if cur != "" {
		lines = append(lines, r.fitLine(cur))
	}
	return strings.Join(lines, "\n")
}

func (r *Renderer) formatSummaryStrip(left, right string) string {
	sep := styleMuted.Render("  │  ")
	combined := left + sep + right
	if r.width > 0 && (r.tier() == tierNarrow || ansi.StringWidth(combined) > r.width) {
		return r.fitLine(left) + "\n" + r.fitLine(right)
	}
	return combined
}

func (r *Renderer) fitLine(s string) string {
	if r.width <= 0 || ansi.StringWidth(s) <= r.width {
		return s
	}
	return ansi.Truncate(s, r.width, "…")
}

func (r *Renderer) renderCardHeader(left, right string) string {
	maxW := r.width
	if maxW <= 0 {
		maxW = 72
	}
	if right == "" {
		return ansi.Truncate(left, maxW, "…")
	}
	rightW := ansi.StringWidth(right)
	leftBudget := maxW - rightW - 2
	if leftBudget < 10 {
		return ansi.Truncate(left+"  "+right, maxW, "…")
	}
	if ansi.StringWidth(left) > leftBudget {
		left = ansi.Truncate(left, leftBudget, "…")
	}
	gap := maxW - ansi.StringWidth(left) - rightW
	if gap < 2 {
		gap = 2
	}
	return left + strings.Repeat(" ", gap) + right
}

func renderHeader(command string, dryRun bool) string {
	title := styleBrand.Render("espionage") + " " + styleCmd.Render(command)
	if dryRun {
		title += "  " + styleDryRunPill.Render("DRY RUN")
	}
	return title
}

func renderTargetID(id string) string {
	switch {
	case strings.HasPrefix(id, "host/"):
		return styleHost.Render("host/") + styleBold.Render(strings.TrimPrefix(id, "host/"))
	case strings.HasPrefix(id, "sbx/"):
		return styleInfo.Render("sbx/") + styleBold.Render(strings.TrimPrefix(id, "sbx/"))
	default:
		return styleBold.Render(id)
	}
}

func renderKind(kind model.TargetKind) string {
	switch kind {
	case model.KindHost:
		return styleHost.Render(string(kind))
	case model.KindSbx:
		return styleInfo.Render(string(kind))
	default:
		return styleMuted.Render(string(kind))
	}
}

func renderStatusIcon(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "synced", "active", "exists", "running":
		return styleAdded.Render("●")
	case "clean":
		return styleInfo.Render("✓")
	case "unchanged":
		return styleMuted.Render("·")
	case "empty":
		return styleMuted.Render("○")
	case "missing":
		return styleModified.Render("▲")
	case "stopped":
		return styleModified.Render("○")
	case "ready_for_review":
		return styleSectionHeading.Render("◆")
	case "pruned":
		return styleMuted.Render("✕")
	case "error":
		return styleRemoved.Render("✖")
	default:
		return styleMuted.Render("·")
	}
}

func renderStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "synced":
		return styleAdded.Render("● synced")
	case "active":
		return styleAdded.Render("● active")
	case "exists":
		return styleAdded.Render("● exists")
	case "running":
		return styleAdded.Render("● running")
	case "clean":
		return styleInfo.Render("✓ clean")
	case "unchanged":
		return styleMuted.Render("· unchanged")
	case "empty":
		return styleMuted.Render("○ empty")
	case "missing":
		return styleModified.Render("▲ missing")
	case "stopped":
		return styleModified.Render("○ stopped")
	case "ready_for_review":
		return styleSectionHeading.Render("◆ ready_for_review")
	case "pruned":
		return styleMuted.Render("✕ pruned")
	case "error":
		return styleRemoved.Render("✖ error")
	default:
		return styleMuted.Render("· " + status)
	}
}

func renderConfigured(cfg string) string {
	switch strings.ToLower(strings.TrimSpace(cfg)) {
	case "yes":
		return styleAdded.Render("✓ yes")
	case "disabled":
		return styleModified.Render("○ disabled")
	case "no":
		return styleMuted.Render("· no")
	default:
		return styleMuted.Render(cfg)
	}
}

func renderDeltaBadges(changes *model.SkillChanges, changed bool) string {
	if changes != nil && !changes.Empty() {
		parts := make([]string, 0, 3)
		if n := len(changes.Added); n > 0 {
			parts = append(parts, styleAdded.Render(fmt.Sprintf("+%d", n)))
		}
		if n := len(changes.Modified); n > 0 {
			parts = append(parts, styleModified.Render(fmt.Sprintf("~%d", n)))
		}
		if n := len(changes.Removed); n > 0 {
			parts = append(parts, styleRemoved.Render(fmt.Sprintf("-%d", n)))
		}
		return strings.Join(parts, " ")
	}
	if changed {
		return styleModifiedText.Render("~files")
	}
	return styleMuted.Render("—")
}

func (r *Renderer) renderFittedTable(headers []string, rows [][]string, rightAlignCols map[int]bool, flexCol int) string {
	build := func(data [][]string, maxW int) string {
		t := table.New().
			Border(lipgloss.RoundedBorder()).
			BorderStyle(styleBorder).
			BorderRow(false).
			BorderColumn(false).
			Headers(headers...).
			Rows(data...).
			StyleFunc(func(row, col int) lipgloss.Style {
				if row == table.HeaderRow {
					s := styleHeaderCell
					if rightAlignCols[col] {
						s = s.Align(lipgloss.Right)
					}
					return s
				}
				s := styleCell
				if rightAlignCols[col] {
					s = s.Align(lipgloss.Right)
				}
				return s
			})
		if maxW > 0 {
			t = t.Width(maxW).Wrap(false)
		}
		return t.Render()
	}

	rendered := build(rows, 0)
	if r.width <= 0 {
		return rendered
	}
	if maxVisibleLineWidth(rendered) <= r.width {
		return rendered
	}

	// First try trimming only the designated flexible column so key columns stay crisp.
	if flexCol >= 0 && flexCol < len(headers) {
		overflow := maxVisibleLineWidth(rendered) - r.width
		maxFlexW := ansi.StringWidth(headers[flexCol])
		for _, row := range rows {
			if w := ansi.StringWidth(row[flexCol]); w > maxFlexW {
				maxFlexW = w
			}
		}
		minFlexW := ansi.StringWidth(headers[flexCol])
		if minFlexW < 10 {
			minFlexW = 10
		}
		targetFlexW := maxFlexW - overflow
		if targetFlexW < minFlexW {
			targetFlexW = minFlexW
		}
		if targetFlexW < maxFlexW {
			trimmed := make([][]string, len(rows))
			for i, row := range rows {
				cp := make([]string, len(row))
				copy(cp, row)
				if ansi.StringWidth(cp[flexCol]) > targetFlexW {
					cp[flexCol] = ansi.Truncate(cp[flexCol], targetFlexW, "…")
				}
				trimmed[i] = cp
			}
			rendered = build(trimmed, 0)
			if maxVisibleLineWidth(rendered) <= r.width {
				return rendered
			}
			rows = trimmed
		}
	}

	return build(rows, r.width)
}

func maxVisibleLineWidth(s string) int {
	maxW := 0
	for _, line := range strings.Split(s, "\n") {
		if w := ansi.StringWidth(line); w > maxW {
			maxW = w
		}
	}
	return maxW
}

func formatRelativeTime(t, now time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := now.Sub(t)
	if d < 0 || d >= 30*24*time.Hour {
		return t.UTC().Format("2006-01-02")
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func shortenReason(reason string) string {
	fields := strings.Fields(reason)
	changed := false
	for i, f := range fields {
		if isFullHexSHA(f) {
			fields[i] = f[:7]
			changed = true
		}
	}
	if !changed {
		return reason
	}
	return strings.Join(fields, " ")
}

func isFullHexSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
