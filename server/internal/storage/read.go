package storage

import (
	"context"
	"errors"
	"io"
)

var ErrObjectNotFound = errors.New("storage object not found")

// OpenFile keeps bucket credentials and URLs inside the service. The caller
// supplies an already authorized object key and closes the returned stream.
func OpenFile(ctx context.Context, objectName string) (io.ReadSeekCloser, int64, error) {
	bucket := activeBucket.Load()
	if bucket == nil {
		return nil, 0, errNotInitialized
	}
	return bucket.OpenFile(ctx, objectName)
}

func (bucket *Bucket) OpenFile(ctx context.Context, objectName string) (io.ReadSeekCloser, int64, error) {
	return bucket.store.open(ctx, objectName)
}
