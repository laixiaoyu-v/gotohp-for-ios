package core

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"hash"
	"io"
	"os"
	"sync/atomic"
	"time"
)

// UploadSource is a file or a resource that can be read again for hashing,
// uploading, and retries. For a resource, Path is a label, not a file path.
type UploadSource struct {
	Path    string
	TakenAt time.Time
	Open    func(context.Context) (io.ReadCloser, error) // nil for local files
}

// UploadAsset contains one original or the two components of a Live Photo.
type UploadAsset struct {
	Original    UploadSource
	PairedVideo *UploadSource
}

func (asset UploadAsset) paths() []string {
	if asset.PairedVideo != nil {
		return []string{asset.Original.Path, asset.PairedVideo.Path}
	}
	return []string{asset.Original.Path}
}

func (source UploadSource) open(ctx context.Context) (io.ReadCloser, error) {
	if source.Open != nil {
		return source.Open(ctx)
	}
	return os.Open(source.Path)
}

type preparedUploadSource struct {
	UploadSource
	size      int64
	sha1      []byte
	timestamp time.Time
}

func (source UploadSource) uploadTimestamp(dateFromFilename bool) (time.Time, error) {
	timestamp := source.TakenAt
	if source.Open == nil {
		info, err := os.Stat(source.Path)
		if err != nil {
			return time.Time{}, err
		}
		timestamp = info.ModTime()
	}
	if dateFromFilename {
		if parsed, ok := parseTimestampFromFilename(source.Path); ok {
			timestamp = parsed
		}
	}
	return timestamp, nil
}

func (source UploadSource) prepare(ctx context.Context, dateFromFilename bool) (preparedUploadSource, error) {
	timestamp, err := source.uploadTimestamp(dateFromFilename)
	if err != nil {
		return preparedUploadSource{}, err
	}
	reader, err := source.open(ctx)
	if err != nil {
		return preparedUploadSource{}, err
	}
	defer func() { _ = reader.Close() }()

	// PhotoKit doesn't expose the byte length. Count it during the same pass
	// that calculates the hash required to open a Google Photos upload session.
	hash, size, err := hashUploadReader(ctx, reader)
	if err != nil {
		return preparedUploadSource{}, err
	}
	return preparedUploadSource{UploadSource: source, size: size, sha1: hash, timestamp: timestamp}, nil
}

var errOriginalResourceChanged = errors.New("original resource changed after hashing")

// A streamed resource is opened again after hashing. Don't commit an upload
// if it changed between reads or PhotoKit couldn't finish the second read.
type verifiedUploadReader struct {
	reader    io.Reader
	remaining int64
	expected  []byte
	hash      hash.Hash
	complete  atomic.Bool
}

func newVerifiedUploadReader(reader io.Reader, size int64, sum []byte) *verifiedUploadReader {
	return &verifiedUploadReader{reader: reader, remaining: size, expected: sum, hash: sha1.New()}
}

func (r *verifiedUploadReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.remaining -= int64(n)
	if r.remaining < 0 {
		return 0, errOriginalResourceChanged
	}
	_, _ = r.hash.Write(p[:n])
	if err == io.EOF {
		if r.remaining != 0 || !bytes.Equal(r.hash.Sum(nil), r.expected) {
			return n, errOriginalResourceChanged
		}
		r.complete.Store(true)
	}
	return n, err
}
