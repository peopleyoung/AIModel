package nuwa

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEmbeddingGatewayRecoversLostSubmissionAndConfirmsCancellation(t *testing.T) {
	var mu sync.Mutex
	var saved *EmbeddingRequest
	var submissions, cancellations int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer operator-secret" {
			t.Error("missing operator credential")
		}
		if r.URL.Path != "/jobs/"+testOperationID {
			t.Errorf("job identity changed: %s", r.URL.Path)
		}
		switch r.Method {
		case http.MethodPut:
			var input EmbeddingRequest
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			saved = &input
			submissions++
			// The gateway accepted the job, but the host did not receive a response.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
		case http.MethodGet:
			if saved == nil {
				http.NotFound(w, r)
				return
			}
			receipt := EmbeddingReceipt{EmbeddingJob: saved.EmbeddingJob}
			receipt.State = "running"
			_ = json.NewEncoder(w).Encode(receipt)
		case http.MethodDelete:
			cancellations++
			receipt := EmbeddingReceipt{EmbeddingJob: saved.EmbeddingJob}
			receipt.State = "cancelled"
			_ = json.NewEncoder(w).Encode(receipt)
		}
	}))
	defer server.Close()
	gateway, err := NewEmbeddingGateway(EmbeddingGatewayConfig{URL: server.URL, Model: "semantic", Revision: "r1", APIKey: "operator-secret"})
	if err != nil {
		t.Fatal(err)
	}
	request := EmbeddingRequest{EmbeddingJob: EmbeddingJob{
		ID: testOperationID, Model: "semantic", Revision: "r1", GatewayID: gateway.Identity().GatewayID,
		InputDigest: "14366828eb12f3bd0104625f3cbd2a3c9212d6660afd7152f47e47315efeb4d9", State: "queued",
	}, Terms: []string{"维修工单", "负责人"}}
	if _, err := gateway.Reconcile(context.Background(), request); err == nil {
		t.Fatal("lost response must remain uncertain")
	}
	receipt, err := gateway.Reconcile(context.Background(), request)
	if err != nil || receipt.State != "running" {
		t.Fatalf("recovery = %+v, %v", receipt, err)
	}
	request.Cancel = true
	receipt, err = gateway.Reconcile(context.Background(), request)
	if err != nil || receipt.State != "cancelled" {
		t.Fatalf("cancellation = %+v, %v", receipt, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if submissions != 1 || cancellations != 1 {
		t.Fatalf("submit=%d cancel=%d; recovery must query the original job", submissions, cancellations)
	}
}

func TestEmbeddingGatewayRejectsUnboundOrMalformedReceipts(t *testing.T) {
	for _, scenario := range []string{"revision", "input", "gateway", "count", "duplicate", "dimension", "zero", "missing_index", "extra", "nonfinite"} {
		t.Run(scenario, func(t *testing.T) {
			var request EmbeddingRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				receipt := EmbeddingReceipt{EmbeddingJob: request.EmbeddingJob, Data: []EmbeddingVector{{Index: 0, Embedding: []float64{1, 0.8}}, {Index: 1, Embedding: []float64{1, 0.7}}}}
				receipt.State = "succeeded"
				switch scenario {
				case "revision":
					receipt.Revision = "unapproved"
				case "input":
					receipt.InputDigest = testInputDigest
				case "gateway":
					receipt.GatewayID = testInputDigest
				case "count":
					receipt.Data = receipt.Data[:1]
				case "duplicate":
					receipt.Data[1].Index = 0
				case "dimension":
					receipt.Data[1].Embedding = []float64{1}
				case "zero":
					receipt.Data[1].Embedding = []float64{0, 0}
				}
				raw, _ := json.Marshal(receipt)
				switch scenario {
				case "missing_index":
					raw = []byte(strings.Replace(string(raw), `"index":0,`, "", 1))
				case "extra":
					raw = append([]byte(`{"secret":"not-a-receipt",`), raw[1:]...)
				case "nonfinite":
					raw = []byte(strings.Replace(string(raw), "0.8", "1e999", 1))
				}
				_, _ = w.Write(raw)
			}))
			defer server.Close()
			gateway, err := NewEmbeddingGateway(EmbeddingGatewayConfig{URL: server.URL, Model: "semantic", Revision: "r1"})
			if err != nil {
				t.Fatal(err)
			}
			request = EmbeddingRequest{EmbeddingJob: EmbeddingJob{ID: testOperationID, Model: "semantic", Revision: "r1", GatewayID: gateway.Identity().GatewayID,
				InputDigest: "14366828eb12f3bd0104625f3cbd2a3c9212d6660afd7152f47e47315efeb4d9", State: "queued"}, Terms: []string{"维修工单", "负责人"}}
			if _, err := gateway.Reconcile(context.Background(), request); err == nil {
				t.Fatal("malformed receipt was accepted")
			}
		})
	}
}

