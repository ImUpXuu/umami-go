package queries

import (
	"bytes"
	"compress/gzip"
	"io"
)

type ioReadCloser interface {
	io.Reader
	Close() error
}

func newGzipReader(data []byte) (ioReadCloser, error) {
	return gzip.NewReader(bytes.NewReader(data))
}
