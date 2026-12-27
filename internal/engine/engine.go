package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"espionage/internal/exclude"
	"espionage/internal/lock"
	"espionage/internal/model"
	"espionage/internal/sink"
	"espionage/internal/source"
)

// Engine coordinates scraping targets from registered Sources into a Sink.
type Engine struct {
	sources map[model.TargetKind]source.Source
	sink    sink.Sink
	matcher *exclude.Matcher
	logger  *slog.Logger
}

// New creates an Engine with the given sources, sink, exclusion matcher, and logger.
func New(sources []source.Source, s sink.Sink, matcher *exclude.Matcher, logger *slog.Logger) *Engine {
	srcMap := make(map[model.TargetKind]source.Source, len(sources))
	for _, src := range sources {
		if src != nil {
			srcMap[src.Kind()] = src
		}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Engine{
		sources: srcMap,
		sink:    s,
		matcher: matcher,
		logger:  logger,
	}
}

// SyncOnce runs a single scrape pass across all targets.
func (e *Engine) SyncOnce(ctx context.Context, targets []model.TargetSpec, dryRun bool) ([]model.SyncOutcome, error) {
	if !dryRun {
		if lockable, ok := e.sink.(sink.Lockable); ok {
			fl, err := lock.Acquire(lockable.LockPath())
			if err != nil {
				return nil, fmt.Errorf("acquire sync lock: %w", err)
			}
			defer func() { _ = fl.Release() }()
		}
	}

	outcomes := make([]model.SyncOutcome, 0, len(targets))
	var errs []error

	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return outcomes, err
		}

		outcome, err := e.syncTarget(ctx, target, dryRun)
		outcomes = append(outcomes, outcome)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", target.ID, err))
		}
	}

	if err := e.sink.Flush(dryRun); err != nil {
		errs = append(errs, fmt.Errorf("flush state: %w", err))
	}

	return outcomes, errors.Join(errs...)
}

func (e *Engine) syncTarget(ctx context.Context, target model.TargetSpec, dryRun bool) (model.SyncOutcome, error) {
	start := time.Now()
	src, ok := e.sources[target.Kind]
	if !ok {
		err := fmt.Errorf("no source registered for target kind %q", target.Kind)
		return model.SyncOutcome{
			Target:   target,
			Status:   "error",
			Message:  err.Error(),
			Duration: time.Since(start),
		}, err
	}

	stageDir, err := os.MkdirTemp("", "espionage-stage-*")
	if err != nil {
		return model.SyncOutcome{
			Target:   target,
			Status:   "error",
			Message:  err.Error(),
			Duration: time.Since(start),
		}, fmt.Errorf("create staging dir: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()

	res, err := src.Extract(ctx, target, stageDir, e.matcher)
	if err != nil {
		e.logger.Error("extract failed", "target", target.ID, "kind", target.Kind, "path", target.Path, "error", err)
		return model.SyncOutcome{
			Target:   target,
			Status:   "error",
			Message:  err.Error(),
			Duration: time.Since(start),
		}, err
	}

	if !res.Found {
		e.logger.Debug("target missing", "target", target.ID, "reason", res.MissingReason)
		status, err := e.sink.MarkMissing(ctx, target, res.MissingReason, dryRun)
		if err != nil {
			return model.SyncOutcome{
				Target:   target,
				Status:   "error",
				Message:  err.Error(),
				Duration: time.Since(start),
			}, err
		}
		if status == "" {
			status = "missing"
		}
		return model.SyncOutcome{
			Target:   target,
			Status:   status,
			Message:  res.MissingReason,
			Duration: time.Since(start),
		}, nil
	}

	applyRes, err := e.sink.Apply(ctx, target, stageDir, res, dryRun)
	if err != nil {
		e.logger.Error("apply failed", "target", target.ID, "error", err)
		return model.SyncOutcome{
			Target:   target,
			Status:   "error",
			Message:  err.Error(),
			Duration: time.Since(start),
		}, err
	}

	status := applyRes.Status
	if status == "" {
		status = "unchanged"
		if res.FileCount == 0 {
			status = "empty"
		} else if applyRes.Changed {
			status = "synced"
		}
	}

	var changesPtr *model.SkillChanges
	if !applyRes.Changes.Empty() {
		c := applyRes.Changes
		changesPtr = &c
	}

	e.logger.Info("scraped target",
		"target", target.ID,
		"status", status,
		"changed", applyRes.Changed,
		"skills", len(res.Skills),
		"added", len(applyRes.Changes.Added),
		"modified", len(applyRes.Changes.Modified),
		"removed", len(applyRes.Changes.Removed),
		"files", res.FileCount,
		"branch", applyRes.Branch,
		"dry_run", dryRun,
	)

	return model.SyncOutcome{
		Target:     target,
		Status:     status,
		DestPath:   applyRes.DestPath,
		Branch:     applyRes.Branch,
		CommitSHA:  applyRes.CommitSHA,
		Changed:    applyRes.Changed,
		Skills:     applyRes.Skills,
		Changes:    changesPtr,
		FileCount:  applyRes.FileCount,
		TotalBytes: applyRes.TotalBytes,
		Digest:     applyRes.Digest,
		Duration:   time.Since(start),
	}, nil
}

// RunDaemon executes an initial sync immediately and then polls on interval until ctx is canceled.
func (e *Engine) RunDaemon(ctx context.Context, interval time.Duration, targets []model.TargetSpec, dryRun bool) error {
	if interval <= 0 {
		return fmt.Errorf("daemon interval must be positive, got %s", interval)
	}

	e.logger.Info("starting espionage daemon", "interval", interval.String(), "targets", len(targets), "dry_run", dryRun)

	if _, err := e.SyncOnce(ctx, targets, dryRun); err != nil && !errors.Is(err, context.Canceled) {
		e.logger.Warn("initial sync pass completed with errors", "error", err)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			e.logger.Info("shutting down espionage daemon")
			return nil
		case <-ticker.C:
			if _, err := e.SyncOnce(ctx, targets, dryRun); err != nil && !errors.Is(err, context.Canceled) {
				e.logger.Warn("sync pass completed with errors", "error", err)
			}
		}
	}
}
