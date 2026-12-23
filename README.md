# espionage

`espionage` is a lightweight Go CLI and daemon that scrapes agent skills from local host paths and `sbx` sandboxes into a structured output directory (with git worktree curation planned for v2).

It is strictly a **read-only scraper**—it never modifies running sandboxes or injects skills back into agents.

## v1 Targets

- **Host paths (`host_targets`):** Pre-populated with global `agy` skill locations (`~/.gemini/config/skills` and `~/.gemini/antigravity/skills`), plus any arbitrary host directories configured in JSON or via `--host-path`.
- **`sbx` sandboxes (`sbx_targets`):** Explicit `(sandbox, path)` targets scraped over `sbx exec` via streaming `tar` (default in-sandbox path: `/home/agent/.hermes/skills/`).

When a target disappears (e.g., an `sbx` sandbox stops or is removed), `espionage` preserves the previously scraped files on disk and marks the target as `missing` in `state.json`.

## Build & Test

`espionage` uses the Go standard library only (zero third-party dependencies).

```bash
# With mise
mise install
go test ./...
go build -o espionage ./cmd/espionage
```

## Quickstart

```bash
# 1. Create a starter config at ~/.config/espionage/config.json
./espionage init

# 2. Run a one-off scrape (uses global agy paths by default)
./espionage sync

# 3. Scrape an ad-hoc sbx Hermes sandbox + custom output directory
./espionage sync --out ./scraped --sbx my-hermes-sandbox

# 4. Run continuously as a foreground daemon (suitable for launchd / systemd)
./espionage daemon --interval 5m

# 5. Inspect tracked targets and last sync status
./espionage status
```

## Configuration

Default config path: `~/.config/espionage/config.json` (override with `--config`).

```json
{
  "output_dir": "~/.local/share/espionage/skills",
  "interval": "5m",
  "sbx_binary": "sbx",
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

### Output Layout (v1)

```text
<output_dir>/
├── state.json
├── host/
│   ├── agy-global/
│   │   └── <skill-name>/SKILL.md
│   └── agy-antigravity-global/
└── sbx/
    └── <sandbox-name>/
        └── <profile>/
            └── <skill-name>/SKILL.md
```

## Subcommands

| Command | Purpose |
| --- | --- |
| `espionage sync` | Run a single scrape pass (`--out`, `--config`, `--host-path`, `--sbx`, `--only`, `--dry-run`, `--json`) |
| `espionage daemon` | Run an initial scrape and poll continuously on `--interval` until `SIGINT`/`SIGTERM` |
| `espionage status` | Print tracked targets, discovered skill counts, and last seen timestamps from `state.json` |
| `espionage init` | Write a starter `config.json` pre-populated with global `agy` paths and an example `sbx` target |
| `espionage version` | Print version |

## Roadmap (v2)

- Git repository / per-profile worktree sink (`GitWorktreeSink`) with review branch finalization on sandbox disappearance.
- Automatic `sbx ls` sandbox and Hermes profile discovery (`.sync-id` / `.base-sha`).
- Additional host agent presets (Claude Code, Codex, etc.).
