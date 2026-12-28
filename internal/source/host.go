package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"espionage/internal/exclude"
	"espionage/internal/model"
)

// HostSource scrapes skills from directories on the local host filesystem.
type HostSource struct{}

// NewHost creates a HostSource.
func NewHost() *HostSource {
	return &HostSource{}
}

// Kind implements Source.
func (h *HostSource) Kind() model.TargetKind {
	return model.KindHost
}

// Extract copies skills from target.Path into destDir while applying matcher exclusions.
func (h *HostSource) Extract(ctx context.Context, target model.TargetSpec, destDir string, matcher *exclude.Matcher) (model.ExtractResult, error) {
	info, err := os.Stat(target.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return model.ExtractResult{
				Found:         false,
				MissingReason: fmt.Sprintf("host path does not exist: %s", target.Path),
			}, nil
		}
		return model.ExtractResult{}, fmt.Errorf("stat host path %q: %w", target.Path, err)
	}
	if !info.IsDir() {
		return model.ExtractResult{}, fmt.Errorf("host path %q is not a directory", target.Path)
	}

	visited := make(map[string]bool)
	if realRoot, err := filepath.EvalSymlinks(target.Path); err == nil {
		visited[realRoot] = true
	}

	if err := copyDirRecursive(ctx, target.Path, "", destDir, matcher, visited); err != nil {
		return model.ExtractResult{}, err
	}

	sum, err := FinalizeTreeSummary(destDir)
	if err != nil {
		return model.ExtractResult{}, fmt.Errorf("finalize extracted host tree: %w", err)
	}

	return model.ExtractResult{
		Found:        true,
		Skills:       sum.Skills,
		SkillDigests: sum.SkillDigests,
		FileCount:    sum.FileCount,
		TotalBytes:   sum.TotalBytes,
		Digest:       sum.Digest,
	}, nil
}

func copyDirRecursive(
	ctx context.Context,
	srcDir string,
	relPrefix string,
	destRoot string,
	matcher *exclude.Matcher,
	visited map[string]bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return fmt.Errorf("read directory %q: %w", srcDir, err)
	}

	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}

		name := entry.Name()
		relPath := name
		if relPrefix != "" {
			relPath = filepath.Join(relPrefix, name)
		}
		srcPath := filepath.Join(srcDir, name)

		// Follow symlinks carefully (common for symlinked skill folders), skipping broken links and cycles.
		isSymlink := entry.Type()&os.ModeSymlink != 0
		var info os.FileInfo
		if isSymlink {
			st, err := os.Stat(srcPath)
			if err != nil {
				// Skip broken or unreadable symlinks without aborting the scrape.
				continue
			}
			info = st
		} else {
			st, err := entry.Info()
			if err != nil {
				return fmt.Errorf("stat %q: %w", srcPath, err)
			}
			info = st
		}

		if matcher.Match(relPath, info.IsDir()) {
			continue
		}

		dstPath, err := SafeJoin(destRoot, relPath)
		if err != nil {
			return err
		}

		if info.IsDir() {
			realDir := ""
			if resolved, err := filepath.EvalSymlinks(srcPath); err == nil {
				if visited[resolved] {
					continue
				}
				realDir = resolved
				visited[realDir] = true
			}

			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				if realDir != "" {
					delete(visited, realDir)
				}
				return fmt.Errorf("create dir %q: %w", dstPath, err)
			}

			err := copyDirRecursive(ctx, srcPath, relPath, destRoot, matcher, visited)
			if realDir != "" {
				delete(visited, realDir)
			}
			if err != nil {
				return err
			}
			continue
		}

		if !info.Mode().IsRegular() {
			continue
		}

		if err := copyRegularFile(srcPath, dstPath, info.Mode().Perm()); err != nil {
			return err
		}
	}

	return nil
}

func copyRegularFile(srcPath, dstPath string, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return fmt.Errorf("create parent dir for %q: %w", dstPath, err)
	}

	in, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("open %q: %w", srcPath, err)
	}
	defer in.Close()

	// Ensure owner read/write bits so future syncs can overwrite or remove cleanly.
	safePerm := (perm & 0o777) | 0o600
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, safePerm)
	if err != nil {
		return fmt.Errorf("create %q: %w", dstPath, err)
	}

	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("copy %q to %q: %w", srcPath, dstPath, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close %q: %w", dstPath, closeErr)
	}
	return nil
}
