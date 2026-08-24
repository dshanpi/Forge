package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

type Store struct{ Root string }

type IngestResult struct {
	Path   string
	SHA256 string
	Size   int64
}

func (s Store) Ingest(ctx context.Context, projectID, artifactID, sourcePath string) (IngestResult, error) {
	if !safeID.MatchString(projectID) || !safeID.MatchString(artifactID) {
		return IngestResult{}, errors.New("unsafe project or artifact ID")
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		return IngestResult{}, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return IngestResult{}, err
	}
	if !info.Mode().IsRegular() {
		return IngestResult{}, errors.New("artifact source must be a regular file")
	}
	root, err := filepath.Abs(s.Root)
	if err != nil {
		return IngestResult{}, err
	}
	dir := filepath.Join(root, projectID, artifactID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return IngestResult{}, err
	}
	target := filepath.Join(dir, filepath.Base(sourcePath))
	temp, err := os.CreateTemp(dir, ".ingest-*")
	if err != nil {
		return IngestResult{}, err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(temp, hash), &contextReader{ctx: ctx, r: source})
	closeErr := temp.Close()
	if copyErr != nil {
		return IngestResult{}, copyErr
	}
	if closeErr != nil {
		return IngestResult{}, closeErr
	}
	if err := os.Chmod(tempName, 0o600); err != nil {
		return IngestResult{}, err
	}
	if _, err := os.Stat(target); err == nil {
		return IngestResult{}, fmt.Errorf("artifact target already exists")
	}
	if err := os.Rename(tempName, target); err != nil {
		return IngestResult{}, err
	}
	return IngestResult{Path: target, SHA256: hex.EncodeToString(hash.Sum(nil)), Size: written}, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	default:
		return r.r.Read(p)
	}
}
