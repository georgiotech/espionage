package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"espionage/internal/config"
	"espionage/internal/engine"
	"espionage/internal/exclude"
	"espionage/internal/model"
	"espionage/internal/scout"
	"espionage/internal/sink"
	"espionage/internal/source"
	"espionage/internal/state"
)

// Version is the CLI version string (override at build time via -ldflags).
var Version = "0.1.0-dev"

type stringListFlag []string

func (s *stringListFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringListFlag) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("value cannot be empty")
	}
	*s = append(*s, v)
	return nil
}

type commonOptions struct {
	configPath   string
	sinkKind     string
	outDir       string
	stateFile    string
	sbxBinary    string
	worktreesDir string
	baseBranch   string
	branchPrefix string
	commitMode   string
	hostPaths    stringListFlag
	sbxSpecs     stringListFlag
	only         string
	dryRun       bool
	verbose      bool
	jsonOut      bool
}

func bindCommonFlags(fs *flag.FlagSet, opts *commonOptions, includeJSON bool) {
	fs.StringVar(&opts.configPath, "config", "", "Path to JSON config file (default: ~/.config/espionage/config.json)")
	fs.StringVar(&opts.sinkKind, "sink", "", "Sink type: dir or git (overrides config)")
	fs.StringVar(&opts.outDir, "out", "", "Output directory (for git sink, a path inside an existing git repo)")
	fs.StringVar(&opts.stateFile, "state", "", "Path to state.json (default: <out>/state.json for dir sink, <worktrees-dir>/state.json for git sink)")
	fs.StringVar(&opts.sbxBinary, "sbx-binary", "", "sbx CLI binary name or path (default: sbx)")
	fs.StringVar(&opts.worktreesDir, "worktrees-dir", "", "Directory for git sink worktrees (default: ~/.local/share/espionage/worktrees/<repo>)")
	fs.StringVar(&opts.baseBranch, "base-branch", "", "Base branch/ref for new git sink worktree branches (default: repo HEAD)")
	fs.StringVar(&opts.branchPrefix, "branch-prefix", "", "Branch prefix for git sink (default: espionage)")
	fs.StringVar(&opts.commitMode, "commit-mode", "", "Git sink commit mode: commit or amend (default: commit)")
	fs.Var(&opts.hostPaths, "host-path", "Additional host path to scrape (repeatable)")
	fs.Var(&opts.sbxSpecs, "sbx", "Additional sbx target as <sandbox> or <sandbox>:<path> (repeatable; default path: /home/agent/.hermes/skills/)")
	fs.StringVar(&opts.only, "only", "", "Comma-separated filter matching target kind (host|sbx), id, name, or sandbox")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "Scrape and diff without writing output files or state.json")
	fs.BoolVar(&opts.verbose, "verbose", false, "Enable debug logging")
	if includeJSON {
		fs.BoolVar(&opts.jsonOut, "json", false, "Emit JSON output")
	}
}

// Run dispatches CLI subcommands and returns a process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printRootUsage(stderr)
		return 2
	}

	switch args[0] {
	case "sync":
		return runSync(ctx, args[1:], stdout, stderr)
	case "daemon":
		return runDaemon(ctx, args[1:], stdout, stderr)
	case "status":
		return runStatus(ctx, args[1:], stdout, stderr)
	case "scout":
		return runScout(ctx, args[1:], stdout, stderr)
	case "prune":
		return runPrune(ctx, args[1:], stdout, stderr)
	case "init":
		return runInit(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		_, _ = fmt.Fprintf(stdout, "espionage %s\n", Version)
		return 0
	case "help", "-h", "--help":
		printRootUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "unknown subcommand %q\n\n", args[0])
		printRootUsage(stderr)
		return 2
	}
}

func printRootUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `espionage — scrape agent skills from host paths and sbx sandboxes

Usage:
  espionage <command> [flags]

Commands:
  sync      Run a one-off scrape across configured targets
  daemon    Run continuously, polling targets on an interval
  status    Display tracked targets and last sync status from state.json
  scout     Discover candidate skill targets on host and sbx (read-only)
  prune     Clean up merged or finalized git sink worktrees and branches
  init      Generate a starter config file (pre-populated with global agy paths)
  version   Print version information
  help      Show this help message

Run "espionage <command> -h" for command-specific flags.`)
}

