package exclude

import "testing"

func TestMatcher(t *testing.T) {
	m := New([]string{".git", "__pycache__", "*.pyc", ".DS_Store", "tmp/", "nested/secret"})

	cases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{".git", true, true},
		{".git/config", false, true},
		{"my-skill/.git/HEAD", false, true},
		{"my-skill/scripts/__pycache__/util.cpython-312.pyc", false, true},
		{"my-skill/foo.pyc", false, true},
		{"my-skill/.DS_Store", false, true},
		{"tmp", true, true},
		{"tmp", false, false},
		{"tmp/file.txt", false, true},
		{"nested/secret", false, true},
		{"nested/secret/key.txt", false, true},
		{"my-skill/SKILL.md", false, false},
		{"my-skill/scripts/run.sh", false, false},
	}

	for _, tc := range cases {
		if got := m.Match(tc.path, tc.isDir); got != tc.want {
			t.Errorf("Match(%q, isDir=%v) = %v, want %v", tc.path, tc.isDir, got, tc.want)
		}
	}
}
