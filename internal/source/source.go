package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"espionage/internal/exclude"
	"espionage/internal/model"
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

// FinalizeTree scans an extracted staging directory, discovering skill names and computing
// a deterministic SHA-256 digest over all extracted files.
func FinalizeTree(rootDir string) (skills []string, fileCount int, totalBytes int64, digest string, err error) {
	hasher := sha256.New()
	skillSet := make(map[string]struct{})
	topDirs := make(map[string]struct{})

	walkErr := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == rootDir {
			return nil
		}
		rel, err := filepath.Rel(rootDir, p)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)

		if d.IsDir() {
			if !strings.Contains(slashRel, "/") {
				topDirs[slashRel] = struct{}{}
			}
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		if strings.EqualFold(d.Name(), "SKILL.md") {
			dir := filepath.ToSlash(filepath.Dir(rel))
			skillSet[dir] = struct{}{}
		}

		fileCount++
		totalBytes += info.Size()

		// Hash relative path, permission bits, size, and contents in lexical order.
		_, _ = io.WriteString(hasher, slashRel)
		_, _ = hasher.Write([]byte{0})
		_, _ = io.WriteString(hasher, strconv.FormatUint(uint64(info.Mode().Perm()), 8))
		_, _ = hasher.Write([]byte{0})
		_, _ = io.WriteString(hasher, strconv.FormatInt(info.Size(), 10))
		_, _ = hasher.Write([]byte{0})

		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(hasher, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		_, _ = hasher.Write([]byte{0})
		return nil
	})
	if walkErr != nil {
		return nil, 0, 0, "", walkErr
	}

	if len(skillSet) > 0 {
		skills = make([]string, 0, len(skillSet))
		for s := range skillSet {
			skills = append(skills, s)
		}
	} else if len(topDirs) > 0 {
		skills = make([]string, 0, len(topDirs))
		for s := range topDirs {
			skills = append(skills, s)
		}
	}
	sort.Strings(skills)

	return skills, fileCount, totalBytes, hex.EncodeToString(hasher.Sum(nil)), nil
}