func runSync(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts commonOptions
	bindCommonFlags(fs, &opts, true)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, targets, eng, err := buildRuntime(ctx, opts, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	_ = cfg

	outcomes, syncErr := eng.SyncOnce(ctx, targets, opts.dryRun)
	if opts.jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(outcomes); err != nil {
			_, _ = fmt.Fprintf(stderr, "error encoding json: %v\n", err)
			return 1
		}
	} else {
		printSyncTable(stdout, outcomes, opts.dryRun)
	}

	if syncErr != nil {
		_, _ = fmt.Fprintf(stderr, "sync completed with errors: %v\n", syncErr)
		return 1
	}
	return 0
}

func runDaemon(ctx context.Context, args []string, _ io.Writer, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts commonOptions
	var intervalOverride string
	bindCommonFlags(fs, &opts, false)
	fs.StringVar(&intervalOverride, "interval", "", "Polling interval (e.g. 30s, 5m; overrides config)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, targets, eng, err := buildRuntime(ctx, opts, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if strings.TrimSpace(intervalOverride) != "" {
		cfg.Interval = intervalOverride
	}
	interval, err := cfg.ParsedInterval()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if err := eng.RunDaemon(ctx, interval, targets, opts.dryRun); err != nil {
		_, _ = fmt.Fprintf(stderr, "daemon error: %v\n", err)
		return 1
	}
	return 0
}

func runStatus(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var configPath, sinkKind, outDir, stateFile, worktreesDir string
	var jsonOut bool
	fs.StringVar(&configPath, "config", "", "Path to JSON config file")
	fs.StringVar(&sinkKind, "sink", "", "Sink type: dir or git (overrides config)")
	fs.StringVar(&outDir, "out", "", "Output directory (overrides config)")
	fs.StringVar(&stateFile, "state", "", "Path to state.json (overrides config)")
	fs.StringVar(&worktreesDir, "worktrees-dir", "", "Directory for git sink worktrees (overrides config)")
	fs.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, _, err := config.Load(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if strings.TrimSpace(sinkKind) != "" {
		cfg.Sink = model.SinkKind(strings.TrimSpace(sinkKind))
	}
	if strings.TrimSpace(outDir) != "" {
		cfg.OutputDir = outDir
	}
	if strings.TrimSpace(stateFile) != "" {
		cfg.StateFile = stateFile
	}
	if strings.TrimSpace(worktreesDir) != "" {
		cfg.Git.WorktreesDir = worktreesDir
	}

	resolvedState, err := resolveStatePath(ctx, cfg)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	st, err := state.Load(resolvedState)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(st); err != nil {
			_, _ = fmt.Fprintf(stderr, "error encoding json: %v\n", err)
			return 1
		}
		return 0
	}

	if len(st.Targets) == 0 {
		_, _ = fmt.Fprintf(stdout, "No targets tracked yet (state file: %s)\n", resolvedState)
		return 0
	}

	ids := make([]string, 0, len(st.Targets))
	hasBranches := false
	for id, ts := range st.Targets {
		ids = append(ids, id)
		if ts.Branch != "" {
			hasBranches = true
		}
	}
	sort.Strings(ids)

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	if hasBranches {
		_, _ = fmt.Fprintln(tw, "TARGET\tKIND\tSTATUS\tSKILLS\tFILES\tBRANCH\tLAST SEEN\tDEST")
	} else {
		_, _ = fmt.Fprintln(tw, "TARGET\tKIND\tSTATUS\tSKILLS\tFILES\tLAST SEEN\tDEST")
	}
	for _, id := range ids {
		ts := st.Targets[id]
		lastSeen := "-"
		if !ts.LastSeen.IsZero() {
			lastSeen = ts.LastSeen.UTC().Format(time.RFC3339)
		}
		if hasBranches {
			branch := ts.Branch
			if branch == "" {
				branch = "-"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\n",
				ts.ID, ts.Kind, ts.Status, len(ts.Skills), ts.FileCount, branch, lastSeen, ts.DestPath)
		} else {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\t%s\n",
				ts.ID, ts.Kind, ts.Status, len(ts.Skills), ts.FileCount, lastSeen, ts.DestPath)
		}
	}
	_ = tw.Flush()
	return 0
}

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var configPath, sinkKind, outDir string
	var force bool
	fs.StringVar(&configPath, "config", "", "Path to write config file (default: ~/.config/espionage/config.json)")
	fs.StringVar(&sinkKind, "sink", "", "Initial sink type: dir or git (default: dir)")
	fs.StringVar(&outDir, "out", "", "Initial output_dir value")
	fs.BoolVar(&force, "force", false, "Overwrite existing config file")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	targetPath := strings.TrimSpace(configPath)
	if targetPath == "" {
		p, err := config.DefaultConfigPath()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		targetPath = p
	} else {
		p, err := config.ExpandPath(targetPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		targetPath = p
	}

	if !force {
		if _, err := os.Stat(targetPath); err == nil {
			_, _ = fmt.Fprintf(stderr, "error: config file %q already exists (use --force to overwrite)\n", targetPath)
			return 1
		}
	}

	starter := config.StarterConfig()
	if strings.TrimSpace(sinkKind) != "" {
		starter.Sink = model.SinkKind(strings.TrimSpace(sinkKind))
		if _, err := starter.ResolvedSinkKind(); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}
	if strings.TrimSpace(outDir) != "" {
		starter.OutputDir = outDir
	}

	if err := config.WriteFile(targetPath, starter); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	_, _ = fmt.Fprintf(stdout, "Wrote starter config to %s\n", targetPath)
	return 0
}

