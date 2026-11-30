package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
)

func configuredAssetStorage(ctx context.Context) (*assetstore.Store, service.AssetStoragePolicy, error) {
	p := service.DefaultAssetStoragePolicy()
	for _, setting := range []struct {
		name  string
		value *int64
	}{
		{"ASSET_STORAGE_QUOTA_BYTES", &p.QuotaBytes},
		{"ASSET_STORAGE_MAX_FILE_BYTES", &p.MaxFileBytes},
		{"ASSET_STORAGE_MAX_ACTIVE_UPLOADS", &p.MaxActiveUploads},
	} {
		if raw := os.Getenv(setting.name); raw != "" {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return nil, p, fmt.Errorf("invalid %s", setting.name)
			}
			*setting.value = value
		}
	}
	if raw := os.Getenv("ASSET_STORAGE_MAX_PARALLEL_PARTS"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			return nil, p, fmt.Errorf("invalid ASSET_STORAGE_MAX_PARALLEL_PARTS")
		}
		p.MaxParallelParts = value
	}
	if raw := os.Getenv("ASSET_STORAGE_SESSION_TTL"); raw != "" {
		value, err := time.ParseDuration(raw)
		if err != nil {
			return nil, p, fmt.Errorf("invalid ASSET_STORAGE_SESSION_TTL")
		}
		p.SessionTTL = value
	}
	if err := p.Validate(); err != nil {
		return nil, p, fmt.Errorf("invalid asset storage policy limits: %w", err)
	}
	store, err := assetstore.FromEnv(ctx)
	return store, p, err
}
