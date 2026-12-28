package source

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"espionage/internal/exclude"
	"espionage/internal/model"
	"espionage/internal/tree"
)

// Source extracts skills for a specific TargetKind into a staging directory.
type Source interface {
	Kind() model.TargetKind
	Extract(ctx context.Context, target model.TargetSpec, destDir string, matcher *exclude.Matcher) (model.ExtractResult, error)
}

// SafeJoin joins relPath under baseDir and rejects any path traversal escaping baseDir.
func SafeJoin(baseDir, relPath string) (string, error) {
	cleaned := filepath.Clean(filepath.FromSlash(relPath))
	if cleaned == "." || cleaned == "" {
		return baseDir, nil
	}
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || cleaned == ".." {
		return "", fmt.Errorf("unsafe relative path %q", relPath)
	}
	joined := filepath.Join(baseDir, cleaned)
	rel, err := filepath.Rel(baseDir, joined)
	if err != nil {
		return "", fmt.Errorf("resolve relative path %q: %w", relPath, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes target directory", relPath)
	}
	return joined, nil
}

// FinalizeTreeSummary scans an extracted staging directory, returning discovered skills,
// per-skill digests, file counts, byte counts, and the overall tree digest.
func FinalizeTreeSummary(rootDir string) (tree.Summary, error) {
	return tree.Scan(rootDir, nil)
}

// FinalizeTree scans an extracted staging directory, discovering skill names and computing
// a deterministic SHA-256 digest over all extracted files.
func FinalizeTree(rootDir string) (skills []string, fileCount int, totalBytes int64, digest string, err error) {
	sum, err := FinalizeTreeSummary(rootDir)
	if err != nil {
		return nil, 0, 0, "", err
	}
	return sum.Skills, sum.FileCount, sum.TotalBytes, sum.Digest, nil
}
