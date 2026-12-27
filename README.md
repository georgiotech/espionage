# espionage

`espionage` is a lightweight Go CLI and daemon that scrapes agent skills from local host paths and `sbx` sandboxes into either a plain directory structure (`dir` sink) or per-target git worktrees (`git` sink).

It is strictly a **read-only scraper**—it never modifies running sandboxes or injects skills back into agents.

## Targets

- **Host paths (`host_targets`):** Pre-populated with global `agy` skill locations (`~/.gemini/config/skills` and `~/.gemini/antigravity/skills`), plus any arbitrary host directories configured in JSON or via `--host-path`.
- **`sbx` sandboxes (`sbx_targets`):** Explicit `(sandbox, path)` targets scraped over `sbx exec` via streaming `tar` (default in-sandbox path: `/home/agent/.hermes/skills/`).

When a target disappears (e.g., an `sbx` sandbox stops or is removed), `espionage` preserves previously scraped files/branches and marks the target as `missing` in `state.json`.

## Sinks (One Sink Per Config)

### 1. Directory Sink (`"sink": "dir"`, default)
Mirrors each target into `<output_dir>/host/<name>/` and `<output_dir>/sbx/<sandbox>/<profile>/`, storing metadata in `<output_dir>/state.json`.

### 2. Git Worktree Sink (`"sink": "git"`)
Writes each scraped skill set (each host agent and each `(sandbox, profile)`) into its own **git worktree** and **branch** inside an **existing** git repository (`espionage` never runs `git init`), all mapping onto the same canonical `<relSubdir>` so conflicting edits to the same skill surface as Git merge conflicts. See [spec.md](spec.md) for the full lifecycle specification.

- **Subdirectory-aware:** `output_dir` can be the repo root *or* any subdirectory inside the repo (e.g., `/path/to/mixin-repo/files/home/.hermes/skills`). Only that relative subdirectory is mirrored and staged inside each worktree.
- **Configurable defaults under `git`:**
  - `worktrees_dir`: `~/.local/share/espionage/worktrees/<repo-name>-<hash8>/` (keeps worktrees, `state.json`, and `espionage.lock` outside your main repo)
  - `branch_prefix`: `"espionage"` (`espionage/<target-id>`)
  - `lazy_worktrees`: `true` (only creates a worktree/branch once skills diverge from `base_sha:<relSubdir>`)
  - `commit_mode`: `"commit"` (or `"amend"`)
  - `grace_period`: `"2h"` (disappearance grace period for ephemeral `sbx` targets; host targets never auto-prune)
  - `finalize_squash`: `true` (squashes WIP commits into a single review commit on finalization)
  - `finalize_keep_worktree`: `false` (removes worktree checkout after finalization while keeping the branch for review)

## Build & Test

`espionage` is written in pure Go (CGO-free) and uses [Charmbracelet Lip Gloss v2](https://github.com/charmbracelet/lipgloss) for colorized terminal tables and per-skill diff trees (`--color auto|always|never`, honoring `NO_COLOR` and TTY detection).

```bash
# Run unit tests
mise exec -- go test ./...

# Cross-compile for macOS and Linux (arm64) into bin/
mise run compile
```

## Quickstart

```bash
# 1. Create a starter config (use --sink git --out /path/to/repo/skills for git sink)
./bin/espionage-darwin-arm64 init

# 2. One-off scrape to a directory
./bin/espionage-darwin-arm64 sync --out ./scraped --sbx my-hermes-sandbox

# 3. One-off scrape into a git repo (worktrees + commits)
./bin/espionage-darwin-arm64 sync --sink git --out /tmp/espionage-sink/skills --sbx my-hermes-sandbox

# 4. Run continuously as a foreground daemon (suitable for launchd / systemd)
./bin/espionage-darwin-arm64 daemon --interval 5m

# 5. Inspect tracked targets, branches, and last sync status
./bin/espionage-darwin-arm64 status
```

## Configuration Example (`git` sink)

Default config path: `~/.config/espionage/config.json` (override with `--config`).

```json
{
  "sink": "git",
  "output_dir": "/path/to/hermes-mixin/files/home/.hermes/skills",
  "interval": "5m",
  "sbx_binary": "sbx",
  "git": {
    "base_branch": "main",
    "branch_prefix": "espionage",
    "commit_mode": "commit"
  },
  "exclude": [
    ".git",
    "__pycache__",
    ".DS_Store",
    "*.pyc",
    "node_modules"
  ],
  "host_targets": [
    {
      "name": "agy-global",
      "path": "~/.gemini/config/skills"
    },
    {
      "name": "agy-antigravity-global",
      "path": "~/.gemini/antigravity/skills"
    }
  ],
  "sbx_targets": [
    {
      "name": "hermes-dev",
      "sandbox": "my-hermes-sandbox",
      "profile": "default",
      "path": "/home/agent/.hermes/skills/"
    }
  ]
}
```

## Subcommands

| Command | Purpose |
| --- | --- |
| `espionage sync` | Run a single scrape pass and display added (`+`), modified (`~`), and removed (`-`) skills (`--sink`, `--out`, `--config`, `--worktrees-dir`, `--base-branch`, `--branch-prefix`, `--commit-mode`, `--host-path`, `--sbx`, `--only`, `--dry-run`, `--color`, `--json`) |
| `espionage daemon` | Run an initial scrape and poll continuously on `--interval` until `SIGINT`/`SIGTERM` |
| `espionage status` | Print tracked targets, branches, skill counts, last deltas, and last seen timestamps from `state.json` |
| `espionage scout` | Read-only discovery of host agent and `sbx` sandbox skill directories with skill counts and configured indicator |
| `espionage prune` | Remove merged (`--merged`), finalized (`--all`), or specific (`--target`) git worktrees and branches |
| `espionage init` | Write a starter `config.json` (`--sink`, `--out`, `--config`, `--force`) |
| `espionage version` | Print version |
