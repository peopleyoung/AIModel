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
	items := []service.TrainingWorkerListItem{
		{Worker: db.TrainingWorker{State: "active", LastHeartbeatAt: pgtype.Timestamptz{Time: now.Add(-59 * time.Second), Valid: true}}},
		{Worker: db.TrainingWorker{State: "active", LastHeartbeatAt: pgtype.Timestamptz{Time: now.Add(-61 * time.Second), Valid: true}}},
		{Worker: db.TrainingWorker{State: "draining", LastHeartbeatAt: pgtype.Timestamptz{Time: now, Valid: true}}},
		{Worker: db.TrainingWorker{State: "revoked", LastHeartbeatAt: pgtype.Timestamptz{Time: now, Valid: true}}},
		{Worker: db.TrainingWorker{State: "offline", LastHeartbeatAt: pgtype.Timestamptz{Time: now, Valid: true}}},
		{Worker: db.TrainingWorker{State: "active"}},
	}
	got := onlineTrainingWorkers(items, now)
	if len(got) != 1 || got[0].Worker.LastHeartbeatAt.Time != now.Add(-59*time.Second) {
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
	for _, expected := range []string{`"labels":{"zone":"lab"}`, `"hardware":{"gpus":[{"index":0,"uuid":"","memory_bytes":0,"free_memory_bytes":0}],"p2p_summary":"1 GPU, 0 peer links"}`} {
		if !strings.Contains(text, expected) {
			t.Fatalf("worker view missing %q: %s", expected, text)
		}
	}
}

func TestHarnessTrainingWorkerViewKeepsActiveJobCount(t *testing.T) {
	view := publicTrainingWorkerListItem(service.TrainingWorkerListItem{
		Worker:     db.TrainingWorker{Labels: []byte(`{}`), Hardware: []byte(`{}`)},
		ActiveJobs: 3,
	})
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"active_jobs":3`) {
		t.Fatalf("harness worker view lost active job count: %s", encoded)
	}
}

func TestTrainingWorkerViewScopesHardwareByRoleAndNeverLeaksCredentialsOrAddress(t *testing.T) {
	worker := db.TrainingWorker{
		Hostname:    "gpu-node.internal",
		TokenHash:   "registration-token-hash",
		TokenPrefix: "token-prefix",
		Labels:      []byte(`{"zone":"private-lab"}`),
		Hardware:    []byte(`{"ordered_indices":[0,1],"gpus":[{"index":0,"uuid":"gpu-secret","pci_bus_id":"0000:01:00.0","model":"GPU Model","memory_bytes":17179869184,"free_memory_bytes":8589934592},{"index":1,"uuid":"gpu-secret-2","model":"GPU Model 2","memory_bytes":17179869184,"free_memory_bytes":8589934592}],"p2p_matrix":[[false,true],[true,false]],"host_memory_bytes":34359738368,"disk_free_bytes":68719476736,"pretrained_cache":["yolo11n"]}`),
	}
	member, err := json.Marshal(publicTrainingWorker(worker, false))
	if err != nil {
		t.Fatal(err)
	}
	memberText := string(member)
	for _, forbidden := range []string{"gpu-secret", "0000:01:00.0", "gpu-node.internal", "registration-token-hash", "token-prefix", `"p2p_matrix"`, `"host_memory_bytes":34359738368`, `"disk_free_bytes":68719476736`} {
		if strings.Contains(memberText, forbidden) {
			t.Fatalf("member worker view leaked %q: %s", forbidden, memberText)
		}
	}
	for _, expected := range []string{`"p2p_summary":"2 GPUs, 1 peer link"`, `"model":"GPU Model"`, `"memory_bytes":17179869184`, `"pretrained_cache":["yolo11n"]`} {
		if !strings.Contains(memberText, expected) {
			t.Fatalf("member worker view missing %q: %s", expected, memberText)
		}
	}

	admin, err := json.Marshal(publicTrainingWorker(worker, true))
	if err != nil {
		t.Fatal(err)
	}
	adminText := string(admin)
	for _, expected := range []string{"gpu-secret", "0000:01:00.0", `"host_memory_bytes":34359738368`, `"p2p_matrix":[[false,true],[true,false]]`} {
		if !strings.Contains(adminText, expected) {
			t.Fatalf("admin worker view missing %q: %s", expected, adminText)
		}
	}
	for _, forbidden := range []string{"gpu-node.internal", "registration-token-hash", "token-prefix"} {
		if strings.Contains(adminText, forbidden) {
			t.Fatalf("admin worker view leaked %q: %s", forbidden, adminText)
		}
	}
}
