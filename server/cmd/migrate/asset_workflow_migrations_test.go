package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/migrations"
)

var expectedAssetWorkflowIndexCleanups = map[string]string{
	"730_asset_location_issue_asset_idx":          "idx_asset_location_issue_asset",
	"731_asset_location_issue_ref_idx":            "idx_asset_location_issue_ref",
	"732_asset_location_issue_binding_uidx":       "uidx_asset_location_issue_binding",
	"733_asset_relation_version_source_idx":       "idx_asset_relation_version_source",
	"734_asset_relation_source_version_idx":       "idx_asset_relation_source_version",
	"735_asset_evaluation_model_version_idx":      "idx_asset_evaluation_model_version",
	"736_asset_import_proposal_issue_idx":         "idx_asset_import_proposal_issue",
	"737_asset_import_proposal_result_asset_idx":  "idx_asset_import_proposal_result_asset",
	"738_annotation_task_asset_idx":               "idx_annotation_task_asset",
	"739_dataset_processing_job_issue_idx":        "idx_dataset_processing_job_issue",
	"740_dataset_processing_job_result_asset_idx": "idx_dataset_processing_job_result_asset",
	"741_dataset_processing_job_target_asset_idx": "idx_dataset_processing_job_target_asset",
	"742_training_job_issue_idx":                  "idx_training_job_issue",
	"743_training_job_dataset_asset_idx":          "idx_training_job_dataset_asset",
	"744_training_job_base_model_asset_idx":       "idx_training_job_base_model_asset",
	"745_training_job_output_asset_idx":           "idx_training_job_output_asset",
}

func TestAssetWorkflowConcurrentIndexCleanupRegistration(t *testing.T) {
	if len(expectedAssetWorkflowIndexCleanups) != 16 {
		t.Fatalf("test contract has %d asset workflow indexes, want 16", len(expectedAssetWorkflowIndexCleanups))
	}
	for version, index := range expectedAssetWorkflowIndexCleanups {
		if got, ok := concurrentIndexCleanups[version]; !ok || got != index {
			t.Errorf("up cleanup for %s = %q, want %q", version, got, index)
		}
		if got, ok := concurrentDownIndexCleanups[version]; ok {
			t.Errorf("asset workflow down migration %s must not be registered in concurrentDownIndexCleanups (got %s)", version, got)
		}
	}
	for version := 730; version <= 745; version++ {
		prefix := fmt.Sprintf("%03d_", version)
		for downVersion := range concurrentDownIndexCleanups {
			if strings.HasPrefix(downVersion, prefix) {
				t.Errorf("asset workflow range down migration %d was registered in concurrentDownIndexCleanups as %s", version, downVersion)
			}
		}
	}
}

