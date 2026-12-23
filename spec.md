# Espionage — Git Sync & Worktree Lifecycle Specification

This document specifies how `espionage` synchronizes scraped agent skills into an existing Git repository using per-skill-set worktrees, and how those worktrees and branches progress from creation through review and cleanup.

---

## 1. Goals & Core Model

### Single Canonical Skills Directory, One Worktree Per Skill Set
- The target Git repository tracks **one canonical skills directory** at `<repoRoot>/<relSubdir>` (for example, `skills/` or `files/home/.hermes/skills/`, or `.` at the repo root).
- **Every scraped skill set gets its own dedicated worktree and branch**, all mapping onto that **same** `<relSubdir>`:
  - On the host: if you scrape `agy`, `codex`, and `hermes`, you get 3 worktrees and 3 branches—each writing its scraped skills into `<worktree>/<relSubdir>/`.
  - Inside `sbx`: each `(sandbox, profile)` skill set gets its own worktree and branch writing into `<worktree>/<relSubdir>/`.
- **Why this model?** Because every branch modifies the exact same canonical `<relSubdir>/<skill-name>/SKILL.md` paths:
  - Distinct new skills merge cleanly into `main`.
  - Two agents or profiles editing the **same skill by name** naturally produce a **Git merge conflict**, making conflicting edits explicit during review instead of silently overwriting or hiding them in separate folders.

### Design Principles
- **Read-only toward sources:** `espionage` never modifies sandboxes or injects skills back into agents.
- **Zero disruption to the main checkout:** `espionage` never runs `git init`, never changes `HEAD` in the user's main working tree, and never leaves untracked files (`state.json`, locks, or worktrees) inside the main repository.
- **Subdirectory-aware:** `output_dir` may be the repository root or any nested subdirectory (even one not created yet on `main`). Only `<relSubdir>` is mirrored and staged inside each worktree.
- **Zero-clutter review loop:** Skill sets that never diverge from their `base_sha` leave behind no branches or worktrees; skill sets that do produce a clean, diffable branch anchored at the exact commit they started from.

### Non-Goals
- Injecting curated skills into sandboxes or host agents (handled externally, e.g., via `sbx` mixins).
- Auto-merging or auto-pushing scraped skills to `main` (human review is always required).

---

## 2. Repository Discovery & On-Disk Layout

### 2.1 Repository Discovery
Given `output_dir` (expanded and resolved to an absolute path):
1. Walk upward from `output_dir` to the nearest existing directory `existing` (allowing `output_dir` to name a subdirectory not yet present on `main`).
2. Resolve symlinks on `existing` (critical on macOS where `/tmp` → `/private/tmp`).
3. Verify `existing` is inside a non-bare Git repository (`git rev-parse --is-bare-repository` and `git rev-parse --show-toplevel`).
   - If not inside an existing Git repo, **fail immediately**—never run `git init`.
4. Compute `relSubdir = filepath.Rel(canonicalRepoRoot, canonicalOutputDir)`:
   - `"."` when `output_dir` is the repo root.
   - A clean relative path (e.g., `files/home/.hermes/skills`) when `output_dir` is a subdirectory.

### 2.2 On-Disk Topology (Outside the Main Repo)
All `espionage`-managed artifacts live outside `<repoRoot>` under a per-repo directory derived from `<repo-basename>-<sha256(repoRoot)[:8]>` (overridable via `git.worktrees_dir`):

```text
~/.local/share/espionage/worktrees/<repo-name>-<hash8>/
├── espionage.lock                         # Advisory lock preventing concurrent sync/daemon races
├── state.json                             # Atomic JSON state for all tracked skill sets
├── host__agy-global/                      # Branch: espionage/host/agy-global
├── host__codex-global/                    # Branch: espionage/host/codex-global
├── sbx__hermes-dev__default/              # Branch: espionage/sbx/hermes-dev/default
└── sbx__hermes-dev__research/             # Branch: espionage/sbx/hermes-dev/research
```

Inside **every** worktree above, scraped skills are mirrored into `<worktree>/<relSubdir>/`.

