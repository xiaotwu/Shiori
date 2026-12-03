package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

const defaultBucket = "openjam"

// objectStore is one place objects live: an S3-compatible bucket or a
// directory on the server's own disk.
type objectStore interface {
	put(ctx context.Context, key string, reader io.Reader, size int64, contentType string) error
	open(ctx context.Context, key string) (io.ReadSeekCloser, int64, error)
	remove(ctx context.Context, key string) error
	list(ctx context.Context, prefix string) ([]string, error)
	presign(ctx context.Context, key string, expiry time.Duration) (string, error)
}

// Bucket is the object store the server reads and writes.
type Bucket struct {
	store objectStore
}

var activeBucket atomic.Pointer[Bucket]

var errNotInitialized = errors.New("storage not initialized")

type s3Store struct {
	client *minio.Client
	name   string
}

func Init(endpoint, accessKey, secretKey string, useSSL bool) error {
	return InitWithBucket(endpoint, accessKey, secretKey, useSSL, defaultBucket)
}

func newS3Store(endpoint, accessKey, secretKey string, useSSL bool, bucket string) (*s3Store, error) {
	if bucket == "" {
		bucket = defaultBucket
	}

	candidate, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: useSSL,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create MinIO client: %w", err)
	}
	return &s3Store{client: candidate, name: bucket}, nil
}

func InitWithBucket(endpoint, accessKey, secretKey string, useSSL bool, bucket string) error {
	target, err := newS3Store(endpoint, accessKey, secretKey, useSSL, bucket)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	exists, err := target.client.BucketExists(ctx, target.name)
	if err != nil {
		return fmt.Errorf("failed to check bucket: %w", err)
	}

	if !exists {
		if err := target.client.MakeBucket(ctx, target.name, minio.MakeBucketOptions{}); err != nil {
			switch minio.ToErrorResponse(err).Code {
			case "BucketAlreadyOwnedByYou", "BucketAlreadyExists":
				exists, checkErr := target.client.BucketExists(ctx, target.name)
				if checkErr != nil || !exists {
					return fmt.Errorf("failed to confirm existing bucket after create: %w", err)
				}
			default:
				return fmt.Errorf("failed to create bucket: %w", err)
			}
		}
	}

	activeBucket.Store(&Bucket{store: target})
	return nil
}

// OpenExistingBucket checks read access without creating a bucket or objects.
func OpenExistingBucket(ctx context.Context, endpoint, accessKey, secretKey string, useSSL bool, bucket string) (*Bucket, error) {
	target, err := newS3Store(endpoint, accessKey, secretKey, useSSL, bucket)
	if err != nil {
		return nil, err
	}
	exists, err := target.client.BucketExists(ctx, target.name)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("configured object bucket is missing")
	}
	listCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// One listed key (or none) proves read access; cancel stops the listing.
	if item, ok := <-target.client.ListObjects(listCtx, target.name, minio.ListObjectsOptions{MaxKeys: 1}); ok && item.Err != nil {
		return nil, item.Err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &Bucket{store: target}, nil
}

func IsInitialized() bool {
	return activeBucket.Load() != nil
}

func UploadFile(ctx context.Context, objectName string, reader io.Reader, size int64, contentType string) (string, error) {
	bucket := activeBucket.Load()
	if bucket == nil {
		return "", errNotInitialized
	}
	if err := bucket.store.put(ctx, objectName, reader, size, contentType); err != nil {
		return "", fmt.Errorf("failed to upload file: %w", err)
	}
	return objectName, nil
}

// GetPresignedURL returns a short-lived download link for one object. For
// S3 storage it points at the bucket; for local storage it is a signed path
// on this server.
func GetPresignedURL(ctx context.Context, objectName string, expiry time.Duration) (string, error) {
	bucket := activeBucket.Load()
	if bucket == nil {
		return "", errNotInitialized
	}
	url, err := bucket.store.presign(ctx, objectName, expiry)
	if err != nil {
		return "", fmt.Errorf("failed to get presigned URL: %w", err)
	}
	return url, nil
}

func DeleteFile(ctx context.Context, objectName string) error {
	bucket := activeBucket.Load()
	if bucket == nil {
		return errNotInitialized
	}
	return bucket.store.remove(ctx, objectName)
}

func ListFiles(ctx context.Context, prefix string) ([]string, error) {
	bucket := activeBucket.Load()
	if bucket == nil {
		return nil, errNotInitialized
	}
	return bucket.store.list(ctx, prefix)
}

func (s *s3Store) put(ctx context.Context, key string, reader io.Reader, size int64, contentType string) error {
	_, err := s.client.PutObject(ctx, s.name, key, reader, size, minio.PutObjectOptions{ContentType: contentType})
	return err
}

func (s *s3Store) open(ctx context.Context, key string) (io.ReadSeekCloser, int64, error) {
	object, err := s.client.GetObject(ctx, s.name, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, fmt.Errorf("open storage object: %w", err)
	}
	info, err := object.Stat()
	if err != nil {
		_ = object.Close()
		if response := minio.ToErrorResponse(err); response.Code == "NoSuchKey" || response.Code == "NotFound" {
			return nil, 0, ErrObjectNotFound
		}
		return nil, 0, fmt.Errorf("stat storage object: %w", err)
	}
	return object, info.Size, nil
}

func (s *s3Store) remove(ctx context.Context, key string) error {
	return s.client.RemoveObject(ctx, s.name, key, minio.RemoveObjectOptions{})
}

func (s *s3Store) list(ctx context.Context, prefix string) ([]string, error) {
	var files []string
	for object := range s.client.ListObjects(ctx, s.name, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if object.Err != nil {
			return nil, object.Err
		}
		files = append(files, object.Key)
	}
	return files, nil
}

func (s *s3Store) presign(ctx context.Context, key string, expiry time.Duration) (string, error) {
	url, err := s.client.PresignedGetObject(ctx, s.name, key, expiry, nil)
	if err != nil {
		return "", err
	}
	return url.String(), nil
}
