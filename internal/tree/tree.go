package tree

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"espionage/internal/exclude"
)

// Summary holds discovered skill names, counts, and a deterministic SHA-256 tree digest.
type Summary struct {
	Skills     []string
	FileCount  int
	TotalBytes int64
	Digest     string
}

// Scan walks rootDir in deterministic lexical order, applying matcher exclusions (if non-nil),
// discovering skill directories, and computing a deterministic SHA-256 digest over regular files.
func Scan(rootDir string, matcher *exclude.Matcher) (Summary, error) {
	hasher := sha256.New()
	skillSet := make(map[string]struct{})
	topDirs := make(map[string]struct{})
	var fileCount int
	var totalBytes int64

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

		if matcher != nil && matcher.Match(slashRel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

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

		// Normalize permissions to git-equivalent mode (0755 executable vs 0644 regular)
		// so host umask differences don't cause false diffs against git archive trees.
		normMode := uint64(0o644)
		if info.Mode().Perm()&0o111 != 0 {
			normMode = 0o755
		}

		_, _ = io.WriteString(hasher, slashRel)
		_, _ = hasher.Write([]byte{0})
		_, _ = io.WriteString(hasher, strconv.FormatUint(normMode, 8))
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
		return Summary{}, walkErr
	}

	var skills []string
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

	return Summary{
		Skills:     skills,
		FileCount:  fileCount,
		TotalBytes: totalBytes,
		Digest:     hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}
