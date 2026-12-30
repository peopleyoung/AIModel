package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

func TestWorkspaceModelChannelConcurrentIndexCleanupRegistration(t *testing.T) {
	expected := map[string]string{
		"751_workspace_model_channel_id_idx":        "workspace_model_channel_id_idx",
		"752_workspace_model_channel_workspace_idx": "workspace_model_channel_workspace_idx",
		"754_workspace_model_by_channel_idx":        "workspace_model_by_channel_idx",
	}
	for version, index := range expected {
		if got := concurrentIndexCleanups[version]; got != index {
			t.Errorf("up cleanup for %s = %q, want %q", version, got, index)
		}
		if _, ok := concurrentDownIndexCleanups[version]; ok {
			t.Errorf("down cleanup must not contain %s", version)
		}
	}
}

func TestWorkspaceModelChannelMigrationsBackfillAndRollback(t *testing.T) {
	base := openTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	schema := createScratchSchema(t, ctx, base, "workspace_model_channel_")
	pool := openTestPoolWithSearchPath(t, schema)

	// Set up the legacy workspace_model schema (589 + 590 + 591 + 646 + 647 + 649).
	setupVersions := []string{
		"589_workspace_models",
		"590_workspace_model_id_idx",
		"591_workspace_model_workspace_idx",
		"646_workspace_model_purpose",
		"647_workspace_model_purpose_default_idx",
		"649_workspace_model_purpose_check",
	}
	if err := runMigrations(ctx, pool, runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, setupVersions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}); err != nil {
		t.Fatalf("setup legacy workspace_model: %v", err)
	}

	// Insert legacy models:
	// - ws1 has m1 and m2 sharing (https://api.openai.com/v1, keyA) -> 1 shared channel
	// - ws1 has m3 with (https://api.openai.com/v1, keyB) -> separate channel
	// - ws2 has m4 with (https://api.openai.com/v1, keyA) -> isolated channel in ws2
	ws1 := "11111111-1111-1111-1111-111111111111"
	ws2 := "22222222-2222-2222-2222-222222222222"
	m1 := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa1"
	m2 := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa2"
	m3 := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa3"
	m4 := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa4"
	key := bytes.Repeat([]byte{13}, secretbox.KeySize)
	t.Setenv("MULTICA_VCS_SECRET_KEY", base64.StdEncoding.EncodeToString(key))
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	seal := func(value string) []byte {
		b, err := box.Seal([]byte(value))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	keyA, keyB := seal("key-a"), seal("key-b")
	matches := func(b []byte, value string) bool { raw, err := box.Open(b); return err == nil && string(raw) == value }

	for _, row := range []struct {
		id, ws, name, url, model string
		key                      []byte
		isDefault                bool
	}{
		{m1, ws1, "GPT-4o", "https://api.openai.com/v1", "gpt-4o", keyA, true},
		{m2, ws1, "GPT-4o Mini", "https://api.openai.com/v1", "gpt-4o-mini", seal("key-a"), false},
		{m3, ws1, "GPT-4o Alt Key", "https://api.openai.com/v1", "gpt-4o", keyB, false},
		{m4, ws2, "Other WS GPT", "https://api.openai.com/v1", "gpt-4o", keyA, true},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO workspace_model (id, workspace_id, name, base_url, upstream_model, api_key_encrypted, capabilities, is_default, enabled, purpose)
			VALUES ($1, $2, $3, $4, $5, $6, '{}'::jsonb, $7, true, 'chat')
		`, row.id, row.ws, row.name, row.url, row.model, row.key, row.isDefault); err != nil {
			t.Fatalf("insert legacy row %s: %v", row.name, err)
		}
	}

	channelVersions := []string{
		"750_workspace_model_channel",
		"751_workspace_model_channel_id_idx",
		"752_workspace_model_channel_workspace_idx",
		"753_workspace_model_channel_id_column",
		"754_workspace_model_by_channel_idx",
		"755_workspace_model_channel_backfill",
		"756_workspace_model_drop_legacy_columns",
	}

	// Up -> verify backfill & deduplication -> Down -> verify restored legacy columns -> Up again.
	for step, direction := range []string{"up", "down", "up"} {
		ordered := slices.Clone(channelVersions)
		if direction == "down" {
			slices.Reverse(ordered)
		}
		if err := runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, ordered, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
			Hooks:                 hooksForDirection(direction),
		}); err != nil {
			t.Fatalf("step %d (%s): %v", step, direction, err)
		}

		if direction == "up" {
			var channelCount int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM workspace_model_channel`).Scan(&channelCount); err != nil {
				t.Fatal(err)
			}
			if channelCount != 3 {
				t.Fatalf("step %d: expected 3 deduplicated channels, got %d", step, channelCount)
			}
			// Verify m1 and m2 share the exact same channel_id, while m3 and m4 have distinct ones.
			var c1, c2, c3, c4 string
			var url1, url3, url4 string
			var k1, k3, k4 []byte
			if err := pool.QueryRow(ctx, `SELECT m.channel_id::text, c.base_url, c.api_key_encrypted FROM workspace_model m JOIN workspace_model_channel c ON c.id=m.channel_id WHERE m.id=$1`, m1).Scan(&c1, &url1, &k1); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(ctx, `SELECT m.channel_id::text FROM workspace_model m WHERE m.id=$1`, m2).Scan(&c2); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(ctx, `SELECT m.channel_id::text, c.base_url, c.api_key_encrypted FROM workspace_model m JOIN workspace_model_channel c ON c.id=m.channel_id WHERE m.id=$1`, m3).Scan(&c3, &url3, &k3); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(ctx, `SELECT m.channel_id::text, c.base_url, c.api_key_encrypted FROM workspace_model m JOIN workspace_model_channel c ON c.id=m.channel_id WHERE m.id=$1`, m4).Scan(&c4, &url4, &k4); err != nil {
				t.Fatal(err)
			}
			if c1 != c2 || c1 == c3 || c1 == c4 || c3 == c4 {
				t.Fatalf("step %d: unexpected channel grouping c1=%s c2=%s c3=%s c4=%s", step, c1, c2, c3, c4)
			}
			if url1 != "https://api.openai.com/v1" || url3 != url1 || url4 != url1 || !matches(k1, "key-a") || !bytes.Equal(k3, keyB) || !bytes.Equal(k4, keyA) {
				t.Fatalf("step %d: migrated channel data mismatch", step)
			}
			// Verify legacy columns are dropped.
			var legacyCols int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema=$1 AND table_name='workspace_model' AND column_name IN ('base_url', 'api_key_encrypted')`, schema).Scan(&legacyCols); err != nil {
				t.Fatal(err)
			}
			if legacyCols != 0 {
				t.Fatalf("step %d: expected legacy columns dropped, found %d", step, legacyCols)
			}
		} else {
			// After down, verify base_url and api_key_encrypted are restored on workspace_model.
			var url1 string
			var k1 []byte
			if err := pool.QueryRow(ctx, `SELECT base_url, api_key_encrypted FROM workspace_model WHERE id=$1`, m1).Scan(&url1, &k1); err != nil {
				t.Fatal(err)
			}
			if url1 != "https://api.openai.com/v1" || !matches(k1, "key-a") {
				t.Fatalf("down did not restore legacy columns: url=%q key=%q", url1, k1)
			}
		}
	}
}
