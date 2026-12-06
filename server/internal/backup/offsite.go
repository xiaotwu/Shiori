package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/xiaotwu/shiori/server/internal/config"
)

// OffsiteConfig says where encrypted copies of built-in backups go: a bucket
// in S3-compatible storage such as Backblaze B2. Shiori encrypts each copy
// with age before it leaves the machine, so the bucket only ever holds
// ciphertext and the private key stays with the people who restore.
type OffsiteConfig struct {
	Endpoint        string // host[:port]
	Secure          bool
	Region          string
	Bucket          string
	Prefix          string
	AccessKeyID     string
	SecretAccessKey string
	Recipients      []age.Recipient
	Keep            int   // copies to keep in the bucket
	Limit           int64 // bytes the bucket may hold, all versions included
}

const (
	defaultOffsiteKeep  = 7
	defaultOffsiteLimit = 9_000_000_000 // under Backblaze B2's 10 GB free storage
	offsiteSuffix       = ".age"
	offsitePartSize     = 16 << 20
	offsiteRetry        = time.Hour
)

var offsiteNamePattern = regexp.MustCompile(`^shiori-[0-9A-Za-z-]+\.tar\.gz\.age$`)

// LoadOffsite reads the SHIORI_OFFSITE_* settings. It returns nil when
// SHIORI_OFFSITE_ENDPOINT is not set.
func LoadOffsite() (*OffsiteConfig, error) {
	raw := strings.TrimSpace(config.Env("SHIORI_OFFSITE_ENDPOINT"))
	if raw == "" {
		return nil, nil
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Host == "" || (endpoint.Path != "" && endpoint.Path != "/") || (endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		return nil, errors.New("SHIORI_OFFSITE_ENDPOINT must be a host name such as s3.us-east-005.backblazeb2.com")
	}
	out := &OffsiteConfig{
		Endpoint:    endpoint.Host,
		Secure:      endpoint.Scheme == "https",
		Region:      strings.TrimSpace(config.Env("SHIORI_OFFSITE_REGION")),
		Bucket:      strings.TrimSpace(config.Env("SHIORI_OFFSITE_BUCKET")),
		Prefix:      strings.TrimSpace(config.Env("SHIORI_OFFSITE_PREFIX")),
		AccessKeyID: strings.TrimSpace(config.Env("SHIORI_OFFSITE_ACCESS_KEY_ID")),
		Keep:        defaultOffsiteKeep,
		Limit:       defaultOffsiteLimit,
	}
	if out.Region == "" {
		out.Region = b2Region(out.Endpoint)
	}
	if out.Bucket == "" {
		return nil, errors.New("set SHIORI_OFFSITE_BUCKET to the bucket for offsite copies")
	}
	if out.Prefix == "" {
		out.Prefix = "shiori/"
	}
	if !strings.HasSuffix(out.Prefix, "/") || strings.HasPrefix(out.Prefix, "/") || strings.Contains(out.Prefix, "..") {
		return nil, errors.New("SHIORI_OFFSITE_PREFIX must be a folder name ending in /, such as shiori/")
	}
	out.SecretAccessKey = strings.TrimSpace(config.Env("SHIORI_OFFSITE_SECRET_ACCESS_KEY"))
	if file := config.Env("SHIORI_OFFSITE_SECRET_ACCESS_KEY_FILE"); file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read SHIORI_OFFSITE_SECRET_ACCESS_KEY_FILE: %w", err)
		}
		out.SecretAccessKey = strings.TrimSpace(string(data))
	}
	if out.AccessKeyID == "" || out.SecretAccessKey == "" {
		return nil, errors.New("set SHIORI_OFFSITE_ACCESS_KEY_ID and SHIORI_OFFSITE_SECRET_ACCESS_KEY (or _FILE) for offsite copies")
	}
	recipients := strings.TrimSpace(config.Env("SHIORI_OFFSITE_RECIPIENTS"))
	if recipients == "" {
		return nil, errors.New("set SHIORI_OFFSITE_RECIPIENTS to the age public key (age1pq1…) that offsite copies are encrypted to")
	}
	if out.Recipients, err = age.ParsePostQuantumRecipients(strings.NewReader(strings.Join(strings.Fields(strings.ReplaceAll(recipients, ",", " ")), "\n"))); err != nil {
		return nil, errors.New("SHIORI_OFFSITE_RECIPIENTS must hold age post-quantum public keys (age1pq1…), from age-keygen -pq")
	}
	if raw := strings.TrimSpace(config.Env("SHIORI_OFFSITE_KEEP")); raw != "" {
		keep, err := strconv.Atoi(raw)
		if err != nil || keep < 1 || keep > 365 {
			return nil, errors.New("SHIORI_OFFSITE_KEEP must be between 1 and 365")
		}
		out.Keep = keep
	}
	if raw := strings.TrimSpace(config.Env("SHIORI_OFFSITE_LIMIT")); raw != "" {
		limit, err := ParseBytes(raw)
		if err != nil || limit < 1<<20 {
			return nil, errors.New("SHIORI_OFFSITE_LIMIT must be a size of at least 1MB, such as 9GB")
		}
		out.Limit = limit
	}
	return out, nil
}

