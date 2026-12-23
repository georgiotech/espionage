package sink

import (
	"context"

	"espionage/internal/model"
)

// Sink persists extracted skill snapshots (e.g., directory tree in v1, git worktrees in v2).
type Sink interface {
	Apply(ctx context.Context, target model.TargetSpec, stagedDir string, res model.ExtractResult, dryRun bool) (model.ApplyResult, error)
	MarkMissing(ctx context.Context, target model.TargetSpec, reason string, dryRun bool) error
	Flush(dryRun bool) error
}
