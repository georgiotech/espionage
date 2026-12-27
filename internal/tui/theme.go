package tui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"espionage/internal/model"
)

// ColorMode controls whether ANSI colors and styling are emitted.
type ColorMode string

const (
	ColorAuto   ColorMode = "auto"
	ColorAlways ColorMode = "always"
	ColorNever  ColorMode = "never"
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

// Renderer writes styled CLI views to an io.Writer using the resolved color profile.
type Renderer struct {
	out     io.Writer
	profile colorprofile.Profile
	homeDir string
}

// New creates a Renderer for w respecting mode and standard terminal env vars (NO_COLOR, CLICOLOR_FORCE, etc.).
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
	}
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

func renderHeader(command string, dryRun bool) string {
	title := styleBrand.Render("espionage") + " " + styleCmd.Render(command)
	if dryRun {
		title += "  " + styleDryRunPill.Render("DRY RUN")
	}
	return title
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

func newStyledTable(headers []string, rows [][]string, rightAlignCols map[int]bool) string {
	t := table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(styleBorder).
		BorderRow(false).
		BorderColumn(true).
		Headers(headers...).
		Rows(rows...).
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
	return t.Render()
}
