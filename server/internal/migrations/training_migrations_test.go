package migrations

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestTrainingMigrations(t *testing.T) {
	tables := map[int]bool{700: true, 704: true, 710: true, 715: true, 719: true, 722: true, 724: true}
	tableNames := map[int]string{700: "training_worker", 704: "training_job", 710: "training_job_metric", 715: "training_job_log", 719: "training_cancel_proposal", 722: "training_artifact_upload", 724: "training_artifact_upload_part"}
	createIndex := regexp.MustCompile(`(?is)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+CONCURRENTLY\s+IF\s+NOT\s+EXISTS\s+([a-z0-9_]+)\s+ON\b.*;\s*$`)
	unqualifiedTimestamp := regexp.MustCompile(`(?i)\bTIMESTAMP\b`)
	for n := 700; n <= 729; n++ {
		files, err := filepath.Glob(filepath.Join(realMigrationsDir(t), fmt.Sprintf("%d_*.up.sql", n)))
		if err != nil || len(files) != 1 {
			t.Fatalf("migration %d must have exactly one up file, got %v (%v)", n, files, err)
		}
		up, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		down, err := os.ReadFile(strings.TrimSuffix(files[0], ".up.sql") + ".down.sql")
		if err != nil {
			t.Fatal(err)
		}
		u, d := strings.ToUpper(string(up)), strings.ToUpper(string(down))
		if strings.Contains(u, "REFERENCES") || strings.Contains(u, "CASCADE") || strings.Contains(d, "CASCADE") {
			t.Fatalf("migration %d introduces a foreign key or cascade", n)
		}
		if tables[n] {
			if !strings.Contains(u, "CREATE TABLE IF NOT EXISTS "+strings.ToUpper(tableNames[n])) || strings.Contains(u, "CREATE INDEX") || strings.Contains(u, "PRIMARY KEY") || strings.Contains(u, "TIMESTAMP ") {
				t.Fatalf("table migration %d violates the table contract", n)
			}
			if unqualifiedTimestamp.MatchString(u) {
				t.Fatalf("table migration %d contains a non-TIMESTAMPTZ time column", n)
			}
			if n == 704 && (!strings.Contains(u, "PROJECT_ID UUID DEFAULT NULL") || !strings.Contains(u, "ATTEMPT_COUNT INTEGER NOT NULL DEFAULT 0 CHECK (ATTEMPT_COUNT >= 0)") || !strings.Contains(u, "MAX_ATTEMPTS INTEGER NOT NULL DEFAULT 2 CHECK (MAX_ATTEMPTS BETWEEN 1 AND 10)") || !strings.Contains(u, "ALLOCATED_GPU_INDICES INT[] NOT NULL DEFAULT '{}'::INT[]") || !strings.Contains(u, "ALLOCATED_GPU_UUIDS TEXT[] NOT NULL DEFAULT '{}'::TEXT[]")) {
				t.Fatalf("training_job migration is missing explicit nullable/default/check contracts")
			}
			if n == 700 && (!strings.Contains(u, "STATE TEXT NOT NULL DEFAULT 'PENDING'") || !strings.Contains(u, "LABELS JSONB NOT NULL DEFAULT '{}'::JSONB") || !strings.Contains(u, "HARDWARE JSONB NOT NULL DEFAULT '{}'::JSONB")) {
				t.Fatalf("training_worker migration is missing explicit defaults")
			}
		} else {
			match := createIndex.FindStringSubmatch(string(up))
			if len(match) != 2 || strings.Count(u, ";") != 1 {
				t.Fatalf("index migration %d must contain only one concurrent CREATE INDEX statement", n)
			}
			expectedDown := "DROP INDEX CONCURRENTLY IF EXISTS " + strings.ToUpper(match[1]) + ";"
			if strings.TrimSpace(d) != expectedDown {
				t.Fatalf("index migration %d down statement does not match %s", n, match[1])
			}
		}
	}
}

func TestTrainingWorkerOnboardingMigrations(t *testing.T) {
	versions := []int{746, 747, 748, 749}
	createIndex := regexp.MustCompile(`(?is)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+CONCURRENTLY\s+IF\s+NOT\s+EXISTS\s+([a-z0-9_]+)\s+ON\b.*;\s*$`)
	for _, version := range versions {
		files, err := filepath.Glob(filepath.Join(realMigrationsDir(t), fmt.Sprintf("%d_*.up.sql", version)))
		if err != nil || len(files) != 1 {
			t.Fatalf("migration %d must have one up file, got %v (%v)", version, files, err)
		}
		up, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		down, err := os.ReadFile(strings.TrimSuffix(files[0], ".up.sql") + ".down.sql")
		if err != nil {
			t.Fatal(err)
		}
		upper := strings.ToUpper(string(up))
		if strings.Contains(upper, "REFERENCES") || strings.Contains(upper, "CASCADE") || strings.Contains(strings.ToUpper(string(down)), "CASCADE") {
			t.Fatalf("migration %d introduces a foreign key or cascade", version)
		}
		if version == 746 {
			for _, fragment := range []string{
				"CREATE TABLE IF NOT EXISTS TRAINING_WORKER_ONBOARDING",
				"ID UUID NOT NULL", "WORKSPACE_ID UUID NOT NULL", "MODE TEXT NOT NULL",
				"STATE TEXT NOT NULL DEFAULT 'PENDING'", "TARGET_PORT INTEGER NOT NULL DEFAULT 22",
				"STEPS JSONB NOT NULL DEFAULT '[]'::JSONB", "TIMESTAMPTZ NOT NULL DEFAULT NOW()",
			} {
				if !strings.Contains(upper, fragment) {
					t.Errorf("migration 746 missing %q", fragment)
				}
			}
			if strings.Contains(upper, "CREATE INDEX") || strings.Contains(upper, "PRIMARY KEY") || strings.Contains(upper, "TIMESTAMP ") {
				t.Error("migration 746 violates the table migration contract")
			}
			continue
		}
		match := createIndex.FindStringSubmatch(string(up))
		if len(match) != 2 || strings.TrimSpace(strings.ToUpper(string(down))) != "DROP INDEX CONCURRENTLY IF EXISTS "+strings.ToUpper(match[1])+";" {
			t.Fatalf("migration %d violates the concurrent index contract", version)
		}
	}
}
