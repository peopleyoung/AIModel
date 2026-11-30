package main

import (
	"context"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestAssetStorageConfiguration(t *testing.T) {
	for _, name := range []string{"ASSET_STORAGE_BACKEND", "ASSET_STORAGE_QUOTA_BYTES", "ASSET_STORAGE_MAX_FILE_BYTES", "ASSET_STORAGE_MAX_ACTIVE_UPLOADS", "ASSET_STORAGE_MAX_PARALLEL_PARTS", "ASSET_STORAGE_SESSION_TTL"} {
		t.Setenv(name, "")
	}
	store, p, err := configuredAssetStorage(context.Background())
	if err != nil || store != nil || p != service.DefaultAssetStoragePolicy() {
		t.Fatalf("disabled defaults: %+v %v", p, err)
	}
	t.Setenv("ASSET_STORAGE_BACKEND", "local")
	t.Setenv("ASSET_STORAGE_LOCAL_DIR", t.TempDir()+"/private-assets")
	store, p, err = configuredAssetStorage(context.Background())
	if err != nil || store == nil {
		t.Fatalf("explicit local: %v", err)
	}
	store.Close()
	for _, tc := range []struct{ name, value string }{
		{"ASSET_STORAGE_QUOTA_BYTES", "-1"}, {"ASSET_STORAGE_QUOTA_BYTES", "9007199254740992"}, {"ASSET_STORAGE_MAX_FILE_BYTES", "nope"},
		{"ASSET_STORAGE_MAX_ACTIVE_UPLOADS", "0"}, {"ASSET_STORAGE_MAX_PARALLEL_PARTS", "17"}, {"ASSET_STORAGE_SESSION_TTL", "999999h"}, {"ASSET_STORAGE_SESSION_TTL", "1m"},
	} {
		t.Run(tc.name+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			if store, _, e := configuredAssetStorage(context.Background()); e == nil || store != nil {
				t.Fatal("invalid policy accepted")
			}
		})
	}
	if strings.Contains(p.SessionTTL.String(), "secret") {
		t.Fatal("unexpected policy")
	}
}
