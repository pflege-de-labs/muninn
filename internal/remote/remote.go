// Package remote provides the object stores muninn syncs through.
package remote

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

type ObjectStore interface {
	Put(ctx context.Context, key string, data []byte) error
	// Get on a missing key returns an error wrapping fs.ErrNotExist.
	Get(ctx context.Context, key string) ([]byte, error)
	// List returns all keys under prefix, sorted, relative to the store root.
	List(ctx context.Context, prefix string) ([]string, error)
}

// S3Config has no yaml tags: kong derives the flag names and the YAML block from the field names.
type S3Config struct {
	Region    string `help:"S3 region."`
	Endpoint  string `help:"S3-compatible endpoint URL."`
	PathStyle bool   `help:"Use path-style addressing."`
	Profile   string `help:"AWS shared-config profile."`
}

// Open accepts "file:///abs/dir" or "s3://bucket/prefix".
func Open(ctx context.Context, rawURL string, cfg S3Config) (ObjectStore, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("remote url: %w", err)
	}
	switch u.Scheme {
	case "file":
		// file://Volumes/nas parses as host "Volumes"; silently using "/nas" would sync to the wrong place.
		if u.Path == "" || (u.Host != "" && u.Host != "localhost") {
			return nil, fmt.Errorf("remote url %q: want an absolute path, e.g. file:///Volumes/nas/muninn", rawURL)
		}
		return newFileStore(u.Path), nil
	case "s3":
		if u.Host == "" {
			return nil, fmt.Errorf("remote url %q: missing bucket", rawURL)
		}
		return newS3Store(ctx, u.Host, strings.Trim(u.Path, "/"), cfg)
	}
	return nil, fmt.Errorf("remote url %q: unsupported scheme %q (use file:// or s3://)", rawURL, u.Scheme)
}
