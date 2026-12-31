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

func TestTrainingConcurrentIndexCleanupRegistration(t *testing.T) {
	expected := map[string]string{
		"701_training_worker_id_idx":                   "training_worker_id_idx",
		"702_training_worker_token_idx":                "training_worker_token_idx",
		"703_training_worker_workspace_state_idx":      "training_worker_workspace_state_idx",
		"705_training_job_id_idx":                      "training_job_id_idx",
		"706_training_job_operation_idx":               "training_job_operation_idx",
		"707_training_job_queue_idx":                   "training_job_queue_idx",
		"708_training_job_worker_lease_idx":            "training_job_worker_lease_idx",
		"709_training_job_project_status_idx":          "training_job_project_status_idx",
		"711_training_job_metric_id_idx":               "training_job_metric_id_idx",
		"712_training_job_metric_sequence_idx":         "training_job_metric_sequence_idx",
		"713_training_job_metric_query_idx":            "training_job_metric_query_idx",
		"714_training_job_workspace_created_idx":       "training_job_workspace_created_idx",
		"716_training_job_log_id_idx":                  "training_job_log_id_idx",
		"717_training_job_log_sequence_idx":            "training_job_log_sequence_idx",
		"718_training_job_log_query_idx":               "training_job_log_query_idx",
		"720_training_cancel_proposal_id_idx":          "training_cancel_proposal_id_idx",
		"721_training_cancel_proposal_job_state_idx":   "training_cancel_proposal_job_state_idx",
		"723_training_artifact_upload_id_idx":          "training_artifact_upload_id_idx",
		"725_training_artifact_upload_part_id_idx":     "training_artifact_upload_part_id_idx",
		"726_training_artifact_upload_part_lookup_idx": "training_artifact_upload_part_lookup_idx",
		"727_training_job_execution_token_due_idx":     "training_job_execution_token_due_idx",
		"728_training_artifact_upload_job_path_idx":    "training_artifact_upload_job_path_idx",
		"729_training_artifact_upload_expiry_idx":      "training_artifact_upload_expiry_idx",
	}
	if len(expected) != 23 {
		t.Fatalf("test contract has %d training indexes", len(expected))
	}
	for version, index := range expected {
		if got, ok := concurrentIndexCleanups[version]; !ok || got != index {
			t.Errorf("up cleanup for %s = %q, want %q", version, got, index)
		}
		if got, ok := concurrentDownIndexCleanups[version]; ok {
			t.Errorf("training down migration %s was registered for cleanup of %s", version, got)
		}
	}
	for version := 700; version <= 729; version++ {
		for downVersion := range concurrentDownIndexCleanups {
			if len(downVersion) >= 3 && downVersion[:3] == fmt.Sprintf("%03d", version) {
				t.Errorf("training range down migration %d was registered for cleanup of %s", version, downVersion)
			}
		}
	}
}

