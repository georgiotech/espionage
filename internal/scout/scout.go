package scout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"espionage/internal/config"
	"espionage/internal/exclude"
	"espionage/internal/model"
	"espionage/internal/tree"
)

// Finding represents a single discovered skill target on the host or inside an sbx sandbox.
type Finding struct {
	Kind       model.TargetKind `json:"kind"`
	Name       string           `json:"name"`
	Sandbox    string           `json:"sandbox,omitempty"`
	Profile    string           `json:"profile,omitempty"`
	Agent      string           `json:"agent,omitempty"`
	Path       string           `json:"path"`
	SkillCount int              `json:"skill_count"`
	Skills     []string         `json:"skills,omitempty"`
	Configured string           `json:"configured"` // "yes", "disabled", or "no"
	Status     string           `json:"status"`     // "exists", "missing", "running", "stopped", "error"
	Note       string           `json:"note,omitempty"`
}

// HostPreset defines a well-known global host agent skills directory to probe.
type HostPreset struct {
	Name  string
	Agent string
	Path  string
}

// DefaultHostPresets returns known global skill locations for popular host agents.
func DefaultHostPresets() []HostPreset {
	return []HostPreset{
		{Name: "agy-global", Agent: "agy", Path: "~/.gemini/config/skills"},
		{Name: "agy-antigravity-global", Agent: "agy", Path: "~/.gemini/antigravity/skills"},
		{Name: "agents-global", Agent: "agents", Path: "~/.agents/skills"},
		{Name: "claude-global", Agent: "claude", Path: "~/.claude/skills"},
		{Name: "codex-global", Agent: "codex", Path: "~/.codex/skills"},
		{Name: "hermes-global", Agent: "hermes", Path: "~/.hermes/skills"},
	}
}

// SandboxInfo represents a sandbox discovered via `sbx ls --json`.
type SandboxInfo struct {
	Name   string
	Agent  string
	Status string
}

// RemoteSkillDir represents a Hermes skills directory found inside an sbx sandbox.
type RemoteSkillDir struct {
	Profile string
	Path    string
	Skills  []string
}

// SbxRunner abstracts `sbx ls` and in-sandbox skill probing for testability.
type SbxRunner interface {
	ListSandboxes(ctx context.Context, binary string) ([]SandboxInfo, error)
	ProbeHermesSkills(ctx context.Context, binary, sandbox string) ([]RemoteSkillDir, error)
}

// ExecSbxRunner runs the real host `sbx` binary via os/exec.
type ExecSbxRunner struct{}

// ListSandboxes executes `sbx ls --json` and parses the sandbox list.
func (ExecSbxRunner) ListSandboxes(ctx context.Context, binary string) ([]SandboxInfo, error) {
	cmd := exec.CommandContext(ctx, binary, "ls", "--json")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("%s ls --json failed: %w (%s)", binary, err, strings.TrimSpace(stderr.String()))
	}
	return ParseSbxListJSON(stdout.Bytes())
}

// ProbeHermesSkills inspects standard Hermes skill directories inside a running sandbox
// in a single POSIX sh invocation.
func (ExecSbxRunner) ProbeHermesSkills(ctx context.Context, binary, sandbox string) ([]RemoteSkillDir, error) {
	// Emits one tab-separated line per existing Hermes skills directory:
	// DIR\t<profile>\t<path>\t<comma-separated skill names>
	const probeScript = `
probe_dir() {
  prof="$1"
  dir="$2"
  [ -d "$dir" ] || return 0
  skills=""
  for entry in "$dir"/*; do
    [ -d "$entry" ] || continue
    base=$(basename "$entry")
    case "$base" in
      .git|__pycache__|node_modules) continue ;;
    esac
    if [ -f "$entry/SKILL.md" ] || [ -f "$entry/skill.md" ]; then
      if [ -n "$skills" ]; then skills="$skills,$base"; else skills="$base"; fi
    fi
  done
  if [ -z "$skills" ]; then
    for entry in "$dir"/*; do
      [ -d "$entry" ] || continue
      base=$(basename "$entry")
      case "$base" in
        .git|__pycache__|node_modules) continue ;;
      esac
      if [ -n "$skills" ]; then skills="$skills,$base"; else skills="$base"; fi
    done
  fi
  printf 'DIR\t%s\t%s\t%s\n' "$prof" "$dir/" "$skills"
}

probe_dir "default" "/home/agent/.hermes/skills"
if [ -d "/home/agent/.hermes/profiles" ]; then
  for pdir in /home/agent/.hermes/profiles/*; do
    [ -d "$pdir/skills" ] || continue
    pname=$(basename "$pdir")
    probe_dir "$pname" "$pdir/skills"
  done
fi
`
	cmd := exec.CommandContext(ctx, binary, "exec", sandbox, "sh", "-c", probeScript)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("probe sandbox %q: %w (%s)", sandbox, err, strings.TrimSpace(stderr.String()))
	}

	return ParseProbeOutput(stdout.String()), nil
}