### 2.3 Target & Instance Identity
| Target Kind | Ephemeral? | Instance Identity | Branch Name |
| --- | --- | --- | --- |
| `host` | No (long-lived) | `host/<name>` | `<prefix>/host/<name>` |
| `sbx` (with `.sync-id`) | Yes | `sbx/<sandbox>-<sync-id>/<profile>` | `<prefix>/sbx/<sandbox>-<sync-id>/<profile>` |
| `sbx` (no `.sync-id`) | Yes | `sbx/<sandbox>/<profile>` | `<prefix>/sbx/<sandbox>/<profile>` |

- **Why include `<sync-id>` when present?** If a user destroys `hermes-dev` and creates a new sandbox also named `hermes-dev`, the new sandbox carries a different `.sync-id` and gets fresh branches/worktrees instead of colliding with or overwriting the previous sandbox's unreviewed changes.
- **Including `<sandbox>` alongside `<sync-id>`** keeps branch names immediately recognizable during review.
- **Shared sandbox fate:** Multiple profiles within the same `sbx` sandbox share the same sandbox lifecycle—when that sandbox is destroyed and passes `grace_period`, all profile worktrees belonging to it finalize together.

---

## 3. Base Commit (`base_sha`) Pinning

Pinning `base_sha` is critical for multi-day sandboxes: while a sandbox is running, `main` will often advance as other skills are curated and merged. Branching a worktree from a moving `main` mid-session would cause mirroring to look like the sandbox *deleted* newly curated skills.

When a skill-set instance is first observed, `espionage` resolves `base_sha` once and stores it immutably in `state.json`:

1. **In-sandbox `.base-sha`** (for `sbx` targets, if present and `git rev-parse --verify <sha>^{commit}` succeeds in `<repoRoot>`).
2. **Configured `git.base_branch`** (`git rev-parse --verify <base_branch>^{commit}`).
3. **Repository `HEAD`** (`git rev-parse --verify HEAD^{commit}`).
4. **Unborn repository fallback** (fresh `git init` with 0 commits): create a clean empty-tree root commit on the new branch using portable git plumbing (`git mktree` → `git commit-tree` → `git update-ref`), which works on macOS Apple Git as well as newer Git versions without touching the main working tree or `HEAD`.

---

## 4. Worktree Lifecycle State Machine

```mermaid
stateDiagram-v2
    [*] --> Clean: First scrape matches base_sha\n(when lazy_worktrees=true)
    [*] --> Active: First scrape differs from base_sha\n(or lazy_worktrees=false)

    Clean --> Clean: Scrape unchanged
    Clean --> Active: Skills differ from base_sha\n(create worktree + branch + commit)
    Clean --> Pruned: Ephemeral target gone > grace_period\n(no worktree/branch to remove)

    Active --> Active: Skills changed\n(mirror + commit/amend)
    Active --> Stopped: Sandbox paused/stopped in sbx ls\n(preserve worktree; no grace timer)
    Stopped --> Active: Sandbox restarted
    Active --> Missing: Target unreachable\n(set missing_since; preserve worktree)

    Missing --> Active: Target returns before grace_period\n(clear missing_since)
    Missing --> Pruned: Ephemeral target gone > grace_period AND\nnet diff vs base_sha is empty\n(remove worktree + delete branch)
    Missing --> ReadyForReview: Ephemeral target gone > grace_period AND\nnet diff vs base_sha is non-empty\n(finalize commit; optionally remove worktree)

    ReadyForReview --> Pruned: Merged into base_branch\nor cleaned via `espionage prune`
    Pruned --> [*]
```

### Lifecycle States