// b2Region reads the region out of a Backblaze B2 S3 endpoint.
func b2Region(host string) string {
	name, _, _ := strings.Cut(host, ":")
	if region, ok := strings.CutPrefix(name, "s3."); ok {
		if region, ok := strings.CutSuffix(region, ".backblazeb2.com"); ok {
			return region
		}
	}
	return ""
}

// ParseBytes reads sizes such as 9GB, 500MB, 2GiB or 1048576.
func ParseBytes(raw string) (int64, error) {
	text := strings.TrimSpace(raw)
	units := []struct {
		suffix string
		scale  float64
	}{
		{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40},
		{"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}, {"B", 1},
	}
	scale := 1.0
	for _, unit := range units {
		if number, ok := strings.CutSuffix(text, unit.suffix); ok {
			text, scale = strings.TrimSpace(number), unit.scale
			break
		}
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || value < 0 || value*scale > 1<<62 {
		return 0, fmt.Errorf("invalid size %q", raw)
	}
	return int64(value * scale), nil
}

// OffsiteObject is one stored version in the bucket.
type OffsiteObject struct {
	Key       string    `json:"key"`
	VersionID string    `json:"-"`
	Size      int64     `json:"size"`
	Modified  time.Time `json:"modified"`
	Latest    bool      `json:"-"`
	Marker    bool      `json:"-"`
}

// Name is the backup file name the object holds, without the prefix.
func (o OffsiteObject) Name(prefix string) string { return strings.TrimPrefix(o.Key, prefix) }

// offsiteStore is the part of S3 offsite copies need; tests replace it.
type offsiteStore interface {
	list(ctx context.Context, prefix string) ([]OffsiteObject, error)
	put(ctx context.Context, key string, body io.Reader) error
	size(ctx context.Context, key string) (int64, error)
	remove(ctx context.Context, object OffsiteObject) error
	get(ctx context.Context, key string) (io.ReadCloser, int64, error)
}

type s3Offsite struct {
	client *minio.Client
	bucket string
}

func openOffsite(cfg *OffsiteConfig) (offsiteStore, error) {
	client, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
		Secure: cfg.Secure,
		Region: cfg.Region,
	})
	if err != nil {
		return nil, err
	}
	return &s3Offsite{client: client, bucket: cfg.Bucket}, nil
}

func (s *s3Offsite) list(ctx context.Context, prefix string) ([]OffsiteObject, error) {
	collect := func(versions bool) ([]OffsiteObject, error) {
		var out []OffsiteObject
		for info := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true, WithVersions: versions}) {
			if info.Err != nil {
				return nil, info.Err
			}
			out = append(out, OffsiteObject{
				Key: info.Key, VersionID: info.VersionID, Size: info.Size, Modified: info.LastModified,
				Latest: info.IsLatest || !versions, Marker: info.IsDeleteMarker,
			})
		}
		return out, nil
	}
	// Backblaze B2 keeps every version, and old versions count toward the
	// storage bill, so list them all. Stores without versioning may not
	// implement the version listing.
	objects, err := collect(true)
	if code := minio.ToErrorResponse(err).Code; code == "NotImplemented" || code == "MethodNotAllowed" {
		return collect(false)
	}
	return objects, err
}

func (s *s3Offsite) put(ctx context.Context, key string, body io.Reader) error {
	_, err := s.client.PutObject(ctx, s.bucket, key, body, -1, minio.PutObjectOptions{
		ContentType: "application/octet-stream", PartSize: offsitePartSize, SendContentMd5: true,
	})
	return err
}

func (s *s3Offsite) size(ctx context.Context, key string) (int64, error) {
	info, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	return info.Size, err
}

func (s *s3Offsite) remove(ctx context.Context, object OffsiteObject) error {
	return s.client.RemoveObject(ctx, s.bucket, object.Key, minio.RemoveObjectOptions{VersionID: object.VersionID})
}

func (s *s3Offsite) get(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	object, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, err
	}
	info, err := object.Stat()
	if err != nil {
		object.Close()
		return nil, 0, err
	}
	return object, info.Size, nil
}

// copies groups the listing by key, oldest backup first. Backup names start
// with their UTC time, so name order is time order.
func copies(objects []OffsiteObject, prefix string) (keys []string, versions map[string][]OffsiteObject, total int64) {
	versions = map[string][]OffsiteObject{}
	for _, object := range objects {
		total += object.Size
		if _, seen := versions[object.Key]; !seen && offsiteNamePattern.MatchString(object.Name(prefix)) {
			keys = append(keys, object.Key)
		}
		versions[object.Key] = append(versions[object.Key], object)
	}
	sort.Strings(keys)
	// A key whose newest version is a delete marker is already gone.
	live := keys[:0]
	for _, key := range keys {
		for _, version := range versions[key] {
			if version.Latest && !version.Marker {
				live = append(live, key)
				break
			}
		}
	}
	return live, versions, total
}

