package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestTrainingHTTPErrorIncludesDatasetPreflightReasons(t *testing.T) {
	tests := []struct {
		name          string
		err           error
		wantReasons   []service.TrainingPreflightReason
		wantReasonKey bool
	}{
		{
			name: "structured reasons",
			err: &service.TrainingDatasetIneligibleError{Reasons: []service.TrainingPreflightReason{
				{Code: "not_published", Message: "数据集版本尚未发布", Count: 2},
				{Code: "not_verified", Message: "数据集版本尚未验证通过"},
				{Code: "not_approved", Message: "数据集版本尚未审核通过"},
				{Code: "task_type_mismatch", Message: "数据集任务类型与配方要求的 yolo_detect 不匹配"},
			}},
			wantReasons: []service.TrainingPreflightReason{
				{Code: "not_published", Message: "数据集版本尚未发布", Count: 2},
				{Code: "not_verified", Message: "数据集版本尚未验证通过"},
				{Code: "not_approved", Message: "数据集版本尚未审核通过"},
				{Code: "task_type_mismatch", Message: "数据集任务类型与配方要求的 yolo_detect 不匹配"},
			},
			wantReasonKey: true,
		},
		{
			name: "detailed error without reasons",
			err:  &service.TrainingDatasetIneligibleError{},
		},
		{
			name: "bare sentinel fallback",
			err:  service.ErrTrainingDatasetIneligible,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			trainingHTTPError(response, test.err)
			if response.Code != http.StatusConflict {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusConflict)
			}
			var payload struct {
				Error   string                            `json:"error"`
				Code    string                            `json:"code"`
				Reasons []service.TrainingPreflightReason `json:"reasons"`
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(response.Body.Bytes(), &raw); err != nil {
				t.Fatalf("decode raw response: %v", err)
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if payload.Error != "dataset is not eligible for training" || payload.Code != "dataset_ineligible" {
				t.Fatalf("legacy error fields changed: %+v", payload)
			}
			if test.wantReasonKey {
				if _, ok := raw["reasons"]; !ok {
					t.Fatal("detailed error omitted reasons key")
				}
				if len(payload.Reasons) != len(test.wantReasons) {
					t.Fatalf("reasons = %+v, want %+v", payload.Reasons, test.wantReasons)
				}
				for index, reason := range test.wantReasons {
					if payload.Reasons[index] != reason {
						t.Errorf("reason %d = %+v, want %+v", index, payload.Reasons[index], reason)
					}
				}
			} else if _, ok := raw["reasons"]; ok {
				t.Fatalf("fallback unexpectedly included reasons: %+v", payload.Reasons)
			}
		})
	}
}
