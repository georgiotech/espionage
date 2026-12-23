package source

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"espionage/internal/exclude"
	"espionage/internal/model"
)

func TestHostSourceExtract(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	// Create a normal skill, an excluded file, and a symlinked skill.
	skillDir := filepath.Join(srcDir, "alpha")
	if err := os.MkdirAll(filepath.Join(skillDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "junk.pyc"), []byte("binary"), 0o644); err != nil {
		t.Fatal(err)
	}

	linkedRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(linkedRoot, "SKILL.md"), []byte("# beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkedRoot, filepath.Join(srcDir, "beta")); err != nil {
		t.Fatal(err)
	}
	// Broken symlink should be ignored gracefully.
	if err := os.Symlink(filepath.Join(srcDir, "does-not-exist"), filepath.Join(srcDir, "broken")); err != nil {
		t.Fatal(err)
	}

	hs := NewHost()
	res, err := hs.Extract(context.Background(), model.TargetSpec{
		ID:   "host/test",
		Kind: model.KindHost,
		Path: srcDir,
	}, dstDir, exclude.New([]string{".git", "*.pyc"}))
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if !res.Found {
		t.Fatal("expected Found=true")
	}
	if res.FileCount != 2 {
		t.Fatalf("expected 2 files, got %d", res.FileCount)
	}
	if len(res.Skills) != 2 || res.Skills[0] != "alpha" || res.Skills[1] != "beta" {
		t.Errorf("unexpected skills: %v", res.Skills)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "alpha", ".git")); !os.IsNotExist(err) {
		t.Errorf("expected .git to be excluded")
	}
}

func TestHostSourceMissingDir(t *testing.T) {
	hs := NewHost()
	res, err := hs.Extract(context.Background(), model.TargetSpec{
		ID:   "host/missing",
		Kind: model.KindHost,
		Path: filepath.Join(t.TempDir(), "nonexistent"),
	}, t.TempDir(), exclude.New(nil))
	if err != nil {
		t.Fatalf("unexpected error for missing dir: %v", err)
	}
	if res.Found {
		t.Fatal("expected Found=false for missing dir")
	}
}

type fakeSbxRunner struct {
	tarBytes []byte
	stderr   string
	exitCode int
	err      error
}

func (f fakeSbxRunner) StreamTar(_ context.Context, _, _, _ string, consume func(r io.Reader) error) (string, int, error) {
	cErr := consume(bytes.NewReader(f.tarBytes))
	if f.err != nil {
		return f.stderr, f.exitCode, f.err
	}
	return f.stderr, f.exitCode, cErr
}

func buildTar(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, content := range files {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSbxSourceExtract(t *testing.T) {
	tarData := buildTar(t, map[string]string{
		"./web-search/SKILL.md":    "# web-search\n",
		"./web-search/helper.py":   "print('ok')\n",
		"./web-search/helper.pyc":  "ignored",
		"./.git/config":            "ignored",
	})

	src := NewSbx("sbx", fakeSbxRunner{tarBytes: tarData, exitCode: 0})
	dstDir := t.TempDir()
	res, err := src.Extract(context.Background(), model.TargetSpec{
		ID:      "sbx/hermes-1/default",
		Kind:    model.KindSbx,
		Sandbox: "hermes-1",
		Path:    "/home/agent/.hermes/skills/",
	}, dstDir, exclude.New([]string{".git", "*.pyc"}))
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if !res.Found {
		t.Fatal("expected Found=true")
	}
	if res.FileCount != 2 {
		t.Fatalf("expected 2 files, got %d", res.FileCount)
	}
	if len(res.Skills) != 1 || res.Skills[0] != "web-search" {
		t.Errorf("unexpected skills: %v", res.Skills)
	}
}

func TestSbxSourceRejectsTarSlip(t *testing.T) {
	tarData := buildTar(t, map[string]string{
		"../escape.txt": "bad",
	})

	src := NewSbx("sbx", fakeSbxRunner{tarBytes: tarData, exitCode: 0})
	_, err := src.Extract(context.Background(), model.TargetSpec{
		ID:      "sbx/hermes-1/default",
		Kind:    model.KindSbx,
		Sandbox: "hermes-1",
		Path:    "/home/agent/.hermes/skills/",
	}, t.TempDir(), exclude.New(nil))
	if err == nil || !strings.Contains(err.Error(), "unsafe relative path") {
		t.Fatalf("expected unsafe path error, got %v", err)
	}
}

func TestSbxSourceMissingAndUnreachable(t *testing.T) {
	srcMissing := NewSbx("sbx", fakeSbxRunner{exitCode: sbxDirMissingExitCode})
	res, err := srcMissing.Extract(context.Background(), model.TargetSpec{
		ID:      "sbx/hermes-1/default",
		Kind:    model.KindSbx,
		Sandbox: "hermes-1",
		Path:    "/home/agent/.hermes/skills/",
	}, t.TempDir(), exclude.New(nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Found {
		t.Fatal("expected Found=false when remote dir is missing")
	}

	srcDown := NewSbx("sbx", fakeSbxRunner{exitCode: 1, stderr: "sandbox not found"})
	res, err = srcDown.Extract(context.Background(), model.TargetSpec{
		ID:      "sbx/hermes-1/default",
		Kind:    model.KindSbx,
		Sandbox: "hermes-1",
		Path:    "/home/agent/.hermes/skills/",
	}, t.TempDir(), exclude.New(nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Found || !strings.Contains(res.MissingReason, "sandbox not found") {
		t.Fatalf("expected missing reason with stderr, got %+v", res)
	}
}
