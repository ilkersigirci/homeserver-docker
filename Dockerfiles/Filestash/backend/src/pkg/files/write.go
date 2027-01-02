package files

import (
	"context"
	"io"
)

// AtomicSaver commits Save only on EOF and can also require a new destination.
type AtomicSaver interface {
	SaveAtomic(context.Context, string, io.Reader, bool) error
}