func runScout(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scout", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var configPath, sbxBinary string
	var noHost, noSbx, includeAll, jsonOut bool
	fs.StringVar(&configPath, "config", "", "Path to JSON config file (default: ~/.config/espionage/config.json)")
	fs.StringVar(&sbxBinary, "sbx-binary", "", "sbx CLI binary name or path (default: sbx)")
	fs.BoolVar(&noHost, "no-host", false, "Skip scouting host skill directories")
	fs.BoolVar(&noSbx, "no-sbx", false, "Skip scouting sbx sandboxes")
	fs.BoolVar(&includeAll, "all", false, "Include missing known host presets even when not configured")
	fs.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, _, err := config.Load(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	findings, warnings, err := scout.Run(ctx, cfg, scout.Options{
		IncludeHost: !noHost,
		IncludeSbx:  !noSbx,
		IncludeAll:  includeAll,
		SbxBinary:   sbxBinary,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	for _, w := range warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", w)
	}

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(findings); err != nil {
			_, _ = fmt.Fprintf(stderr, "error encoding json: %v\n", err)
			return 1
		}
		return 0
	}

	if len(findings) == 0 {
		_, _ = fmt.Fprintln(stdout, "No candidate skill targets found.")
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KIND\tTARGET\tPATH\tSKILLS\tCONFIGURED\tSTATUS")
	for _, f := range findings {
		status := f.Status
		if f.Note != "" {
			status = fmt.Sprintf("%s (%s)", status, f.Note)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n",
			f.Kind, f.Name, f.Path, f.SkillCount, f.Configured, status)
	}
	_ = tw.Flush()
	return 0
}

func runPrune(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var configPath, outDir, stateFile, worktreesDir, baseBranch, targetID string
	var merged, allFinalized, dryRun, jsonOut bool
	fs.StringVar(&configPath, "config", "", "Path to JSON config file")
	fs.StringVar(&outDir, "out", "", "Output directory inside existing git repo (overrides config)")
	fs.StringVar(&stateFile, "state", "", "Path to state.json (overrides config)")
	fs.StringVar(&worktreesDir, "worktrees-dir", "", "Directory for git sink worktrees (overrides config)")
	fs.StringVar(&baseBranch, "base-branch", "", "Base branch to check merged status against (overrides config)")
	fs.BoolVar(&merged, "merged", false, "Prune branches already merged into base_branch (default when no selector given)")
	fs.BoolVar(&allFinalized, "all", false, "Prune all finalized (ready_for_review / pruned) targets")
	fs.StringVar(&targetID, "target", "", "Explicitly prune a single target ID")
	fs.BoolVar(&dryRun, "dry-run", false, "Preview prune actions without deleting worktrees or branches")
	fs.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, _, err := config.Load(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if strings.TrimSpace(outDir) != "" {
		cfg.OutputDir = outDir
	}
	if strings.TrimSpace(stateFile) != "" {
		cfg.StateFile = stateFile
	}
	if strings.TrimSpace(worktreesDir) != "" {
		cfg.Git.WorktreesDir = worktreesDir
	}
	if strings.TrimSpace(baseBranch) != "" {
		cfg.Git.BaseBranch = baseBranch
	}

	resolvedOut, err := cfg.ResolvedOutputDir()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	var wtDir string
	if strings.TrimSpace(cfg.Git.WorktreesDir) != "" {
		wtDir, err = config.ExpandPath(cfg.Git.WorktreesDir)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}
	var resolvedState string
	if strings.TrimSpace(cfg.StateFile) != "" {
		resolvedState, err = config.ExpandPath(cfg.StateFile)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}

	gitSink, err := sink.NewGit(ctx, sink.GitOptions{
		TargetDir:    resolvedOut,
		StateFile:    resolvedState,
		WorktreesDir: wtDir,
		BaseBranch:   cfg.Git.BaseBranch,
		BranchPrefix: cfg.Git.BranchPrefix,
		CommitMode:   cfg.Git.CommitMode,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if !merged && !allFinalized && strings.TrimSpace(targetID) == "" {
		merged = true
	}

	entries, err := gitSink.Prune(ctx, sink.PruneOptions{
		Merged:       merged,
		TargetID:     strings.TrimSpace(targetID),
		AllFinalized: allFinalized,
		DryRun:       dryRun,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(entries); err != nil {
			_, _ = fmt.Fprintf(stderr, "error encoding json: %v\n", err)
			return 1
		}
		return 0
	}

	if len(entries) == 0 {
		_, _ = fmt.Fprintln(stdout, "Nothing to prune.")
		return 0
	}
	if dryRun {
		_, _ = fmt.Fprintln(stdout, "[dry-run] no worktrees, branches, or state entries were deleted")
	}

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TARGET\tBRANCH\tWORKTREE\tREASON")
	for _, e := range entries {
		br := e.Branch
		if br == "" {
			br = "-"
		}
		wt := e.WorktreePath
		if wt == "" {
			wt = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.TargetID, br, wt, e.Reason)
	}
	_ = tw.Flush()
	return 0
}

func resolveStatePath(ctx context.Context, cfg config.Config) (string, error) {
	if strings.TrimSpace(cfg.StateFile) != "" {
		return config.ExpandPath(cfg.StateFile)
	}
	kind, err := cfg.ResolvedSinkKind()
	if err != nil {
		return "", err
	}
	if kind == model.SinkGit {
		if strings.TrimSpace(cfg.Git.WorktreesDir) != "" {
			wtDir, err := config.ExpandPath(cfg.Git.WorktreesDir)
			if err != nil {
				return "", err
			}
			return wtDir + string(os.PathSeparator) + "state.json", nil
		}
		outDir, err := cfg.ResolvedOutputDir()
		if err != nil {
			return "", err
		}
		repoRoot, _, err := sink.DiscoverGitRepo(ctx, "git", outDir)
		if err != nil {
			return "", err
		}
		wtDir, err := sink.DefaultWorktreesDir(repoRoot)
		if err != nil {
			return "", err
		}
		return wtDir + string(os.PathSeparator) + "state.json", nil
	}
	return cfg.ResolvedStateFile()
}

func buildRuntime(ctx context.Context, opts commonOptions, logOut io.Writer) (config.Config, []model.TargetSpec, *engine.Engine, error) {
	cfg, _, err := config.Load(opts.configPath)
	if err != nil {
		return config.Config{}, nil, nil, err
	}

	if strings.TrimSpace(opts.sinkKind) != "" {
		cfg.Sink = model.SinkKind(strings.TrimSpace(opts.sinkKind))
	}
	if strings.TrimSpace(opts.outDir) != "" {
		cfg.OutputDir = opts.outDir
	}
	if strings.TrimSpace(opts.stateFile) != "" {
		cfg.StateFile = opts.stateFile
	}
	if strings.TrimSpace(opts.sbxBinary) != "" {
		cfg.SbxBinary = opts.sbxBinary
	}
	if strings.TrimSpace(opts.worktreesDir) != "" {
		cfg.Git.WorktreesDir = opts.worktreesDir
	}
	if strings.TrimSpace(opts.baseBranch) != "" {
		cfg.Git.BaseBranch = opts.baseBranch
	}
	if strings.TrimSpace(opts.branchPrefix) != "" {
		cfg.Git.BranchPrefix = opts.branchPrefix
	}
	if strings.TrimSpace(opts.commitMode) != "" {
		cfg.Git.CommitMode = opts.commitMode
	}

	for _, hp := range opts.hostPaths {
		cfg.HostTargets = append(cfg.HostTargets, config.HostTargetConfig{Path: hp})
	}
	for _, spec := range opts.sbxSpecs {
		st, err := config.ParseSbxFlag(spec)
		if err != nil {
			return config.Config{}, nil, nil, err
		}
		cfg.SbxTargets = append(cfg.SbxTargets, st)
	}

	targets, err := cfg.ResolvedTargets()
	if err != nil {
		return config.Config{}, nil, nil, err
	}

	if strings.TrimSpace(opts.only) != "" {
		targets = filterTargets(targets, opts.only)
	}
	if len(targets) == 0 {
		return config.Config{}, nil, nil, errors.New("no targets configured or matched")
	}

	outDir, err := cfg.ResolvedOutputDir()
	if err != nil {
		return config.Config{}, nil, nil, err
	}

	sinkKind, err := cfg.ResolvedSinkKind()
	if err != nil {
		return config.Config{}, nil, nil, err
	}

	var activeSink sink.Sink
	switch sinkKind {
	case model.SinkDir:
		statePath, err := cfg.ResolvedStateFile()
		if err != nil {
			return config.Config{}, nil, nil, err
		}
		activeSink, err = sink.NewDir(outDir, statePath)
		if err != nil {
			return config.Config{}, nil, nil, err
		}
	case model.SinkGit:
		if err := cfg.ValidateGitSink(); err != nil {
			return config.Config{}, nil, nil, err
		}
		var wtDir string
		if strings.TrimSpace(cfg.Git.WorktreesDir) != "" {
			wtDir, err = config.ExpandPath(cfg.Git.WorktreesDir)
			if err != nil {
				return config.Config{}, nil, nil, err
			}
		}
		var statePath string
		if strings.TrimSpace(cfg.StateFile) != "" {
			statePath, err = config.ExpandPath(cfg.StateFile)
			if err != nil {
				return config.Config{}, nil, nil, err
			}
		}
		gracePeriod, err := cfg.Git.ParsedGracePeriod()
		if err != nil {
			return config.Config{}, nil, nil, err
		}
		lazy := cfg.Git.LazyWorktreesEnabled()
		squash := cfg.Git.FinalizeSquashEnabled()
		keepWT := cfg.Git.FinalizeKeepWorktreeEnabled()
		activeSink, err = sink.NewGit(ctx, sink.GitOptions{
			TargetDir:            outDir,
			StateFile:            statePath,
			WorktreesDir:         wtDir,
			BaseBranch:           cfg.Git.BaseBranch,
			BranchPrefix:         cfg.Git.BranchPrefix,
			CommitMode:           cfg.Git.CommitMode,
			LazyWorktrees:        &lazy,
			GracePeriod:          &gracePeriod,
			FinalizeSquash:       &squash,
			FinalizeKeepWorktree: &keepWT,
			Exclude:              exclude.New(cfg.Exclude),
		})
		if err != nil {
			return config.Config{}, nil, nil, err
		}
	}

	level := slog.LevelInfo
	if opts.verbose {
		level = slog.LevelDebug
	} else if opts.jsonOut {
		level = slog.LevelWarn
	}
	logger := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: level}))

	eng := engine.New(
		[]source.Source{
			source.NewHost(),
			source.NewSbx(cfg.SbxBinary, nil),
		},
		activeSink,
		exclude.New(cfg.Exclude),
		logger,
	)

	return cfg, targets, eng, nil
}

func filterTargets(targets []model.TargetSpec, filterCSV string) []model.TargetSpec {
	rawTokens := strings.Split(filterCSV, ",")
	tokens := make([]string, 0, len(rawTokens))
	for _, tok := range rawTokens {
		if t := strings.ToLower(strings.TrimSpace(tok)); t != "" {
			tokens = append(tokens, t)
		}
	}
	if len(tokens) == 0 {
		return targets
	}

	var matched []model.TargetSpec
	for _, target := range targets {
		for _, tok := range tokens {
			if strings.ToLower(string(target.Kind)) == tok ||
				strings.ToLower(target.ID) == tok ||
				strings.ToLower(target.Name) == tok ||
				(target.Sandbox != "" && strings.ToLower(target.Sandbox) == tok) {
				matched = append(matched, target)
				break
			}
		}
	}
	return matched
}

func printSyncTable(w io.Writer, outcomes []model.SyncOutcome, dryRun bool) {
	if dryRun {
		_, _ = fmt.Fprintln(w, "[dry-run] no files or state were modified")
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TARGET\tKIND\tSTATUS\tSKILLS\tFILES\tDETAIL")
	for _, o := range outcomes {
		detail := o.DestPath
		if o.Branch != "" {
			if o.CommitSHA != "" && len(o.CommitSHA) >= 7 {
				detail = fmt.Sprintf("%s @ %s (%s)", o.Branch, o.CommitSHA[:7], o.DestPath)
			} else {
				detail = fmt.Sprintf("%s (%s)", o.Branch, o.DestPath)
			}
		}
		if o.Message != "" {
			detail = o.Message
		} else if len(o.Skills) > 0 {
			detail = fmt.Sprintf("%s [%s]", detail, strings.Join(o.Skills, ", "))
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\n",
			o.Target.ID, o.Target.Kind, o.Status, len(o.Skills), o.FileCount, detail)
	}
	_ = tw.Flush()
}
