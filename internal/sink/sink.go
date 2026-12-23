package sink

import (
	"context"

	"espionage/internal/model"
)

// Sink persists extracted skill snapshots (e.g., directory tree or git worktrees).
type Sink interface {
	Apply(ctx context.Context, target model.TargetSpec, stagedDir string, res model.ExtractResult, dryRun bool) (model.ApplyResult, error)
	MarkMissing(ctx context.Context, target model.TargetSpec, reason string, dryRun bool) (string, error)
	Flush(dryRun bool) error
}

// Lockable is optionally implemented by sinks that provide an advisory lock path.
type Lockable interface {
	LockPath() string
}