| State | Worktree on Disk? | Git Branch Exists? | Description |
| --- | --- | --- | --- |
| `clean` | No (when `lazy_worktrees=true`) | No (when `lazy_worktrees=true`) | Target has been scraped and matches `base_sha:<relSubdir>` (or is empty with no tracked files at `base_sha:<relSubdir>`). Tracked in `state.json` with zero git clutter. |
| `active` | Yes | Yes | Target has diverged from `base_sha:<relSubdir>` (or `lazy_worktrees=false`). Worktree exists and receives synced commits whenever the scraped tree digest changes. |
| `stopped` | Preserved if exists | Preserved if exists | Sandbox is reported as stopped/paused by `sbx ls` (not deleted). Polling skips it **without** starting the disappearance grace timer. |
| `missing` | Preserved if exists | Preserved if exists | Target could not be reached. `missing_since` timestamp is recorded on the first miss; existing worktree and branch remain intact. |
| `ready_for_review` | Depends on `finalize_keep_worktree` (default: No) | Yes | Ephemeral target remained `missing` past `grace_period` with a non-empty net diff against `base_sha`. Finalized into a review commit; branch is preserved for human review. |
| `pruned` | No | No | Cleanly removed (zero net diff on disappearance, merged into `base_branch`, or explicitly removed via `espionage prune`). |

### Host Targets vs. Ephemeral `sbx` Targets
- **`sbx` targets (`ephemeral: true`):** Participate in the full disappearance lifecycle (`missing` → `grace_period` → `ready_for_review` or `pruned`).
- **`host` targets (`ephemeral: false`):** Long-lived directories on the host (e.g., `agy`, `codex`, host `hermes`). If temporarily absent or unmounted, they transition to `missing` and **never** auto-prune or auto-remove their branch/worktree.

---

## 5. Step-by-Step Git Sync Algorithm

Each `espionage sync` invocation (and each `espionage daemon` tick) executes the following deterministic sequence:

### Step 1 — Acquire Lock & Load State
1. Open/create `<worktreesDir>/espionage.lock` and acquire an exclusive advisory lock (`flock`).
   - Prevents a manual `espionage sync` and a background `espionage daemon` from racing on the same worktree or `state.json`.
2. Discover/validate the Git repo (`DiscoverGitRepo`).
3. Load `<worktreesDir>/state.json`.

### Step 2 — Per-Target Sync
For each configured target:

1. **Extract to temporary staging directory:**
   - Create an isolated temp dir (`os.MkdirTemp("", "espionage-stage-*")`), always removed via `defer`.
   - Run `Source.Extract(ctx, target, stageDir, excludeMatcher)`:
     - Applies exclusion patterns (`.git`, `__pycache__`, `.DS_Store`, `*.pyc`, `node_modules`, etc.).
     - Rejects path traversal (`..`, absolute paths) and untrusted symlinks from sandboxes.
     - Computes deterministic SHA-256 tree digest (`Digest`), `Skills` list, `FileCount`, and `TotalBytes`.

2. **Handle unreachable / missing targets:**
   - If the target is stopped (known via `sbx ls`): mark `status = "stopped"`, do not touch worktree, do not start `missing_since`.
   - If the target is missing:
     - Set `missing_since = now` if not already set; set `status = "missing"`.
     - If a worktree already exists on disk and has any leftover uncommitted changes inside `<relSubdir>`, stage and commit them (`espionage: checkpoint <id> (target missing)`).
     - If the target is ephemeral and `now - missing_since >= grace_period`, run **Finalization (Step 3)**.