func TestAssetWorkflowMigrationsUpDownUpInIsolatedSchema(t *testing.T) {
	base := openTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	schema := createScratchSchema(t, ctx, base, "asset_workflow_migrations_")
	pool := openTestPoolWithSearchPath(t, schema)

	// Create prerequisite base tables using their real migrations (no foreign keys, no DDL duplication).
	prereq := []string{
		"605_asset_catalog",
		"637_asset_training",
		"664_asset_import_proposal",
		"667_annotation_tables",
		"693_annotation_task_issue_id",
		"695_dataset_processing_job",
		"704_training_job",
	}
	if err := runMigrations(ctx, pool, runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, prereq, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}); err != nil {
		t.Fatalf("apply prerequisite migrations: %v", err)
	}

	all, err := migrations.Files("up")
	if err != nil {
		t.Fatal(err)
	}
	var versions []string
	for _, file := range all {
		version := migrations.ExtractVersion(file)
		if version >= "730_" && version < "746_" {
			versions = append(versions, version)
		}
	}
	if len(versions) != 16 {
		t.Fatalf("asset workflow migration count=%d, want 16", len(versions))
	}

	indexNames := make([]string, 0, len(expectedAssetWorkflowIndexCleanups))
	for _, idx := range expectedAssetWorkflowIndexCleanups {
		indexNames = append(indexNames, idx)
	}

	for _, direction := range []string{"up", "down", "up", "up"} {
		ordered := slices.Clone(versions)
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
			t.Fatalf("asset workflow migrate %s: %v", direction, err)
		}

		var validCount int
		if err := pool.QueryRow(ctx, `
			SELECT count(*)
			FROM pg_index i
			JOIN pg_class c ON c.oid = i.indexrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1
			  AND c.relname = ANY($2::text[])
			  AND i.indisready
			  AND i.indisvalid
		`, schema, indexNames).Scan(&validCount); err != nil {
			t.Fatal(err)
		}
		want := 16
		if direction == "down" {
			want = 0
		}
		if validCount != want {
			t.Fatalf("after %s valid index count=%d, want %d", direction, validCount, want)
		}
	}

	// Verify 732 partial unique predicate protects legacy/manual empty-description kind='issue' rows
	// while enforcing uniqueness on server-managed input:/output: rows.
	wsID := "00000000-0000-0000-0000-000000000001"
	assetID := "00000000-0000-0000-0000-000000000002"
	versionID := "00000000-0000-0000-0000-000000000003"
	issueID := "00000000-0000-0000-0000-000000000004"

	// Two manual empty-description kind='issue' rows must coexist without unique conflict.
	for i := 1; i <= 2; i++ {
		if _, err := pool.Exec(ctx, `
			INSERT INTO asset_location (id, workspace_id, asset_id, version_id, kind, reference_id, description)
			VALUES ($1, $2, $3, $4, 'issue', $5, '')
		`, fmt.Sprintf("00000000-0000-0000-0000-00000000010%d", i), wsID, assetID, versionID, issueID); err != nil {
			t.Fatalf("manual empty-description kind=issue insert %d failed unexpectedly: %v", i, err)
		}
	}
	// Duplicate managed input: row must conflict and be skipped cleanly via ON CONFLICT DO NOTHING.
	for i := 1; i <= 2; i++ {
		if _, err := pool.Exec(ctx, `
			INSERT INTO asset_location (id, workspace_id, asset_id, version_id, kind, reference_id, description, availability)
			VALUES ($1, $2, $3, $4, 'issue', $5, 'input:train', 'available')
			ON CONFLICT (workspace_id, asset_id, version_id, reference_id, description)
			  WHERE kind = 'issue' AND reference_id IS NOT NULL AND (description LIKE 'input:%' OR description LIKE 'output:%')
			DO NOTHING
		`, fmt.Sprintf("00000000-0000-0000-0000-00000000020%d", i), wsID, assetID, versionID, issueID); err != nil {
			t.Fatalf("idempotent managed input:train insert %d failed: %v", i, err)
		}
	}
	var managedCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM asset_location WHERE workspace_id=$1 AND description='input:train'`, wsID).Scan(&managedCount); err != nil {
		t.Fatal(err)
	}
	if managedCount != 1 {
		t.Fatalf("managed input:train count = %d, want 1", managedCount)
	}
}

func TestAssetWorkflowMigrationRetryRepairsInvalidIndexes(t *testing.T) {
	cases := []struct {
		version string
		table   string
		fixture string
	}{
		{
			version: "732_asset_location_issue_binding_uidx",
			table:   "asset_location",
			fixture: `CREATE TABLE asset_location (workspace_id UUID, asset_id UUID, version_id UUID, kind TEXT, reference_id UUID, description TEXT);
			INSERT INTO asset_location SELECT '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002', '00000000-0000-0000-0000-000000000003', 'issue', '00000000-0000-0000-0000-000000000004', 'input:train' FROM generate_series(1,2);`,
		},
		{
			version: "733_asset_relation_version_source_idx",
			table:   "asset_relation",
			fixture: `CREATE TABLE asset_relation (workspace_id UUID, version_id UUID, source_version_id UUID);
			INSERT INTO asset_relation SELECT '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002', '00000000-0000-0000-0000-000000000003' FROM generate_series(1,2);`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.version, func(t *testing.T) {
			base := openTestPool(t)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			schema := createScratchSchema(t, ctx, base, "asset_workflow_retry_")
			pool := openTestPoolWithSearchPath(t, schema)

			if _, err := pool.Exec(ctx, tc.fixture); err != nil {
				t.Fatal(err)
			}
			files := realMigrationFiles(t, []string{tc.version}, "up")
			statement, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			broken := string(statement)
			if !strings.Contains(strings.ToUpper(broken), "CREATE UNIQUE INDEX") {
				broken = strings.Replace(broken, "CREATE INDEX CONCURRENTLY", "CREATE UNIQUE INDEX CONCURRENTLY", 1)
			}
			if _, err := pool.Exec(ctx, broken); err == nil {
				t.Fatal("duplicate rows did not leave an invalid concurrent index")
			}
			index := concurrentIndexCleanups[tc.version]
			assertIndexValidity(t, pool, schema, index, false)

			if _, err := pool.Exec(ctx, "DELETE FROM "+pgx.Identifier{tc.table}.Sanitize()+" WHERE ctid=(SELECT max(ctid) FROM "+pgx.Identifier{tc.table}.Sanitize()+")"); err != nil {
				t.Fatal(err)
			}
			if err := runMigrations(ctx, pool, runOptions{
				Direction:             "up",
				Files:                 files,
				SchemaMigrationsTable: schema + ".schema_migrations",
				AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
				Hooks:                 hooksForDirection("up"),
			}); err != nil {
				t.Fatal(err)
			}
			assertIndexReadyAndValid(t, pool, schema, index, true)
		})
	}
}
