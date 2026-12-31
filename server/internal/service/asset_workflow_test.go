package service

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestExtractDataProcessingInputRefsModelPreannotateFallback(t *testing.T) {
	modelA := uuid.NewString()
	verA1 := uuid.NewString()
	verA2 := uuid.NewString()
	verA3 := uuid.NewString()
	modelB := uuid.NewString()
	verB1 := uuid.NewString()
	modelC := uuid.NewString()
	verC1 := uuid.NewString()

	tests := []struct {
		name           string
		params         string
		report         string
		previewSummary string
		wantAsset      string
		wantVersion    string
		wantEmpty      bool
	}{
		{
			name:           "params has both valid asset and version",
			params:         fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":%q}`, modelA, verA1),
			report:         fmt.Sprintf(`{"selected_model":{"candidate":{"asset_id":%q,"version_id":%q}}}`, modelB, verB1),
			previewSummary: fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":%q}`, modelC, verC1),
			wantAsset:      modelA,
			wantVersion:    verA1,
		},
		{
			name:           "params has only asset_id; fills version_id from report matching asset",
			params:         fmt.Sprintf(`{"model_asset_id":%q}`, modelA),
			report:         fmt.Sprintf(`{"selected_model":{"candidate":{"asset_id":%q,"version_id":%q}}}`, modelA, verA2),
			previewSummary: fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":%q}`, modelA, verA3),
			wantAsset:      modelA,
			wantVersion:    verA2,
		},
		{
			name:           "params has only asset_id; report empty; fills version_id from preview_summary",
			params:         fmt.Sprintf(`{"model_asset_id":%q}`, modelA),
			report:         `{}`,
			previewSummary: fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":%q}`, modelA, verA3),
			wantAsset:      modelA,
			wantVersion:    verA3,
		},
		{
			name:           "params has only asset_id; report has different asset; fills version_id from preview_summary",
			params:         fmt.Sprintf(`{"model_asset_id":%q}`, modelA),
			report:         fmt.Sprintf(`{"selected_model":{"candidate":{"asset_id":%q,"version_id":%q}}}`, modelB, verB1),
			previewSummary: fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":%q}`, modelA, verA3),
			wantAsset:      modelA,
			wantVersion:    verA3,
		},
		{
			name:           "params has invalid asset UUID; falls back to report",
			params:         `{"model_asset_id":"not-a-uuid","model_version_id":"also-bad"}`,
			report:         fmt.Sprintf(`{"selected_model":{"candidate":{"asset_id":%q,"version_id":%q}}}`, modelB, verB1),
			previewSummary: fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":%q}`, modelC, verC1),
			wantAsset:      modelB,
			wantVersion:    verB1,
		},
		{
			name:           "params has invalid asset UUID and report empty; falls back to preview_summary",
			params:         `{"model_asset_id":"bad-uuid"}`,
			report:         `{}`,
			previewSummary: fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":%q}`, modelC, verC1),
			wantAsset:      modelC,
			wantVersion:    verC1,
		},
		{
			name:           "report takes priority over preview_summary when params empty",
			params:         `{}`,
			report:         fmt.Sprintf(`{"selected_model":{"candidate":{"asset_id":%q,"version_id":%q}}}`, modelB, verB1),
			previewSummary: fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":%q}`, modelC, verC1),
			wantAsset:      modelB,
			wantVersion:    verB1,
		},
		{
			name:           "params has valid asset_id with invalid version_id; fills from preview_summary",
			params:         fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":"invalid"}`, modelA),
			report:         `{}`,
			previewSummary: fmt.Sprintf(`{"model_asset_id":%q,"model_version_id":%q}`, modelA, verA3),
			wantAsset:      modelA,
			wantVersion:    verA3,
		},
		{
			name:           "params has only asset_id and neither report nor preview has matching version -> retains asset_id",
			params:         fmt.Sprintf(`{"model_asset_id":%q}`, modelA),
			report:         `{}`,
			previewSummary: `{}`,
			wantAsset:      modelA,
			wantVersion:    "",
		},
		{
			name:           "all levels empty -> returns empty slice",
			params:         `{}`,
			report:         `{}`,
			previewSummary: `{}`,
			wantEmpty:      true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractDataProcessingInputRefs(
				DataJobTypeModelPreannotate,
				nil,
				[]byte(tc.params),
				[]byte(tc.previewSummary),
				[]byte(tc.report),
			)
			if tc.wantEmpty {
				if len(got) != 0 {
					t.Fatalf("expected 0 pairs, got %+v", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("expected 1 pair, got %d (%+v)", len(got), got)
			}
			if util.UUIDToString(got[0].AssetID) != tc.wantAsset {
				t.Fatalf("asset_id = %q, want %q", util.UUIDToString(got[0].AssetID), tc.wantAsset)
			}
			if tc.wantVersion == "" {
				if got[0].VersionID.Valid {
					t.Fatalf("expected invalid version_id, got %q", util.UUIDToString(got[0].VersionID))
				}
			} else if !got[0].VersionID.Valid || util.UUIDToString(got[0].VersionID) != tc.wantVersion {
				t.Fatalf("version_id = %q (valid=%v), want %q", util.UUIDToString(got[0].VersionID), got[0].VersionID.Valid, tc.wantVersion)
			}
		})
	}
}

func TestDataJobTouchesAsset(t *testing.T) {
	assetX, _ := util.ParseUUID(uuid.NewString())
	verX, _ := util.ParseUUID(uuid.NewString())
	assetY, _ := util.ParseUUID(uuid.NewString())
	verY, _ := util.ParseUUID(uuid.NewString())
	taskOnX, _ := util.ParseUUID(uuid.NewString())
	taskOnY, _ := util.ParseUUID(uuid.NewString())

	tasksForX := map[pgtype.UUID]bool{taskOnX: true}

	jobOnX := db.DatasetProcessingJob{
		JobType:    DataJobTypeClean,
		SourceRefs: []byte(fmt.Sprintf(`{"asset_id":%q,"version_id":%q}`, util.UUIDToString(assetX), util.UUIDToString(verX))),
	}
	jobOnY := db.DatasetProcessingJob{
		JobType:    DataJobTypeClean,
		SourceRefs: []byte(fmt.Sprintf(`{"asset_id":%q,"version_id":%q}`, util.UUIDToString(assetY), util.UUIDToString(verY))),
	}
	preAnnOnX := db.DatasetProcessingJob{
		JobType:                DataJobTypeModelPreannotate,
		TargetAnnotationTaskID: taskOnX,
		Params:                 []byte(fmt.Sprintf(`{"model_asset_id":%q}`, util.UUIDToString(assetY))),
	}
	preAnnOnY := db.DatasetProcessingJob{
		JobType:                DataJobTypeModelPreannotate,
		TargetAnnotationTaskID: taskOnY,
		Params:                 []byte(fmt.Sprintf(`{"model_asset_id":%q}`, util.UUIDToString(assetY))),
	}

	if !dataJobTouchesAsset(jobOnX, assetX, tasksForX) {
		t.Fatal("expected jobOnX to touch assetX")
	}
	if dataJobTouchesAsset(jobOnY, assetX, tasksForX) {
		t.Fatal("jobOnY must not touch assetX")
	}
	if !dataJobTouchesAsset(preAnnOnX, assetX, tasksForX) {
		t.Fatal("expected preAnnOnX targeting X's annotation task to touch assetX")
	}
	if dataJobTouchesAsset(preAnnOnY, assetX, tasksForX) {
		t.Fatal("preAnnOnY targeting Y's annotation task with model Y must not touch assetX")
	}
}
