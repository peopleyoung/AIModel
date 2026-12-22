package handler

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestTrainingWorkerClaimViewKeepsJSONAndDropsCredentialHash(t *testing.T) {
	result := service.TrainingClaimResult{
		Job: db.TrainingJob{
			Recipe:              []byte(`{"framework":"ultralytics"}`),
			Result:              []byte(`{"warnings":["no_online_worker"]}`),
			ExecutionTokenHash:  strings.Repeat("a", 64),
			ClaimToken:          db.TrainingJob{}.ClaimToken,
			AllocatedGpuIndices: []int32{0},
		},
		ClaimToken:     "claim-secret",
		ExecutionToken: "execution-secret",
	}
	encoded, err := json.Marshal(publicTrainingClaim(result))
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, forbidden := range []string{"execution_token_hash", strings.Repeat("a", 64)} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("claim view leaked %q: %s", forbidden, text)
		}
	}
	for _, expected := range []string{`"recipe":{"framework":"ultralytics"}`, `"result":{"warnings":["no_online_worker"]}`, `"claim_token":"claim-secret"`} {
		if !strings.Contains(text, expected) {
			t.Fatalf("claim view missing %q: %s", expected, text)
		}
	}
}

func TestOnlineTrainingWorkersExcludesStaleAndNonActiveWorkers(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	items := []db.TrainingWorker{
		{State: "active", LastHeartbeatAt: pgtype.Timestamptz{Time: now.Add(-59 * time.Second), Valid: true}},
		{State: "active", LastHeartbeatAt: pgtype.Timestamptz{Time: now.Add(-61 * time.Second), Valid: true}},
		{State: "draining", LastHeartbeatAt: pgtype.Timestamptz{Time: now, Valid: true}},
		{State: "revoked", LastHeartbeatAt: pgtype.Timestamptz{Time: now, Valid: true}},
		{State: "offline", LastHeartbeatAt: pgtype.Timestamptz{Time: now, Valid: true}},
		{State: "active"},
	}
	got := onlineTrainingWorkers(items, now)
	if len(got) != 1 || got[0].LastHeartbeatAt.Time != now.Add(-59*time.Second) {
		t.Fatalf("online workers = %+v", got)
	}
}

func TestTrainingWorkerViewKeepsLabelsAndHardwareAsJSON(t *testing.T) {
	encoded, err := json.Marshal(publicTrainingWorker(db.TrainingWorker{
		Labels:   []byte(`{"zone":"lab"}`),
		Hardware: []byte(`{"gpus":[{"index":0}]}`),
	}))
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, expected := range []string{`"labels":{"zone":"lab"}`, `"hardware":{"ordered_indices":null,"gpus":[{"index":0,"uuid":""`} {
		if !strings.Contains(text, expected) {
			t.Fatalf("worker view missing %q: %s", expected, text)
		}
	}
}
