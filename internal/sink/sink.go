package sink

import (
	"context"

	"espionage/internal/exclude"
	"espionage/internal/model"
	"espionage/internal/state"
	"espionage/internal/tree"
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

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func resolveNextSkillDigests(stagedDir string, res model.ExtractResult, matcher *exclude.Matcher) map[string]string {
	if len(res.SkillDigests) > 0 {
		return cloneStringMap(res.SkillDigests)
	}
	if len(res.Skills) == 0 || stagedDir == "" {
		return nil
	}
	if sum, err := tree.Scan(stagedDir, matcher); err == nil && len(sum.SkillDigests) > 0 {
		return sum.SkillDigests
	}
	return nil
}

func resolvePrevSkillDigests(prev *state.TargetState, dest string, destExists bool, matcher *exclude.Matcher) (map[string]string, []string) {
	if prev != nil && len(prev.SkillDigests) > 0 {
		return prev.SkillDigests, prev.Skills
	}
	if destExists {
		if sum, err := tree.Scan(dest, matcher); err == nil {
			return sum.SkillDigests, sum.Skills
		}
	}
	if prev != nil {
		return nil, prev.Skills
	}
	return nil, nil
}
