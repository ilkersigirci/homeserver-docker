package files

import (
	"io"
	"net/http"
	"strings"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
)

// Content hooks need the original, e.g. to sanitize SVGs. Defer opening it
// until a hook reads it so ordinary range requests need just one storage GET.
type rangeBackend interface {
	core.IBackend
	CatRange(path, value string) (io.ReadCloser, string, int64, error)
}

type rangeFile struct {
	backend rangeBackend
	path    string
	value   string
	body    io.ReadCloser
}

func remoteRange(b core.IBackend, path string, req *http.Request) *rangeFile {
	source, ok := b.(rangeBackend)
	if !ok || req.Method != http.MethodGet {
		return nil
	}
	// Filestash serves only the first interval of a multi-range request.
	value, _, _ := strings.Cut(req.Header.Get("Range"), ",")
	if !strings.HasPrefix(value, "bytes=") || req.URL.Query().Get("thumbnail") == "true" {
		return nil
	}
	return &rangeFile{backend: source, path: path, value: value}
}

func (f *rangeFile) Read(p []byte) (int, error) {
	if f.body == nil {
		body, err := f.backend.Cat(f.path)
		if err != nil {
			return 0, err
		}
		f.body = body
	}
	return f.body.Read(p)
}

func (f *rangeFile) Close() error {
	body := f.body
	f.body = http.NoBody
	if body != nil {
		return body.Close()
	}
	return nil
}
