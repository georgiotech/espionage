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

// Summary holds discovered skill names, per-skill digests, counts, and a deterministic SHA-256 tree digest.
type Summary struct {
	Skills       []string
	SkillDigests map[string]string
	FileCount    int
	TotalBytes   int64
	Digest       string
}

type fileRecord struct {
	slashRel string
	normMode uint64
	size     int64
	fileHash string
}

// Scan walks rootDir in deterministic lexical order, applying matcher exclusions (if non-nil),
// discovering skill directories, and computing deterministic SHA-256 digests over regular files
// both for the entire tree and per discovered skill.
func Scan(rootDir string, matcher *exclude.Matcher) (Summary, error) {
	hasher := sha256.New()
	skillSet := make(map[string]struct{})
	topDirs := make(map[string]struct{})
	var files []fileRecord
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
		fileHasher := sha256.New()
		_, copyErr := io.Copy(io.MultiWriter(hasher, fileHasher), f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		_, _ = hasher.Write([]byte{0})

		files = append(files, fileRecord{
			slashRel: slashRel,
			normMode: normMode,
			size:     info.Size(),
			fileHash: hex.EncodeToString(fileHasher.Sum(nil)),
		})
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

	var skillDigests map[string]string
	if len(skills) > 0 {
		skillDigests = computeSkillDigests(skills, files)
	}

	return Summary{
		Skills:       skills,
		SkillDigests: skillDigests,
		FileCount:    fileCount,
		TotalBytes:   totalBytes,
		Digest:       hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

func computeSkillDigests(skills []string, files []fileRecord) map[string]string {
	hashers := make(map[string]io.Writer, len(skills))
	rawHashers := make(map[string]hashState, len(skills))
	hasRootSkill := false
	for _, s := range skills {
		if s == "." {
			hasRootSkill = true
		}
		h := sha256.New()
		hashers[s] = h
		rawHashers[s] = h
	}

	for _, rec := range files {
		owner := owningSkill(rec.slashRel, skills, hasRootSkill)
		if owner == "" {
			continue
		}
		w := hashers[owner]
		_, _ = io.WriteString(w, rec.slashRel)
		_, _ = w.Write([]byte{0})
		_, _ = io.WriteString(w, strconv.FormatUint(rec.normMode, 8))
		_, _ = w.Write([]byte{0})
		_, _ = io.WriteString(w, strconv.FormatInt(rec.size, 10))
		_, _ = w.Write([]byte{0})
		_, _ = io.WriteString(w, rec.fileHash)
		_, _ = w.Write([]byte{0})
	}

	digests := make(map[string]string, len(skills))
	for _, s := range skills {
		digests[s] = hex.EncodeToString(rawHashers[s].Sum(nil))
	}
	return digests
}

type hashState interface {
	Sum(b []byte) []byte
}

func owningSkill(slashRel string, skills []string, hasRootSkill bool) string {
	best := ""
	for _, s := range skills {
		if s == "." {
			continue
		}
		if slashRel == s || strings.HasPrefix(slashRel, s+"/") {
			if len(s) > len(best) {
				best = s
			}
		}
	}
	if best != "" {
		return best
	}
	if hasRootSkill {
		return "."
	}
	return ""
}
