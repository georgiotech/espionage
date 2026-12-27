package tree

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"espionage/internal/model"
)

func TestScanPerSkillDigestsAndDiff(t *testing.T) {
	dir1 := t.TempDir()
	writeFile(t, filepath.Join(dir1, "alpha", "SKILL.md"), "# alpha v1\n")
	writeFile(t, filepath.Join(dir1, "alpha", "helper.sh"), "#!/bin/sh\necho hi\n")
	writeFile(t, filepath.Join(dir1, "beta", "SKILL.md"), "# beta v1\n")
	writeFile(t, filepath.Join(dir1, "nested", "gamma", "SKILL.md"), "# gamma v1\n")

	sum1, err := Scan(dir1, nil)
	if err != nil {
		t.Fatalf("Scan dir1 failed: %v", err)
	}
	wantSkills1 := []string{"alpha", "beta", "nested/gamma"}
	if !reflect.DeepEqual(sum1.Skills, wantSkills1) {
		t.Fatalf("sum1.Skills = %v, want %v", sum1.Skills, wantSkills1)
	}
	for _, s := range wantSkills1 {
		if sum1.SkillDigests[s] == "" {
			t.Fatalf("missing digest for skill %q", s)
		}
	}

	// Second snapshot: alpha modified, beta removed, nested/gamma unchanged, delta added.
	dir2 := t.TempDir()
	writeFile(t, filepath.Join(dir2, "alpha", "SKILL.md"), "# alpha v2\n")
	writeFile(t, filepath.Join(dir2, "alpha", "helper.sh"), "#!/bin/sh\necho hi\n")
	writeFile(t, filepath.Join(dir2, "nested", "gamma", "SKILL.md"), "# gamma v1\n")
	writeFile(t, filepath.Join(dir2, "delta", "SKILL.md"), "# delta v1\n")

	sum2, err := Scan(dir2, nil)
	if err != nil {
		t.Fatalf("Scan dir2 failed: %v", err)
	}
	if sum1.SkillDigests["nested/gamma"] != sum2.SkillDigests["nested/gamma"] {
		t.Fatalf("expected unchanged skill nested/gamma digest to match")
	}
	if sum1.SkillDigests["alpha"] == sum2.SkillDigests["alpha"] {
		t.Fatalf("expected modified skill alpha digest to differ")
	}

	changes := model.DiffSkills(sum1.SkillDigests, sum2.SkillDigests, sum1.Skills, sum2.Skills)
	want := model.SkillChanges{
		Added:    []string{"delta"},
		Modified: []string{"alpha"},
		Removed:  []string{"beta"},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Fatalf("DiffSkills = %+v, want %+v", changes, want)
	}
}

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