3. **Handle reachable targets:**
   - Clear `missing_since` and `last_error`.
   - **Fast-path idempotency:** If `prev != nil && prev.Digest == res.Digest` AND expected disk state is intact (worktree present when `active`, or no worktree needed when `clean`), update `last_seen`/`last_synced` and skip all mirroring and git writes.
   - **Lazy worktree check (when `lazy_worktrees=true` and no worktree/branch exists yet):**
     - Compare `stagedDir` against the tree at `base_sha:<relSubdir>`.
     - If identical, record `status = "clean"` in `state.json` without creating a worktree or branch.
   - **Ensure worktree exists (`ensureWorktree`):**
     - If `<worktreePath>/.git` exists and is valid, verify it is on `<branch>` and check for unexpected dirty edits (see §7).
     - Otherwise run `git worktree prune` (cleans stale metadata if a worktree folder was manually deleted):
       - If `refs/heads/<branch>` already exists: `git worktree add <worktreePath> <branch>`.
       - Else: `git worktree add -b <branch> <worktreePath> <base_sha>` (or portable empty-root plumbing if unborn).
   - **Mirror into `<worktree>/<relSubdir>`:**
     - Mirror files from `stagedDir` into `<worktree>/<relSubdir>` (copying added/updated files and deleting files removed from the source).
     - Protect `.git` at the worktree root when `relSubdir == "."`.
     - Never touch files outside `<relSubdir>`.
   - **Stage & commit:**
     - Stage strictly within `<relSubdir>`:
       - `relSubdir == "."` → `git add -A`
       - `relSubdir != "."` → `git add -A -- <relSubdir>`
     - Run `git diff --cached --quiet`:
       - Exit `0`: nothing changed relative to the worktree's `HEAD` → skip commit.
       - Exit `1`: staged changes exist → commit with `-c commit.gpgsign=false` (and fallback `user.name`/`user.email` only if unset in git config).
     - **Commit strategy (`git.commit_mode`):**
       - `"commit"` (default): appends a new commit (`espionage: sync <id> (<N> skills, <M> files)`). History is append-only and safe to inspect/fetch at any time.
       - `"amend"`: if `HEAD != base_sha`, amends the single rolling commit on `<branch>`; otherwise creates the initial commit off `base_sha`.
   - Update `TargetState` (`status`, `digest`, `skills`, `commit_sha`, timestamps).

### Step 3 — Disappearance Finalization (Ephemeral Targets Past `grace_period`)
When an ephemeral target has been `missing` for at least `grace_period`:

1. **If no branch/worktree was ever created (`clean`):**
   - Mark `pruned`. Done.
2. **Compute net diff against `base_sha`:**
   - Run `git diff --quiet <base_sha> <branch> -- <relSubdir>`.
   - **Empty net diff (exit `0`):**
     - Remove worktree (`git worktree remove --force <worktreePath>` if present).
     - Delete branch (`git branch -D <branch>`).
     - Mark `pruned`. Zero clutter left in the repository.
   - **Non-empty net diff (exit `1`):**
     - If `git.finalize_squash` is `true` (default) and `branch` has > 1 commit ahead of `base_sha`:
       - Soft-reset worktree to `base_sha` and create one clean review commit:
         `espionage: review <id> (<N> skills, <M> files)`.
     - If `git.finalize_keep_worktree` is `false` (default):
       - Remove the worktree checkout (`git worktree remove <worktreePath>`) while **keeping `refs/heads/<branch>`** in the repository.
       - Review stays effortless via `git diff <base_branch>...<branch>`, `git show <branch>`, or `git cherry-pick`/`git merge`.
     - Update state to `ready_for_review` with final `commit_sha`.

### Step 4 — Atomic Persistence & Unlock
1. Write `state.json` to a temporary file in `<worktreesDir>`, `fsync`, and atomically `rename` over `state.json`.
2. Release `espionage.lock`.

---

## 6. Configuration Schema & Sensible Defaults

All lifecycle behaviors are configurable under the `git` object in `config.json`:

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `sink` | `"dir" \| "git"` | `"dir"` | Active sink for this config file (single sink per config). |
| `output_dir` | `string` | `~/.local/share/espionage/skills` | Target directory inside an existing Git repo (for `git` sink) or plain output directory (for `dir` sink). |
| `git.base_branch` | `string` | `""` (repo `HEAD`) | Base branch/ref for new worktree branches when `.base-sha` is absent. |
| `git.worktrees_dir` | `string` | `~/.local/share/espionage/worktrees/<repo-slug>` | Directory outside the repo holding worktrees, `state.json`, and `espionage.lock`. |
| `git.branch_prefix` | `string` | `"espionage"` | Prefix for generated branch names (`<prefix>/<target-id>`). |
| `git.lazy_worktrees` | `bool` | `true` | Only create a worktree/branch once a target differs from `base_sha:<relSubdir>`. |
| `git.commit_mode` | `"commit" \| "amend"` | `"commit"` | `"commit"` appends incremental commits while active; `"amend"` keeps one rolling commit off `base_sha`. |
| `git.grace_period` | `duration` | `"2h"` | How long an ephemeral (`sbx`) target must remain `missing` before finalization runs. |
| `git.finalize_squash` | `bool` | `true` | Squash multiple WIP commits into one clean review commit on finalization. |
| `git.finalize_keep_worktree` | `bool` | `false` | If `false`, remove the worktree directory after finalization while preserving the Git branch. |

