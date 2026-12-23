package exclude

import (
	"path"
	"path/filepath"
	"strings"
)

// Matcher matches relative paths against glob exclusion patterns.
type Matcher struct {
	patterns []pattern
}

type pattern struct {
	raw     string
	dirOnly bool
	hasPath bool
}

// New compiles a list of exclusion patterns.
func New(rawPatterns []string) *Matcher {
	compiled := make([]pattern, 0, len(rawPatterns))
	for _, raw := range rawPatterns {
		p := strings.TrimSpace(filepath.ToSlash(raw))
		if p == "" {
			continue
		}
		dirOnly := strings.HasSuffix(p, "/")
		p = strings.Trim(p, "/")
		if p == "" {
			continue
		}
		compiled = append(compiled, pattern{
			raw:     p,
			dirOnly: dirOnly,
			hasPath: strings.Contains(p, "/"),
		})
	}
	return &Matcher{patterns: compiled}
}

// Match reports whether relPath should be excluded.
// relPath may use OS path separators or forward slashes.
func (m *Matcher) Match(relPath string, isDir bool) bool {
	if m == nil || len(m.patterns) == 0 {
		return false
	}

	clean := strings.TrimPrefix(filepath.ToSlash(relPath), "./")
	clean = strings.Trim(clean, "/")
	if clean == "" || clean == "." {
		return false
	}

	segments := strings.Split(clean, "/")
	for _, pat := range m.patterns {
		if pat.hasPath {
			if pat.dirOnly && !isDir {
				// Also match files inside a matching directory prefix.
				if matchPrefixDir(segments, pat.raw) {
					return true
				}
				continue
			}
			if ok, _ := path.Match(pat.raw, clean); ok {
				return true
			}
			if matchPrefixDir(segments, pat.raw) {
				return true
			}
			continue
		}

		// Single-segment pattern: check every directory segment, and final segment if applicable.
		for i, seg := range segments {
			isLast := i == len(segments)-1
			if pat.dirOnly && isLast && !isDir {
				continue
			}
			if ok, _ := path.Match(pat.raw, seg); ok {
				return true
			}
		}
	}
	return false
}

func matchPrefixDir(segments []string, pat string) bool {
	for i := 1; i < len(segments); i++ {
		prefix := strings.Join(segments[:i], "/")
		if ok, _ := path.Match(pat, prefix); ok {
			return true
		}
	}
	return false
}
