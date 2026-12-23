package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"espionage/internal/model"
)

const (
	// DefaultSbxHermesPath is the default skills path inside a Hermes sbx sandbox.
	DefaultSbxHermesPath = "/home/agent/.hermes/skills/"
	// DefaultInterval is the default polling interval for daemon mode.
	DefaultInterval = "5m"
	// DefaultSbxBinary is the default sbx CLI binary name.
	DefaultSbxBinary = "sbx"
	// DefaultGitBranchPrefix is the default branch prefix for the git worktree sink.
	DefaultGitBranchPrefix = "espionage"
	// DefaultGitCommitMode is the default commit strategy for the git worktree sink.
	DefaultGitCommitMode = "commit"
	// DefaultGitGracePeriod is the default disappearance grace period for ephemeral sbx targets.
	DefaultGitGracePeriod = "2h"
	// DefaultGitWorktreesBaseDir is the default root directory for git sink worktrees.
	DefaultGitWorktreesBaseDir = "~/.local/share/espionage/worktrees"
)

// DefaultExclude lists patterns excluded from scraped skill trees by default.
var DefaultExclude = []string{
	".git",
	"__pycache__",
	".DS_Store",
	"*.pyc",
	"node_modules",
}

// HostTargetConfig defines a local filesystem path on the host to scrape skills from.
type HostTargetConfig struct {
	Name    string `json:"name,omitempty"`
	Path    string `json:"path"`
	Enabled *bool  `json:"enabled,omitempty"`
}