func removeAll(ctx context.Context, store offsiteStore, versions []OffsiteObject) error {
	for _, version := range versions {
		if err := store.remove(ctx, version); err != nil {
			return fmt.Errorf("remove %s: %w", version.Key, err)
		}
	}
	return nil
}

// encryptedSize is an upper bound for the age ciphertext of n bytes: a
// header of at most a few kilobytes per recipient, and 16 bytes per 64 KiB.
func encryptedSize(n int64, recipients int) int64 {
	return n + (n/(64<<10)+1)*16 + int64(recipients)*4096 + 1024
}

// OffsiteResult describes a verified copy.
type OffsiteResult struct {
	Key    string
	Bytes  int64
	SHA256 string
}

// uploadOffsite encrypts one backup into the bucket, then trims the bucket
// to cfg.Keep copies. To stay under cfg.Limit it removes the oldest copies
// first, but never the only other copy: a copy that cannot fit beside one
// older copy fails instead.
func uploadOffsite(ctx context.Context, cfg *OffsiteConfig, store offsiteStore, path string) (OffsiteResult, error) {
	name := filepath.Base(path)
	key := cfg.Prefix + name + offsiteSuffix
	file, err := os.Open(path)
	if err != nil {
		return OffsiteResult{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return OffsiteResult{}, err
	}
	needed := encryptedSize(info.Size(), len(cfg.Recipients))

	objects, err := store.list(ctx, cfg.Prefix)
	if err != nil {
		return OffsiteResult{}, fmt.Errorf("list the offsite bucket: %w", err)
	}
	keys, versions, total := copies(objects, cfg.Prefix)
	for _, version := range versions[key] {
		total -= version.Size // a retry replaces this key
	}
	var others []string
	for _, existing := range keys {
		if existing != key {
			others = append(others, existing)
		}
	}
	for total+needed > cfg.Limit && len(others) > 1 {
		oldest := others[0]
		if err := removeAll(ctx, store, versions[oldest]); err != nil {
			return OffsiteResult{}, err
		}
		for _, version := range versions[oldest] {
			total -= version.Size
		}
		others = others[1:]
	}
	if total+needed > cfg.Limit {
		return OffsiteResult{}, fmt.Errorf("the offsite bucket has room for %s but this copy needs up to %s; raise SHIORI_OFFSITE_LIMIT or free space in the bucket",
			formatBytes(max(cfg.Limit-total, 0)), formatBytes(needed))
	}

	encrypted, err := age.EncryptReader(file, cfg.Recipients...)
	if err != nil {
		return OffsiteResult{}, err
	}
	digest := sha256.New()
	counted := &countingReader{reader: io.TeeReader(encrypted, digest)}
	if err := store.put(ctx, key, counted); err != nil {
		return OffsiteResult{}, fmt.Errorf("upload %s: %w", key, err)
	}
	stored, err := store.size(ctx, key)
	if err != nil {
		return OffsiteResult{}, fmt.Errorf("check %s: %w", key, err)
	}
	if stored != counted.n {
		return OffsiteResult{}, fmt.Errorf("the bucket holds %d bytes of %s but %d were sent", stored, key, counted.n)
	}
	result := OffsiteResult{Key: key, Bytes: counted.n, SHA256: hex.EncodeToString(digest.Sum(nil))}

	if err := trimOffsite(ctx, cfg, store, key); err != nil {
		return result, fmt.Errorf("the copy is stored, but trimming old copies failed: %w", err)
	}
	return result, nil
}

// trimOffsite keeps the newest cfg.Keep copies, and only their newest
// version, so replaced and hidden versions stop counting toward storage.
func trimOffsite(ctx context.Context, cfg *OffsiteConfig, store offsiteStore, protect string) error {
	objects, err := store.list(ctx, cfg.Prefix)
	if err != nil {
		return err
	}
	keys, versions, _ := copies(objects, cfg.Prefix)
	keep := map[string]bool{protect: true}
	for i := len(keys) - 1; i >= 0 && len(keep) < cfg.Keep; i-- {
		keep[keys[i]] = true
	}
	for objectKey, all := range versions {
		if !offsiteNamePattern.MatchString(strings.TrimPrefix(objectKey, cfg.Prefix)) {
			continue // not ours; leave it alone
		}
		var stale []OffsiteObject
		for _, version := range all {
			if !keep[objectKey] || !version.Latest || version.Marker {
				stale = append(stale, version)
			}
		}
		if err := removeAll(ctx, store, stale); err != nil {
			return err
		}
	}
	return nil
}

type countingReader struct {
	reader io.Reader
	n      int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.n += int64(n)
	return n, err
}

func formatBytes(n int64) string {
	switch {
	case n >= 1e9:
		return strconv.FormatFloat(float64(n)/1e9, 'f', 2, 64) + " GB"
	case n >= 1e6:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + " MB"
	default:
		return strconv.FormatInt(n, 10) + " bytes"
	}
}
