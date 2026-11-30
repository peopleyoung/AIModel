package assetstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// FromEnv never falls back to public attachment storage. An empty backend
// disables managed assets; an explicitly invalid configuration is an error.
// The application wires this into its upload service separately from storage.
func FromEnv(ctx context.Context) (*Store, error) {
	switch os.Getenv("ASSET_STORAGE_BACKEND") {
	case "", "disabled":
		return nil, nil
	case "local":
		dir := os.Getenv("ASSET_STORAGE_LOCAL_DIR")
		if dir == "" {
			return nil, fmt.Errorf("ASSET_STORAGE_LOCAL_DIR is required: %w", ErrInvalid)
		}
		public := os.Getenv("LOCAL_UPLOAD_DIR")
		if public == "" {
			public = "./data/uploads"
		}
		assetPath, err := canonicalPath(dir)
		if err != nil {
			return nil, err
		}
		publicPath, err := canonicalPath(public)
		if err != nil {
			return nil, err
		}
		if containsPath(assetPath, publicPath) || containsPath(publicPath, assetPath) {
			return nil, fmt.Errorf("asset and attachment storage roots must not overlap: %w", ErrInvalid)
		}
		return NewLocal(dir)
	case "s3":
		endpoint := os.Getenv("ASSET_S3_ENDPOINT")
		pathStyle, err := boolEnv("ASSET_S3_USE_PATH_STYLE", endpoint != "")
		if err != nil {
			return nil, err
		}
		insecure, err := boolEnv("ASSET_S3_ALLOW_INSECURE_HTTP", false)
		if err != nil {
			return nil, err
		}
		bucket := os.Getenv("ASSET_S3_BUCKET")
		if bucket != "" && bucket == os.Getenv("S3_BUCKET") {
			return nil, fmt.Errorf("asset and attachment S3 buckets must be distinct: %w", ErrInvalid)
		}
		return NewS3(ctx, S3Config{
			Bucket: bucket, Region: os.Getenv("ASSET_S3_REGION"), Endpoint: endpoint,
			UsePathStyle: pathStyle, AllowInsecureHTTP: insecure,
			AccessKeyID: os.Getenv("ASSET_S3_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("ASSET_S3_SECRET_ACCESS_KEY"),
			SessionToken: os.Getenv("ASSET_S3_SESSION_TOKEN"),
		})
	default:
		return nil, fmt.Errorf("ASSET_STORAGE_BACKEND must be disabled, local or s3: %w", ErrInvalid)
	}
}

func boolEnv(name string, fallback bool) (bool, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean: %w", name, ErrInvalid)
	}
	return value, nil
}

// Resolve existing symlink ancestors even when the final directory does not
// exist yet. A lexical-only comparison can miss a private path aliased into
// the public attachment tree.
func canonicalPath(name string) (string, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(abs)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(abs) == abs {
			return "", err
		}
		tail = append(tail, filepath.Base(abs))
		abs = filepath.Dir(abs)
	}
}

func containsPath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