// SbxTargetConfig defines a specific sbx sandbox and an in-sandbox skills path to scrape.
type SbxTargetConfig struct {
	Name    string `json:"name,omitempty"`
	Sandbox string `json:"sandbox"`
	Profile string `json:"profile,omitempty"`
	Path    string `json:"path,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
}

// GitSinkConfig configures the git worktree sink when Config.Sink == "git".
type GitSinkConfig struct {
	BaseBranch           string `json:"base_branch,omitempty"`
	WorktreesDir         string `json:"worktrees_dir,omitempty"`
	BranchPrefix         string `json:"branch_prefix,omitempty"`
	CommitMode           string `json:"commit_mode,omitempty"`
	LazyWorktrees        *bool  `json:"lazy_worktrees,omitempty"`
	GracePeriod          string `json:"grace_period,omitempty"`
	FinalizeSquash       *bool  `json:"finalize_squash,omitempty"`
	FinalizeKeepWorktree *bool  `json:"finalize_keep_worktree,omitempty"`
}

// LazyWorktreesEnabled reports whether worktrees should be created lazily (default true).
func (g GitSinkConfig) LazyWorktreesEnabled() bool {
	if g.LazyWorktrees == nil {
		return true
	}
	return *g.LazyWorktrees
}

// FinalizeSquashEnabled reports whether finalization squashes WIP commits into one review commit (default true).
func (g GitSinkConfig) FinalizeSquashEnabled() bool {
	if g.FinalizeSquash == nil {
		return true
	}
	return *g.FinalizeSquash
}

// FinalizeKeepWorktreeEnabled reports whether finalized worktrees stay checked out on disk (default false).
func (g GitSinkConfig) FinalizeKeepWorktreeEnabled() bool {
	if g.FinalizeKeepWorktree == nil {
		return false
	}
	return *g.FinalizeKeepWorktree
}

// ParsedGracePeriod parses and validates git.grace_period (default 2h).
func (g GitSinkConfig) ParsedGracePeriod() (time.Duration, error) {
	raw := strings.TrimSpace(g.GracePeriod)
	if raw == "" {
		raw = DefaultGitGracePeriod
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid git.grace_period %q: %w", g.GracePeriod, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("git.grace_period must be non-negative, got %s", d)
	}
	return d, nil
}

// Config is the top-level espionage configuration.
type Config struct {
	Sink        model.SinkKind     `json:"sink,omitempty"`
	OutputDir   string             `json:"output_dir"`
	StateFile   string             `json:"state_file,omitempty"`
	Interval    string             `json:"interval"`
	SbxBinary   string             `json:"sbx_binary,omitempty"`
	Git         GitSinkConfig      `json:"git,omitempty"`
	Exclude     []string           `json:"exclude,omitempty"`
	HostTargets []HostTargetConfig `json:"host_targets"`
	SbxTargets  []SbxTargetConfig  `json:"sbx_targets"`
}

// DefaultHostTargets returns the pre-populated global agy skill locations on the host.
func DefaultHostTargets() []HostTargetConfig {
	return []HostTargetConfig{
		{
			Name: "agy-global",
			Path: "~/.gemini/config/skills",
		},
		{
			Name: "agy-antigravity-global",
			Path: "~/.gemini/antigravity/skills",
		},
	}
}

func boolPtr(v bool) *bool { return &v }

// DefaultConfig returns a ready-to-run configuration pre-populated with global agy host paths.
func DefaultConfig() Config {
	excludeCopy := make([]string, len(DefaultExclude))
	copy(excludeCopy, DefaultExclude)
	return Config{
		Sink:      model.SinkDir,
		OutputDir: "~/.local/share/espionage/skills",
		Interval:  DefaultInterval,
		SbxBinary: DefaultSbxBinary,
		Git: GitSinkConfig{
			BranchPrefix:         DefaultGitBranchPrefix,
			CommitMode:           DefaultGitCommitMode,
			LazyWorktrees:        boolPtr(true),
			GracePeriod:          DefaultGitGracePeriod,
			FinalizeSquash:       boolPtr(true),
			FinalizeKeepWorktree: boolPtr(false),
		},
		Exclude:     excludeCopy,
		HostTargets: DefaultHostTargets(),
		SbxTargets:  []SbxTargetConfig{},
	}
}

// StarterConfig returns a starter configuration for `espionage init`, including a disabled sbx Hermes example.
func StarterConfig() Config {
	cfg := DefaultConfig()
	disabled := false
	cfg.SbxTargets = []SbxTargetConfig{
		{
			Name:    "hermes-example",
			Sandbox: "my-hermes-sandbox",
			Profile: "default",
			Path:    DefaultSbxHermesPath,
			Enabled: &disabled,
		},
	}
	return cfg
}

// DefaultConfigPath returns the default configuration file path (~/.config/espionage/config.json).
func DefaultConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "espionage", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "espionage", "config.json"), nil
}

// Load reads configuration from path. When path is empty, it checks DefaultConfigPath()
// and falls back to DefaultConfig() if no config file exists yet.
// The boolean return value reports whether a config file was loaded from disk.
func Load(path string) (Config, bool, error) {
	explicit := strings.TrimSpace(path) != ""
	if !explicit {
		defaultPath, err := DefaultConfigPath()
		if err != nil {
			return Config{}, false, err
		}
		path = defaultPath
	} else {
		expanded, err := ExpandPath(path)
		if err != nil {
			return Config{}, false, err
		}
		path = expanded
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if !explicit && errors.Is(err, os.ErrNotExist) {
			return DefaultConfig(), false, nil
		}
		return Config{}, false, fmt.Errorf("read config %q: %w", path, err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, false, fmt.Errorf("parse config %q: %w", path, err)
	}

	cfg.applyDefaults()
	return cfg, true, nil
}

// WriteFile writes cfg as formatted JSON to path.
func WriteFile(path string, cfg Config) error {
	expanded, err := ExpandPath(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(expanded), 0o755); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(expanded, data, 0o644); err != nil {
		return fmt.Errorf("write config %q: %w", expanded, err)
	}
	return nil
}

func (c *Config) applyDefaults() {
	if strings.TrimSpace(string(c.Sink)) == "" {
		c.Sink = model.SinkDir
	}
	if strings.TrimSpace(c.OutputDir) == "" {
		c.OutputDir = "~/.local/share/espionage/skills"
	}
	if strings.TrimSpace(c.Interval) == "" {
		c.Interval = DefaultInterval
	}
	if strings.TrimSpace(c.SbxBinary) == "" {
		c.SbxBinary = DefaultSbxBinary
	}
	if strings.TrimSpace(c.Git.BranchPrefix) == "" {
		c.Git.BranchPrefix = DefaultGitBranchPrefix
	}
	if strings.TrimSpace(c.Git.CommitMode) == "" {
		c.Git.CommitMode = DefaultGitCommitMode
	}
	if strings.TrimSpace(c.Git.GracePeriod) == "" {
		c.Git.GracePeriod = DefaultGitGracePeriod
	}
	if c.Exclude == nil {
		c.Exclude = append([]string(nil), DefaultExclude...)
	}
	if c.HostTargets == nil {
		c.HostTargets = DefaultHostTargets()
	}
	if c.SbxTargets == nil {
		c.SbxTargets = []SbxTargetConfig{}
	}
}

// ResolvedSinkKind validates and returns the configured sink kind ("dir" or "git").
func (c Config) ResolvedSinkKind() (model.SinkKind, error) {
	k := model.SinkKind(strings.ToLower(strings.TrimSpace(string(c.Sink))))
	if k == "" {
		return model.SinkDir, nil
	}
	switch k {
	case model.SinkDir, model.SinkGit:
		return k, nil
	default:
		return "", fmt.Errorf("unsupported sink %q (expected %q or %q)", c.Sink, model.SinkDir, model.SinkGit)
	}
}

// ValidateGitSink validates git sink options when Sink == "git".
func (c Config) ValidateGitSink() error {
	mode := strings.ToLower(strings.TrimSpace(c.Git.CommitMode))
	if mode == "" {
		mode = DefaultGitCommitMode
	}
	if mode != "commit" && mode != "amend" {
		return fmt.Errorf("unsupported git.commit_mode %q (expected \"commit\" or \"amend\")", c.Git.CommitMode)
	}
	if _, err := c.Git.ParsedGracePeriod(); err != nil {
		return err
	}
	return nil
}

// ExpandPath resolves a leading ~ or ~/ against the current user's home directory.
func ExpandPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory for %q: %w", p, err)
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return filepath.Clean(p), nil
}

// ResolvedOutputDir returns the expanded absolute-or-cleaned output directory.
func (c Config) ResolvedOutputDir() (string, error) {
	return ExpandPath(c.OutputDir)
}

// ResolvedStateFile returns the expanded state.json path (defaulting to <output_dir>/state.json).
func (c Config) ResolvedStateFile() (string, error) {
	if strings.TrimSpace(c.StateFile) != "" {
		return ExpandPath(c.StateFile)
	}
	outDir, err := c.ResolvedOutputDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(outDir, "state.json"), nil
}

// ParsedInterval parses and validates the daemon polling interval.
func (c Config) ParsedInterval() (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(c.Interval))
	if err != nil {
		return 0, fmt.Errorf("invalid interval %q: %w", c.Interval, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("interval must be positive, got %s", d)
	}
	return d, nil
}

// ResolvedTargets returns all enabled host and sbx targets normalized into TargetSpecs.
func (c Config) ResolvedTargets() ([]model.TargetSpec, error) {
	var specs []model.TargetSpec
	usedIDs := make(map[string]int)

	for i, ht := range c.HostTargets {
		if ht.Enabled != nil && !*ht.Enabled {
			continue
		}
		rawPath := strings.TrimSpace(ht.Path)
		if rawPath == "" {
			return nil, fmt.Errorf("host_targets[%d]: path is required", i)
		}
		expanded, err := ExpandPath(rawPath)
		if err != nil {
			return nil, fmt.Errorf("host_targets[%d]: %w", i, err)
		}
		name := strings.TrimSpace(ht.Name)
		if name == "" {
			name = deriveHostTargetName(rawPath)
		}
		safeName := model.SanitizeSegment(name)
		id := uniqueID(usedIDs, fmt.Sprintf("host/%s", safeName))

		specs = append(specs, model.TargetSpec{
			ID:      id,
			Kind:    model.KindHost,
			Name:    safeName,
			Path:    expanded,
			RawPath: rawPath,
		})
	}

	for i, st := range c.SbxTargets {
		if st.Enabled != nil && !*st.Enabled {
			continue
		}
		sandbox := strings.TrimSpace(st.Sandbox)
		if sandbox == "" {
			return nil, fmt.Errorf("sbx_targets[%d]: sandbox is required", i)
		}
		inSandboxPath := strings.TrimSpace(st.Path)
		if inSandboxPath == "" {
			inSandboxPath = DefaultSbxHermesPath
		}
		profile := strings.TrimSpace(st.Profile)
		if profile == "" {
			profile = "default"
		}
		name := strings.TrimSpace(st.Name)
		if name == "" {
			name = fmt.Sprintf("%s-%s", sandbox, profile)
		}

		safeSandbox := model.SanitizeSegment(sandbox)
		safeProfile := model.SanitizeSegment(profile)
		safeName := model.SanitizeSegment(name)
		id := uniqueID(usedIDs, fmt.Sprintf("sbx/%s/%s", safeSandbox, safeProfile))

		specs = append(specs, model.TargetSpec{
			ID:      id,
			Kind:    model.KindSbx,
			Name:    safeName,
			Sandbox: sandbox,
			Profile: safeProfile,
			Path:    inSandboxPath,
			RawPath: inSandboxPath,
		})
	}

	return specs, nil
}

// ParseSbxFlag parses a CLI --sbx value of the form "<sandbox>" or "<sandbox>:<path>".
func ParseSbxFlag(spec string) (SbxTargetConfig, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return SbxTargetConfig{}, errors.New("sbx target cannot be empty")
	}

	sandbox := spec
	inPath := DefaultSbxHermesPath
	if idx := strings.IndexByte(spec, ':'); idx >= 0 {
		sandbox = strings.TrimSpace(spec[:idx])
		inPath = strings.TrimSpace(spec[idx+1:])
		if inPath == "" {
			inPath = DefaultSbxHermesPath
		}
	}
	if sandbox == "" {
		return SbxTargetConfig{}, fmt.Errorf("invalid sbx target %q: sandbox name is required", spec)
	}
	return SbxTargetConfig{
		Sandbox: sandbox,
		Profile: "default",
		Path:    inPath,
	}, nil
}

func deriveHostTargetName(rawPath string) string {
	clean := filepath.ToSlash(strings.TrimSpace(rawPath))
	clean = strings.TrimPrefix(clean, "~/")
	clean = strings.Trim(clean, "/")
	if clean == "" {
		return "host-root"
	}
	parts := strings.Split(clean, "/")
	if len(parts) >= 2 {
		return model.SanitizeSegment(parts[len(parts)-2] + "-" + parts[len(parts)-1])
	}
	return model.SanitizeSegment(parts[len(parts)-1])
}

func uniqueID(used map[string]int, base string) string {
	count := used[base]
	used[base] = count + 1
	if count == 0 {
		return base
	}
	return fmt.Sprintf("%s-%d", base, count+1)
}