Example `config.json`:

```json
{
  "sink": "git",
  "output_dir": "/path/to/skills-repo/skills",
  "interval": "5m",
  "git": {
    "base_branch": "main",
    "branch_prefix": "espionage",
    "lazy_worktrees": true,
    "commit_mode": "commit",
    "grace_period": "2h",
    "finalize_squash": true,
    "finalize_keep_worktree": false
  },
  "host_targets": [
    { "name": "agy", "path": "~/.gemini/config/skills" },
    { "name": "codex", "path": "~/.codex/skills" },
    { "name": "hermes", "path": "~/.hermes/skills" }
  ],
  "sbx_targets": [
    { "sandbox": "hermes-dev", "profile": "default", "path": "/home/agent/.hermes/skills/" },
    { "sandbox": "hermes-dev", "profile": "research", "path": "/home/agent/.hermes/profiles/research/skills/" }
  ]
}
```

---

## 7. Failure Modes & Recovery

| Scenario | Expected Behavior |
| --- | --- |
| `output_dir` not in a Git repo | Fail immediately with clear error; never run `git init`. |
| Unborn Git repo (0 commits) | Create empty-tree root commit via `mktree` + `commit-tree` + `update-ref`; main repo `HEAD` stays untouched. |
| User deletes worktree dir manually (`rm -rf`) | Next sync runs `git worktree prune` and reattaches the existing branch cleanly. |
| Target branch is already checked out in the main repo | Fail only that target with an actionable error; continue syncing remaining targets. |
| Uncommitted manual edits exist in a managed worktree | Before mirroring, check `git status --porcelain`. If dirty outside espionage's control, refuse to overwrite rather than silently discarding user edits. |
| Process killed (`SIGKILL`/power loss) mid-sync | Temp staging dirs live outside worktrees; git commits and `state.json` renames are atomic. Next tick reconciles from actual worktree/branch state. |
| Daemon running with GPG commit signing enabled globally | Every automated commit passes `-c commit.gpgsign=false` so background ticks never hang waiting for interactive pinentry/YubiKey touch. |
| Concurrent `sync` and `daemon` runs | Serialized via `<worktreesDir>/espionage.lock`. |
| Two agents/profiles modify the same skill | Each has its own branch mapping onto `<relSubdir>/<skill-name>/`; merging both into `main` surfaces a standard Git merge conflict for deliberate human reconciliation. |
| Sandbox name reused after destruction | With `.sync-id`, new sandbox gets distinct branches (`<sandbox>-<sync-id>/<profile>`). Without `.sync-id`, reuses `<sandbox>/<profile>` unless previously pruned. |

---

## 8. Companion Subcommands

### `espionage scout` (Read-Only Discovery)
Performs read-only reconnaissance across the host and `sbx` without modifying config, worktrees, or sandboxes:
1. **Host agent skill locations:** Probes known global directories (`agy`, `claude`, `codex`, host `hermes`, `~/.agents/skills`) plus any paths already listed in `config.json`.
2. **Running `sbx` sandboxes:** Queries `sbx ls` and probes Hermes skill directories (`/home/agent/.hermes/skills/` and `/home/agent/.hermes/profiles/*/skills/`) inside each running sandbox.
3. **Output:** Aligned table (or `--json`) showing `KIND`, `TARGET`, `PATH`, `SKILL COUNT`, `CONFIGURED` (`yes` / `disabled` / `no`), and `STATUS`.

### `espionage prune` (Post-Review Cleanup)
Safely cleans up reviewed worktrees and branches:
- `espionage prune --merged`: removes worktrees/branches whose commits are already merged into `base_branch` (or whose branch was manually deleted).
- `espionage prune --target <id>`: explicitly removes a specific target's worktree, branch, and state entry.
- Supports `--dry-run` to preview what would be removed.
