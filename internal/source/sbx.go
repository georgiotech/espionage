package source

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"espionage/internal/exclude"
	"espionage/internal/model"
)

const sbxDirMissingExitCode = 44

// SbxRunner abstracts executing a tar extraction command inside an sbx sandbox.
type SbxRunner interface {
	StreamTar(ctx context.Context, binary, sandbox, remotePath string, consume func(r io.Reader) error) (stderr string, exitCode int, err error)
}

// ExecSbxRunner invokes the host sbx CLI binary via os/exec.
type ExecSbxRunner struct{}

// StreamTar runs `sbx exec <sandbox> sh -c '...' _ <remotePath>` and streams stdout to consume.
func (ExecSbxRunner) StreamTar(
	ctx context.Context,
	binary string,
	sandbox string,
	remotePath string,
	consume func(r io.Reader) error,
) (string, int, error) {
	script := fmt.Sprintf(`if [ ! -d "$1" ]; then exit %d; fi; tar -C "$1" -cf - .`, sbxDirMissingExitCode)
	cmd := exec.CommandContext(ctx, binary, "exec", sandbox, "sh", "-c", script, "_", remotePath)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", -1, fmt.Errorf("create stdout pipe for %s: %w", binary, err)
	}

	var stderrBuf limitedBuffer
	stderrBuf.limit = 16 * 1024
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return "", -1, err
	}

	consumeErr := consume(stdout)
	// Drain any remaining stdout so cmd.Wait doesn't block on a full pipe.
	_, _ = io.Copy(io.Discard, stdout)

	waitErr := cmd.Wait()
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return strings.TrimSpace(stderrBuf.String()), exitErr.ExitCode(), consumeErr
		}
		return strings.TrimSpace(stderrBuf.String()), -1, waitErr
	}

	return strings.TrimSpace(stderrBuf.String()), 0, consumeErr
}

// SbxSource scrapes skills from a configured path inside a named sbx sandbox.
type SbxSource struct {
	binary string
	runner SbxRunner
}

// NewSbx creates an SbxSource using the given sbx binary (default "sbx") and runner.
func NewSbx(binary string, runner SbxRunner) *SbxSource {
	if strings.TrimSpace(binary) == "" {
		binary = "sbx"
	}
	if runner == nil {
		runner = ExecSbxRunner{}
	}
	return &SbxSource{
		binary: binary,
		runner: runner,
	}
}

// Kind implements Source.
func (s *SbxSource) Kind() model.TargetKind {
	return model.KindSbx
}

// Extract streams a tar archive from target.Path inside target.Sandbox into destDir.
func (s *SbxSource) Extract(ctx context.Context, target model.TargetSpec, destDir string, matcher *exclude.Matcher) (model.ExtractResult, error) {
	if strings.TrimSpace(target.Sandbox) == "" {
		return model.ExtractResult{}, errors.New("sbx target missing sandbox name")
	}
	if strings.TrimSpace(target.Path) == "" {
		return model.ExtractResult{}, errors.New("sbx target missing remote path")
	}

	stderr, exitCode, err := s.runner.StreamTar(ctx, s.binary, target.Sandbox, target.Path, func(r io.Reader) error {
		return extractTarStream(ctx, r, destDir, matcher)
	})

	if errors.Is(err, exec.ErrNotFound) {
		return model.ExtractResult{}, fmt.Errorf("sbx binary %q not found in PATH: %w", s.binary, err)
	}
	if ctx.Err() != nil {
		return model.ExtractResult{}, ctx.Err()
	}

	if exitCode == sbxDirMissingExitCode {
		return model.ExtractResult{
			Found:         false,
			MissingReason: fmt.Sprintf("directory does not exist in sandbox %q: %s", target.Sandbox, target.Path),
		}, nil
	}

	if exitCode != 0 {
		reason := fmt.Sprintf("sandbox %q unreachable (exit %d)", target.Sandbox, exitCode)
		if stderr != "" {
			reason = fmt.Sprintf("%s: %s", reason, stderr)
		}
		return model.ExtractResult{
			Found:         false,
			MissingReason: reason,
		}, nil
	}

	if err != nil {
		return model.ExtractResult{}, fmt.Errorf("extract tar from sandbox %q: %w", target.Sandbox, err)
	}

	sum, err := FinalizeTreeSummary(destDir)
	if err != nil {
		return model.ExtractResult{}, fmt.Errorf("finalize extracted sbx tree: %w", err)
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

func extractTarStream(ctx context.Context, r io.Reader, destRoot string, matcher *exclude.Matcher) error {
	tr := tar.NewReader(r)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read tar header: %w", err)
		}

		cleanName := strings.TrimPrefix(filepath.ToSlash(hdr.Name), "./")
		cleanName = strings.Trim(cleanName, "/")
		if cleanName == "" || cleanName == "." {
			continue
		}

		isDir := hdr.Typeflag == tar.TypeDir
		if matcher.Match(cleanName, isDir) {
			continue
		}

		dstPath, err := SafeJoin(destRoot, cleanName)
		if err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				return fmt.Errorf("create dir %q: %w", dstPath, err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
				return fmt.Errorf("create parent dir for %q: %w", dstPath, err)
			}
			safePerm := (os.FileMode(hdr.Mode) & 0o777) | 0o600
			out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, safePerm)
			if err != nil {
				return fmt.Errorf("create %q: %w", dstPath, err)
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return fmt.Errorf("write %q: %w", dstPath, copyErr)
			}
			if closeErr != nil {
				return fmt.Errorf("close %q: %w", dstPath, closeErr)
			}
		default:
			// Ignore symlinks, hardlinks, FIFOs, and device nodes from sandboxes for safety.
			continue
		}
	}
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len() < l.limit {
		remaining := l.limit - l.buf.Len()
		if len(p) > remaining {
			_, _ = l.buf.Write(p[:remaining])
		} else {
			_, _ = l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	return l.buf.String()
}