// ParseProbeOutput parses tab-separated probe lines emitted by ProbeHermesSkills.
func ParseProbeOutput(out string) []RemoteSkillDir {
	var dirs []RemoteSkillDir
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "DIR\t") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		var skills []string
		if len(parts) >= 4 && strings.TrimSpace(parts[3]) != "" {
			for _, s := range strings.Split(parts[3], ",") {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					skills = append(skills, trimmed)
				}
			}
			sort.Strings(skills)
		}
		dirs = append(dirs, RemoteSkillDir{
			Profile: parts[1],
			Path:    parts[2],
			Skills:  skills,
		})
	}
	return dirs
}

// ParseSbxListJSON flexibly parses `sbx ls --json` output (array, wrapped object, or NDJSON).
func ParseSbxListJSON(data []byte) ([]SandboxInfo, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}

	var rawItems []map[string]any

	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			return nil, fmt.Errorf("parse sbx ls json array: %w", err)
		}
	case '{':
		// Could be either a wrapper object ({"sandboxes":[...]} / {"vms":[...]}) or NDJSON lines.
		var wrapper map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &wrapper); err == nil {
			extracted := false
			for _, key := range []string{"sandboxes", "vms", "items", "data", "results"} {
				if rawArr, ok := wrapper[key]; ok {
					if err := json.Unmarshal(rawArr, &rawItems); err != nil {
						return nil, fmt.Errorf("parse sbx ls %q field: %w", key, err)
					}
					extracted = true
					break
				}
			}
			if !extracted {
				// Single sandbox object.
				var single map[string]any
				if err := json.Unmarshal(trimmed, &single); err == nil {
					if firstString(single, "name", "id") != "" {
						rawItems = []map[string]any{single}
						extracted = true
					}
				}
			}
			if !extracted {
				return nil, fmt.Errorf("unexpected sbx ls json object structure")
			}
		} else {
			// Fallback: NDJSON (one JSON object per line).
			for _, line := range bytes.Split(trimmed, []byte("\n")) {
				line = bytes.TrimSpace(line)
				if len(line) == 0 {
					continue
				}
				var item map[string]any
				if err := json.Unmarshal(line, &item); err != nil {
					return nil, fmt.Errorf("parse sbx ls ndjson line: %w", err)
				}
				rawItems = append(rawItems, item)
			}
		}
	default:
		return nil, fmt.Errorf("unexpected sbx ls json output: %q", string(trimmed))
	}

	result := make([]SandboxInfo, 0, len(rawItems))
	for _, item := range rawItems {
		name := firstString(item, "name", "id", "sandbox")
		if name == "" {
			continue
		}
		status := firstString(item, "status", "state", "phase")
		if status == "" {
			status = "unknown"
		}
		agent := firstString(item, "agent", "kit", "template", "type")
		result = append(result, SandboxInfo{
			Name:   name,
			Agent:  agent,
			Status: strings.ToLower(status),
		})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return result, nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, want := range keys {
		for k, v := range m {
			if strings.EqualFold(k, want) {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
	}
	return ""
}

// Options controls what `espionage scout` scans.
type Options struct {
	IncludeHost bool
	IncludeSbx  bool
	IncludeAll  bool // include missing known host presets even when not configured
	SbxBinary   string
	HostPresets []HostPreset
	Runner      SbxRunner
}

// Run discovers candidate host and sbx skill targets and checks whether each is configured in cfg.
func Run(ctx context.Context, cfg config.Config, opts Options) ([]Finding, []string, error) {
	matcher := exclude.New(cfg.Exclude)
	var findings []Finding
	var warnings []string

	if opts.IncludeHost {
		hostFindings, err := scoutHost(cfg, opts, matcher)
		if err != nil {
			return nil, warnings, err
		}
		findings = append(findings, hostFindings...)
	}

	if opts.IncludeSbx {
		sbxBin := strings.TrimSpace(opts.SbxBinary)
		if sbxBin == "" {
			sbxBin = cfg.SbxBinary
		}
		if sbxBin == "" {
			sbxBin = config.DefaultSbxBinary
		}
		runner := opts.Runner
		if runner == nil {
			runner = ExecSbxRunner{}
		}
		sbxFindings, warn := scoutSbx(ctx, cfg, sbxBin, runner)
		if warn != "" {
			warnings = append(warnings, warn)
		}
		findings = append(findings, sbxFindings...)
	}

	return findings, warnings, nil
}

func scoutHost(cfg config.Config, opts Options, matcher *exclude.Matcher) ([]Finding, error) {
	// Map normalized expanded path -> configured status ("yes" or "disabled") and configured name.
	configuredByPath := make(map[string]string)
	configuredName := make(map[string]string)
	for _, ht := range cfg.HostTargets {
		exp, err := config.ExpandPath(ht.Path)
		if err != nil {
			continue
		}
		norm := filepath.Clean(exp)
		status := "yes"
		if ht.Enabled != nil && !*ht.Enabled {
			status = "disabled"
		}
		configuredByPath[norm] = status
		if ht.Name != "" {
			configuredName[norm] = ht.Name
		}
	}

	presets := opts.HostPresets
	if presets == nil {
		presets = DefaultHostPresets()
	}

	seen := make(map[string]bool)
	var findings []Finding

	inspectHostPath := func(name, agent, displayPath, expandedPath string) {
		norm := filepath.Clean(expandedPath)
		if seen[norm] {
			return
		}
		seen[norm] = true

		confStatus := configuredByPath[norm]
		if confStatus == "" {
			confStatus = "no"
		}
		if cn := configuredName[norm]; cn != "" {
			name = cn
		}

		info, err := os.Stat(norm)
		if err != nil {
			if !opts.IncludeAll && confStatus == "no" {
				return
			}
			findings = append(findings, Finding{
				Kind:       model.KindHost,
				Name:       name,
				Agent:      agent,
				Path:       displayPath,
				Configured: confStatus,
				Status:     "missing",
			})
			return
		}
		if !info.IsDir() {
			return
		}

		sum, scanErr := tree.Scan(norm, matcher)
		if scanErr != nil {
			findings = append(findings, Finding{
				Kind:       model.KindHost,
				Name:       name,
				Agent:      agent,
				Path:       displayPath,
				Configured: confStatus,
				Status:     "error",
				Note:       scanErr.Error(),
			})
			return
		}

		findings = append(findings, Finding{
			Kind:       model.KindHost,
			Name:       name,
			Agent:      agent,
			Path:       displayPath,
			SkillCount: len(sum.Skills),
			Skills:     sum.Skills,
			Configured: confStatus,
			Status:     "exists",
		})
	}

	for _, preset := range presets {
		exp, err := config.ExpandPath(preset.Path)
		if err != nil {
			continue
		}
		inspectHostPath(preset.Name, preset.Agent, preset.Path, exp)
	}

	// Also report any extra custom host paths already listed in config.json.
	for _, ht := range cfg.HostTargets {
		exp, err := config.ExpandPath(ht.Path)
		if err != nil {
			continue
		}
		name := ht.Name
		if name == "" {
			name = model.SanitizeSegment(filepath.Base(exp))
		}
		inspectHostPath(name, "custom", ht.Path, exp)
	}

	return findings, nil
}

func scoutSbx(ctx context.Context, cfg config.Config, binary string, runner SbxRunner) ([]Finding, string) {
	// Index configured sbx targets by (sandbox, normalized remote path).
	type sbxKey struct {
		sandbox string
		path    string
	}
	configured := make(map[sbxKey]string)
	configuredBySandbox := make(map[string]string)
	for _, st := range cfg.SbxTargets {
		p := st.Path
		if strings.TrimSpace(p) == "" {
			p = config.DefaultSbxHermesPath
		}
		normPath := normalizeRemotePath(p)
		status := "yes"
		if st.Enabled != nil && !*st.Enabled {
			status = "disabled"
		}
		configured[sbxKey{sandbox: st.Sandbox, path: normPath}] = status
		if configuredBySandbox[st.Sandbox] != "yes" {
			configuredBySandbox[st.Sandbox] = status
		}
	}

	sandboxes, err := runner.ListSandboxes(ctx, binary)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Sprintf("sbx binary %q not found in PATH; skipped sandbox scouting", binary)
		}
		return nil, fmt.Sprintf("sbx scouting unavailable: %v", err)
	}

	var findings []Finding
	for _, sb := range sandboxes {
		if !isSandboxRunning(sb.Status) {
			conf := configuredBySandbox[sb.Name]
			if conf == "" {
				conf = "no"
			}
			findings = append(findings, Finding{
				Kind:       model.KindSbx,
				Name:       sb.Name,
				Sandbox:    sb.Name,
				Agent:      sb.Agent,
				Path:       config.DefaultSbxHermesPath,
				Configured: conf,
				Status:     sb.Status,
				Note:       "sandbox not running; skipped probe",
			})
			continue
		}

		dirs, probeErr := runner.ProbeHermesSkills(ctx, binary, sb.Name)
		if probeErr != nil {
			conf := configuredBySandbox[sb.Name]
			if conf == "" {
				conf = "no"
			}
			findings = append(findings, Finding{
				Kind:       model.KindSbx,
				Name:       sb.Name,
				Sandbox:    sb.Name,
				Agent:      sb.Agent,
				Path:       config.DefaultSbxHermesPath,
				Configured: conf,
				Status:     "error",
				Note:       probeErr.Error(),
			})
			continue
		}

		if len(dirs) == 0 {
			// Running sandbox without Hermes skills directories (e.g. a non-Hermes sandbox).
			// Still report if explicitly configured in config.json.
			if conf := configuredBySandbox[sb.Name]; conf != "" {
				findings = append(findings, Finding{
					Kind:       model.KindSbx,
					Name:       sb.Name,
					Sandbox:    sb.Name,
					Agent:      sb.Agent,
					Path:       config.DefaultSbxHermesPath,
					Configured: conf,
					Status:     "running",
					Note:       "no Hermes skills directory found",
				})
			}
			continue
		}

		for _, dir := range dirs {
			norm := normalizeRemotePath(dir.Path)
			conf := configured[sbxKey{sandbox: sb.Name, path: norm}]
			if conf == "" {
				conf = "no"
			}
			findings = append(findings, Finding{
				Kind:       model.KindSbx,
				Name:       fmt.Sprintf("%s/%s", sb.Name, dir.Profile),
				Sandbox:    sb.Name,
				Profile:    dir.Profile,
				Agent:      sb.Agent,
				Path:       dir.Path,
				SkillCount: len(dir.Skills),
				Skills:     dir.Skills,
				Configured: conf,
				Status:     "running",
			})
		}
	}

	return findings, ""
}

func isSandboxRunning(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s == "running" || s == "up" || s == "started" || s == "active"
}

func normalizeRemotePath(p string) string {
	clean := path.Clean(strings.TrimSpace(p))
	return strings.TrimSuffix(clean, "/")
}
