package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"espionage/internal/exclude"
	"espionage/internal/model"
	"espionage/internal/sink"
	"espionage/internal/source"
)

type mockSbxRunner struct {
	payload []byte
}

func (m mockSbxRunner) StreamTar(_ context.Context, _, _, _ string, consume func(r io.Reader) error) (string, int, error) {
	return "", 0, consume(bytes.NewReader(m.payload))
}

func TestEngineSyncOnceHostAndSbx(t *testing.T) {
	hostSrc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(hostSrc, "agy-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostSrc, "agy-skill", "SKILL.md"), []byte("# agy\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	body := []byte("# hermes\n")
	if err := tw.WriteHeader(&tar.Header{
		Name:     "hermes-skill/SKILL.md",
		Mode:     0o644,
		Size:     int64(len(body)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	outDir := t.TempDir()
	dirSink, err := sink.NewDir(outDir, filepath.Join(outDir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := New(
		[]source.Source{
			source.NewHost(),
			source.NewSbx("sbx", mockSbxRunner{payload: tarBuf.Bytes()}),
		},
		dirSink,
		exclude.New([]string{".git"}),
		logger,
	)

	targets := []model.TargetSpec{
		{ID: "host/agy-global", Kind: model.KindHost, Name: "agy-global", Path: hostSrc},
		{ID: "sbx/hermes-1/default", Kind: model.KindSbx, Name: "hermes-1-default", Sandbox: "hermes-1", Profile: "default", Path: "/home/agent/.hermes/skills/"},
	}

	outcomes, err := eng.SyncOnce(context.Background(), targets, false)
	if err != nil {
		t.Fatalf("SyncOnce failed: %v", err)
	}
	if len(outcomes) != 2 {
		t.Fatalf("expected 2 outcomes, got %d", len(outcomes))
	}
	for _, o := range outcomes {
		if o.Status != "synced" {
			t.Errorf("target %s status = %q, want synced", o.Target.ID, o.Status)
		}
	}

	if _, err := os.Stat(filepath.Join(outDir, "host", "agy-global", "agy-skill", "SKILL.md")); err != nil {
		t.Errorf("missing scraped host skill: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "sbx", "hermes-1", "default", "hermes-skill", "SKILL.md")); err != nil {
		t.Errorf("missing scraped sbx skill: %v", err)
	}
}

func TestEngineRunDaemonStopsOnCancel(t *testing.T) {
	outDir := t.TempDir()
	dirSink, err := sink.NewDir(outDir, filepath.Join(outDir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := New([]source.Source{source.NewHost()}, dirSink, exclude.New(nil), logger)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	targets := []model.TargetSpec{
		{ID: "host/missing", Kind: model.KindHost, Name: "missing", Path: filepath.Join(t.TempDir(), "nope")},
	}
	if err := eng.RunDaemon(ctx, 15*time.Millisecond, targets, false); err != nil {
		t.Fatalf("RunDaemon returned error: %v", err)
	}
}