func TestEmbeddingGatewayDoesNotRedirectCredentialsOrSubmitAfterCancellation(t *testing.T) {
	var redirects, submissions int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirects++
		w.WriteHeader(500)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			submissions++
		}
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	gateway, err := NewEmbeddingGateway(EmbeddingGatewayConfig{URL: server.URL, Model: "semantic", Revision: "r1", APIKey: "must-not-forward"})
	if err != nil {
		t.Fatal(err)
	}
	request := EmbeddingRequest{EmbeddingJob: EmbeddingJob{ID: testOperationID, Model: "semantic", Revision: "r1", GatewayID: gateway.Identity().GatewayID,
		InputDigest: "14366828eb12f3bd0104625f3cbd2a3c9212d6660afd7152f47e47315efeb4d9", State: "queued"}, Terms: []string{"维修工单", "负责人"}, Cancel: true}
	if _, err := gateway.Reconcile(context.Background(), request); err == nil {
		t.Fatal("redirect was accepted")
	}
	if redirects != 0 || submissions != 0 {
		t.Fatalf("followed redirect=%d or submitted a cancelled job=%d", redirects, submissions)
	}
}

func TestEmbeddingGatewayCancellationTombstoneSurvivesALateSubmission(t *testing.T) {
	var mu sync.Mutex
	var request EmbeddingRequest
	var cancelled bool
	var submissions int
	firstQuery, releaseQuery := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			close(firstQuery)
			select {
			case <-releaseQuery:
			case <-r.Context().Done():
				return
			}
			// Simulate a stale not-found response already in flight during DELETE.
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		receipt := EmbeddingReceipt{EmbeddingJob: request.EmbeddingJob}
		if r.Method == http.MethodDelete {
			cancelled = true
		}
		if r.Method == http.MethodPut {
			submissions++
			var input EmbeddingRequest
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.ID != request.ID {
				t.Error("late submission did not use the original identity")
			}
		}
		if cancelled {
			receipt.State = "cancelled"
		} else {
			receipt.State = "running"
		}
		_ = json.NewEncoder(w).Encode(receipt)
	}))
	defer server.Close()
	gateway, err := NewEmbeddingGateway(EmbeddingGatewayConfig{URL: server.URL, Model: "semantic", Revision: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	request = EmbeddingRequest{EmbeddingJob: EmbeddingJob{ID: testOperationID, Model: "semantic", Revision: "r1", GatewayID: gateway.Identity().GatewayID,
		InputDigest: "14366828eb12f3bd0104625f3cbd2a3c9212d6660afd7152f47e47315efeb4d9", State: "queued"}, Terms: []string{"维修工单", "负责人"}}
	type result struct {
		receipt EmbeddingReceipt
		err     error
	}
	late := make(chan result, 1)
	go func() {
		receipt, err := gateway.Reconcile(ctx, request)
		late <- result{receipt, err}
	}()
	select {
	case <-firstQuery:
	case <-ctx.Done():
		t.Fatal("query did not reach the gateway")
	}
	stop := request
	stop.Cancel = true
	receipt, err := gateway.Reconcile(ctx, stop)
	close(releaseQuery)
	if err != nil || receipt.State != "cancelled" {
		t.Fatalf("cancel before submission = %+v, %v", receipt, err)
	}
	got := <-late
	if got.err != nil || got.receipt.State != "cancelled" {
		t.Fatalf("late submission resurrected work = %+v, %v", got.receipt, got.err)
	}
	mu.Lock()
	defer mu.Unlock()
	if submissions != 1 {
		t.Fatalf("late submissions = %d", submissions)
	}
}