func TestTrainingWorkerOnboardingConcurrentIndexCleanupRegistration(t *testing.T) {
	expected := map[string]string{
		"747_training_worker_onboarding_id_idx":         "training_worker_onboarding_id_idx",
		"748_training_worker_onboarding_ws_created_idx": "training_worker_onboarding_ws_created_idx",
		"749_training_worker_onboarding_code_idx":       "training_worker_onboarding_code_idx",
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

func TestTrainingWorkerOnboardingMigrationsUpDownUpInIsolatedSchema(t *testing.T) {
	base := openTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	schema := createScratchSchema(t, ctx, base, "training_onboarding_migrations_")
	pool := openTestPoolWithSearchPath(t, schema)
	versions := []string{"746_training_worker_onboarding", "747_training_worker_onboarding_id_idx", "748_training_worker_onboarding_ws_created_idx", "749_training_worker_onboarding_code_idx"}
	for _, direction := range []string{"up", "down", "up"} {
		ordered := slices.Clone(versions)
		if direction == "down" {
			slices.Reverse(ordered)
		}
		if err := runMigrations(ctx, pool, runOptions{Direction: direction, Files: realMigrationFiles(t, ordered, direction), SchemaMigrationsTable: schema + ".schema_migrations", AdvisoryLockKey: int64(rand.Uint64()&0x7fffffffffffffff) | 1, Hooks: hooksForDirection(direction)}); err != nil {
			t.Fatalf("training onboarding migrate %s: %v", direction, err)
		}
		var tables, indexes int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname=$1 AND tablename='training_worker_onboarding'`, schema).Scan(&tables); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1 AND c.relname IN ('training_worker_onboarding_id_idx','training_worker_onboarding_ws_created_idx','training_worker_onboarding_code_idx') AND i.indisready AND i.indisvalid`, schema).Scan(&indexes); err != nil {
			t.Fatal(err)
		}
		wantTables, wantIndexes := 1, 3
		if direction == "down" {
			wantTables, wantIndexes = 0, 0
		}
		if tables != wantTables || indexes != wantIndexes {
			t.Fatalf("after %s tables=%d indexes=%d, want %d/%d", direction, tables, indexes, wantTables, wantIndexes)
		}
	}
}

func TestTrainingMigrationsUpDownUpInIsolatedSchema(t *testing.T) {
	base := openTestPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	schema := createScratchSchema(t, ctx, base, "training_migrations_")
	pool := openTestPoolWithSearchPath(t, schema)
	all, err := migrations.Files("up")
	if err != nil {
		t.Fatal(err)
	}
	var versions []string
	for _, file := range all {
		version := migrations.ExtractVersion(file)
		if version >= "700_" && version < "730_" {
			versions = append(versions, version)
		}
	}
	if len(versions) != 30 {
		t.Fatalf("training migration count=%d, want 30", len(versions))
	}
	for _, direction := range []string{"up", "down", "up", "up"} {
		ordered := slices.Clone(versions)
		if direction == "down" {
			slices.Reverse(ordered)
		}
		if err := runMigrations(ctx, pool, runOptions{Direction: direction, Files: realMigrationFiles(t, ordered, direction), SchemaMigrationsTable: schema + ".schema_migrations", AdvisoryLockKey: int64(rand.Uint64()&0x7fffffffffffffff) | 1, Hooks: hooksForDirection(direction)}); err != nil {
			t.Fatalf("training migrate %s: %v", direction, err)
		}
		var tables, indexes int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname=$1 AND tablename LIKE 'training_%'`, schema).Scan(&tables); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1 AND c.relname LIKE 'training_%' AND c.relname NOT LIKE '%_pkey' AND i.indisready AND i.indisvalid`, schema).Scan(&indexes); err != nil {
			t.Fatal(err)
		}
		wantTables, wantIndexes := 7, 23
		if direction == "down" {
			wantTables, wantIndexes = 0, 0
		}
		if tables != wantTables || indexes != wantIndexes {
			t.Fatalf("after %s tables=%d indexes=%d, want %d/%d", direction, tables, indexes, wantTables, wantIndexes)
		}
	}
}

func TestTrainingMigrationRetryRepairsInvalidQueueAndUploadIndexes(t *testing.T) {
	for _, version := range []string{"707_training_job_queue_idx", "728_training_artifact_upload_job_path_idx"} {
		t.Run(version, func(t *testing.T) {
			base := openTestPool(t)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			schema := createScratchSchema(t, ctx, base, "training_index_retry_")
			pool := openTestPoolWithSearchPath(t, schema)
			fixture := `CREATE TABLE training_job (workspace_id UUID, id UUID, status TEXT, priority INTEGER, created_at TIMESTAMPTZ);
			INSERT INTO training_job SELECT '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002', 'queued', 50, now() FROM generate_series(1,2);`
			table := "training_job"
			if strings.HasPrefix(version, "728_") {
				fixture = `CREATE TABLE training_artifact_upload (workspace_id UUID, job_id UUID, relative_path TEXT, state TEXT);
				INSERT INTO training_artifact_upload SELECT '00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002', 'weights/best.onnx', 'uploading' FROM generate_series(1,2);`
				table = "training_artifact_upload"
			}
			if _, err := pool.Exec(ctx, fixture); err != nil {
				t.Fatal(err)
			}
			files := realMigrationFiles(t, []string{version}, "up")
			statement, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			broken := strings.Replace(string(statement), "CREATE INDEX CONCURRENTLY", "CREATE UNIQUE INDEX CONCURRENTLY", 1)
			if _, err := pool.Exec(ctx, broken); err == nil {
				t.Fatal("duplicate rows did not leave an invalid concurrent index")
			}
			index := concurrentIndexCleanups[version]
			assertIndexValidity(t, pool, schema, index, false)
			if _, err = pool.Exec(ctx, "DELETE FROM "+pgx.Identifier{table}.Sanitize()+" WHERE ctid=(SELECT max(ctid) FROM "+pgx.Identifier{table}.Sanitize()+")"); err != nil {
				t.Fatal(err)
			}
			if err = runMigrations(ctx, pool, runOptions{Direction: "up", Files: files, SchemaMigrationsTable: schema + ".schema_migrations", AdvisoryLockKey: int64(rand.Uint64()&0x7fffffffffffffff) | 1, Hooks: hooksForDirection("up")}); err != nil {
				t.Fatal(err)
			}
			assertIndexReadyAndValid(t, pool, schema, index, true)
		})
	}
}
