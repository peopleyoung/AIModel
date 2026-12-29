package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/annotation"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/trainingrecipe"
)

type CanonicalTrainingRecipe = trainingrecipe.Recipe

type TrainingManifestFile struct {
	FileID       pgtype.UUID `json:"file_id"`
	RelativePath string      `json:"rel_path"`
	Size         int64       `json:"size"`
	SHA256       string      `json:"sha256"`
	Role         string      `json:"role"`
	Split        string      `json:"split,omitempty"`
	StoreID      string      `json:"-"`
	ObjectKey    string      `json:"-"`
}

type TrainingDatasetManifest struct {
	AssetID             pgtype.UUID            `json:"asset_id"`
	VersionID           pgtype.UUID            `json:"version_id"`
	ManifestDigest      string                 `json:"manifest_digest"`
	SplitManifestDigest string                 `json:"split_manifest_digest"`
	Classes             []string               `json:"classes"`
	Files               []TrainingManifestFile `json:"files"`
	SplitManifest       []TrainingManifestFile `json:"split_manifest,omitempty"`
	DataYAML            string                 `json:"data_yaml,omitempty"`
}

type TrainingEstimate struct {
	GPUMemoryBytes  int64 `json:"gpu_memory_bytes"`
	CPUCount        int32 `json:"cpu_count"`
	DiskBytes       int64 `json:"disk_bytes"`
	TimeoutSeconds  int64 `json:"timeout_seconds"`
	MatchingWorkers int   `json:"matching_workers"`
}

type TrainingPreflight struct {
	NormalizedRecipe      CanonicalTrainingRecipe `json:"normalized_recipe"`
	RecipeDigest          string                  `json:"recipe_digest"`
	DatasetManifestDigest string                  `json:"dataset_manifest_digest"`
	SplitManifestDigest   string                  `json:"split_manifest_digest"`
	Warnings              []string                `json:"warnings"`
	Errors                []string                `json:"errors"`
	Estimate              TrainingEstimate        `json:"estimate"`
	Manifest              TrainingDatasetManifest `json:"-"`
}

type TrainingPreflightReason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Count   int    `json:"count,omitempty"`
}

// TrainingDatasetIneligibleError keeps a stable sentinel for existing callers
// while carrying actionable, safe-to-return preflight reasons.
type TrainingDatasetIneligibleError struct {
	Reasons []TrainingPreflightReason
}

func (e *TrainingDatasetIneligibleError) Error() string { return ErrTrainingDatasetIneligible.Error() }

func (e *TrainingDatasetIneligibleError) Unwrap() error { return ErrTrainingDatasetIneligible }

// TrainingDatasetIneligiblePayload returns the legacy error fields and any
// structured preflight reasons for an ineligible dataset error.
func TrainingDatasetIneligiblePayload(err error) (map[string]any, bool) {
	if !errors.Is(err, ErrTrainingDatasetIneligible) {
		return nil, false
	}

	payload := map[string]any{
		"error": "dataset is not eligible for training",
		"code":  "dataset_ineligible",
	}
	var ineligible *TrainingDatasetIneligibleError
	if errors.As(err, &ineligible) && len(ineligible.Reasons) > 0 {
		payload["reasons"] = ineligible.Reasons
	}
	return payload, true
}

type trainingDatasetEligibility struct {
	PublicationStatus  string
	VerificationStatus string
	ReviewStatus       string
	ManifestDigestOK   bool
	HasClasses         bool
	Format             string
	HasYOLOLayout      bool
	TaskType           string
}

func NormalizeTrainingTaskType(value string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "detection", "yolo_detect":
		return "yolo_detect", true
	case "segmentation", "yolo_seg":
		return "yolo_seg", true
	default:
		return "", false
	}
}

func trainingDatasetPreflightReasons(dataset trainingDatasetEligibility, expectedTaskType string) []TrainingPreflightReason {
	reasons := make([]TrainingPreflightReason, 0, 7)
	add := func(code, message string) {
		reasons = appendTrainingPreflightReason(reasons, TrainingPreflightReason{Code: code, Message: message})
	}
	if dataset.PublicationStatus != "published" {
		add("not_published", "数据集版本尚未发布")
	}
	if dataset.VerificationStatus != "verified" {
		add("not_verified", "数据集版本尚未验证通过")
	}
	if dataset.ReviewStatus != "approved" {
		add("not_approved", "数据集版本尚未审核通过")
	}
	if !dataset.ManifestDigestOK {
		add("manifest_missing", "数据集版本缺少有效清单摘要")
	}
	if !dataset.HasClasses {
		add("classes_missing", "数据集缺少训练类别信息")
	}
	if strings.EqualFold(strings.TrimSpace(dataset.Format), "coco") || !dataset.HasYOLOLayout {
		add("format_not_yolo", "当前数据集不是可直接训练的 YOLO 图片/标签布局，请先派生 YOLO 格式数据集版本后再训练")
	}
	if expectedTaskType != "" && strings.TrimSpace(dataset.TaskType) != "" {
		actualTaskType, supported := NormalizeTrainingTaskType(dataset.TaskType)
		if !supported || actualTaskType != expectedTaskType {
			add("task_type_mismatch", "数据集任务类型与配方要求的 "+expectedTaskType+" 不匹配")
		}
	}
	return reasons
}

func trainingDatasetIneligible(reasons []TrainingPreflightReason) error {
	if len(reasons) == 0 {
		return ErrTrainingDatasetIneligible
	}
	deduplicated := make([]TrainingPreflightReason, 0, len(reasons))
	for _, reason := range reasons {
		deduplicated = appendTrainingPreflightReason(deduplicated, reason)
	}
	return &TrainingDatasetIneligibleError{Reasons: deduplicated}
}

func appendTrainingPreflightReason(reasons []TrainingPreflightReason, reason TrainingPreflightReason) []TrainingPreflightReason {
	for index := range reasons {
		if reasons[index].Code != reason.Code {
			continue
		}
		reasons[index].Count += reason.Count
		return reasons
	}
	return append(reasons, reason)
}

func normalizedTrainingDatasetTaskType(value string) string {
	if normalized, ok := NormalizeTrainingTaskType(value); ok {
		return normalized
	}
	return value
}

type TrainingDatasetView struct {
	AssetID            pgtype.UUID `json:"asset_id"`
	VersionID          pgtype.UUID `json:"version_id"`
	Name               string      `json:"name"`
	VersionLabel       string      `json:"version_label"`
	PublicationStatus  string      `json:"publication_status"`
	VerificationStatus string      `json:"verification_status"`
	ReviewStatus       string      `json:"review_status"`
	Format             string      `json:"format"`
	TaskType           string      `json:"task_type"`
	Split              string      `json:"split,omitempty"`
	ManifestDigest     string      `json:"manifest_digest"`
	Classes            []string    `json:"classes"`
	SampleCount        int         `json:"sample_count"`
	Eligible           bool        `json:"eligible"`
	BlockingReasons    []string    `json:"blocking_reasons"`
}

func (s *TrainingService) ListDatasets(ctx context.Context, ws, project, cursor pgtype.UUID, limit int32) ([]TrainingDatasetView, error) {
	if limit < 1 || limit > 100 {
		return nil, ErrTrainingInvalid
	}
	versions, err := s.Queries.ListTrainingDatasetVersions(ctx, db.ListTrainingDatasetVersionsParams{WorkspaceID: ws, ProjectID: project, Cursor: cursor, PageLimit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]TrainingDatasetView, 0, len(versions))
	for _, v := range versions {
		a, err := s.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: v.AssetID})
		if err != nil {
			return nil, err
		}
		var metadata AssetMetadata
		_ = json.Unmarshal(v.Metadata, &metadata)
		files, err := s.Queries.ListTrainingDatasetFiles(ctx, db.ListTrainingDatasetFilesParams{WorkspaceID: ws, AssetID: v.AssetID, VersionID: v.ID})
		if err != nil {
			return nil, err
		}
		item := trainingDatasetViewForFiles(a, v, metadata, files)
		out = append(out, item)
	}
	return out, nil
}

func (s *TrainingService) GetDataset(ctx context.Context, ws, project, assetID, versionID pgtype.UUID) (TrainingDatasetView, TrainingDatasetManifest, error) {
	v, err := s.Queries.GetTrainingDatasetVersion(ctx, db.GetTrainingDatasetVersionParams{WorkspaceID: ws, ID: versionID})
	if err != nil {
		return TrainingDatasetView{}, TrainingDatasetManifest{}, err
	}
	if v.AssetID != assetID {
		return TrainingDatasetView{}, TrainingDatasetManifest{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "dataset_asset_mismatch", Message: "数据集版本与请求的数据集资产不匹配"}})
	}
	a, err := s.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: assetID})
	if err != nil {
		return TrainingDatasetView{}, TrainingDatasetManifest{}, err
	}
	if project.Valid && a.ProjectID != project {
		return TrainingDatasetView{}, TrainingDatasetManifest{}, ErrTrainingForbidden
	}
	var metadata AssetMetadata
	_ = json.Unmarshal(v.Metadata, &metadata)
	files, err := s.Queries.ListTrainingDatasetFiles(ctx, db.ListTrainingDatasetFilesParams{WorkspaceID: ws, AssetID: assetID, VersionID: versionID})
	if err != nil {
		return TrainingDatasetView{}, TrainingDatasetManifest{}, err
	}
	item := trainingDatasetViewForFiles(a, v, metadata, files)
	receipts, err := s.Queries.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{WorkspaceID: ws, AssetID: assetID, VersionID: versionID})
	if err != nil {
		return item, TrainingDatasetManifest{}, err
	}
	manifest := TrainingDatasetManifest{AssetID: assetID, VersionID: versionID, ManifestDigest: v.ManifestDigest.String, Classes: metadata.Classes, Files: []TrainingManifestFile{}}
	for _, f := range files {
		for _, receipt := range receipts {
			if receipt.FileID == f.ID {
				manifest.Files = append(manifest.Files, TrainingManifestFile{FileID: f.ID, RelativePath: f.RelativePath, Size: f.SizeBytes.Int64, SHA256: f.Sha256.String, Role: f.Role, StoreID: receipt.StoreID, ObjectKey: receipt.ObjectKey})
			}
		}
	}
	return item, manifest, nil
}

func trainingDatasetViewForFiles(asset db.Asset, version db.AssetVersion, metadata AssetMetadata, files []db.AssetFile) TrainingDatasetView {
	item := TrainingDatasetView{
		AssetID: version.AssetID, VersionID: version.ID, Name: asset.Name, VersionLabel: version.Label,
		PublicationStatus: version.PublicationStatus, VerificationStatus: version.VerificationStatus, ReviewStatus: version.ReviewStatus,
		Format: normalizedTrainingDatasetFormat(metadata.Format), TaskType: normalizedTrainingDatasetTaskType(metadata.TaskType),
		Split: metadata.Split, ManifestDigest: version.ManifestDigest.String, Classes: metadata.Classes,
		BlockingReasons: []string{},
	}
	if metadata.SampleCount != nil && *metadata.SampleCount >= 0 {
		item.SampleCount = int(*metadata.SampleCount)
	} else {
		for _, file := range files {
			if file.Role == "image" {
				item.SampleCount++
			}
		}
	}

	for _, reason := range trainingDatasetPreflightReasons(trainingDatasetEligibility{
		PublicationStatus: version.PublicationStatus, VerificationStatus: version.VerificationStatus, ReviewStatus: version.ReviewStatus,
		ManifestDigestOK: version.ManifestDigest.Valid && trainingDigestValid(version.ManifestDigest.String),
		HasClasses:       len(metadata.Classes) > 0, Format: metadata.Format, HasYOLOLayout: trainingFilesHaveYOLOLayout(files), TaskType: metadata.TaskType,
	}, "") {
		item.BlockingReasons = append(item.BlockingReasons, reason.Code)
	}
	item.Eligible = len(item.BlockingReasons) == 0
	return item
}

func (s *TrainingService) Preflight(ctx context.Context, ws, project pgtype.UUID, raw json.RawMessage) (TrainingPreflight, error) {
	return s.preflight(ctx, s.Queries, ws, project, raw)
}

func (s *TrainingService) preflight(ctx context.Context, q *db.Queries, ws, project pgtype.UUID, raw json.RawMessage) (TrainingPreflight, error) {
	out := TrainingPreflight{Warnings: []string{}, Errors: []string{}}
	r, digest, err := trainingrecipe.Normalize(raw)
	if err != nil {
		return out, ErrTrainingInvalid
	}
	version, _ := util.ParseUUID(r.DatasetVersionID)
	v, err := q.GetTrainingDatasetVersion(ctx, db.GetTrainingDatasetVersionParams{WorkspaceID: ws, ID: version})
	if err != nil {
		return out, err
	}
	a, err := q.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: v.AssetID})
	if err != nil {
		return out, err
	}
	if project.Valid && a.ProjectID != project {
		return out, ErrTrainingForbidden
	}
	var metadata AssetMetadata
	metadataValid := json.Unmarshal(v.Metadata, &metadata) == nil
	files, err := q.ListTrainingDatasetFiles(ctx, db.ListTrainingDatasetFilesParams{WorkspaceID: ws, AssetID: v.AssetID, VersionID: v.ID})
	if err != nil {
		return out, err
	}
	reasons := trainingDatasetPreflightReasons(trainingDatasetEligibility{
		PublicationStatus:  v.PublicationStatus,
		VerificationStatus: v.VerificationStatus,
		ReviewStatus:       v.ReviewStatus,
		ManifestDigestOK:   v.ManifestDigest.Valid && trainingDigestValid(v.ManifestDigest.String),
		HasClasses:         metadataValid && len(metadata.Classes) > 0,
		Format:             metadata.Format,
		HasYOLOLayout:      trainingFilesHaveYOLOLayout(files),
		TaskType:           metadata.TaskType,
	}, r.TaskType)
	if len(reasons) > 0 {
		return out, trainingDatasetIneligible(reasons)
	}
	receipts, err := q.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{WorkspaceID: ws, AssetID: v.AssetID, VersionID: v.ID})
	if err != nil {
		return out, err
	}
	actual, verified, err := assetManifest("dataset", v.Metadata, files, receipts)
	if err != nil || !verified || actual != v.ManifestDigest.String {
		reasons = appendTrainingPreflightReason(reasons, TrainingPreflightReason{Code: "manifest_invalid", Message: "数据集清单未通过完整性校验"})
	}
	if len(files) == 0 {
		reasons = appendTrainingPreflightReason(reasons, TrainingPreflightReason{Code: "files_missing", Message: "数据集没有可训练文件"})
	}
	if len(reasons) > 0 {
		return out, trainingDatasetIneligible(reasons)
	}
	manifest := TrainingDatasetManifest{AssetID: v.AssetID, VersionID: v.ID, ManifestDigest: actual, Classes: metadata.Classes, Files: []TrainingManifestFile{}}
	byFile := map[pgtype.UUID]db.AssetObjectReceipt{}
	for _, receipt := range receipts {
		byFile[receipt.FileID] = receipt
	}
	var size int64
	for _, file := range files {
		receipt, ok := byFile[file.ID]
		if !ok {
			reasons = appendTrainingPreflightReason(reasons, TrainingPreflightReason{Code: "object_receipt_missing", Message: "数据文件缺少有效的托管存储收据", Count: 1})
			continue
		}
		if s.Store == nil || receipt.StoreID != s.Store.ID() {
			reasons = appendTrainingPreflightReason(reasons, TrainingPreflightReason{Code: "object_store_mismatch", Message: "数据文件不在当前受管存储中", Count: 1})
			continue
		}
		if !safeTrainingPath(file.RelativePath) {
			reasons = appendTrainingPreflightReason(reasons, TrainingPreflightReason{Code: "file_path_invalid", Message: "数据集包含无效文件路径", Count: 1})
			continue
		}
		candidate := TrainingManifestFile{FileID: file.ID, RelativePath: file.RelativePath, Size: file.SizeBytes.Int64, SHA256: file.Sha256.String, Role: file.Role, StoreID: receipt.StoreID, ObjectKey: receipt.ObjectKey}
		if isYOLOTrainingFile(candidate) {
			manifest.Files = append(manifest.Files, candidate)
		}
		size += file.SizeBytes.Int64
	}
	if len(reasons) > 0 {
		return out, trainingDatasetIneligible(reasons)
	}
	manifest.Files, manifest.SplitManifestDigest = splitTrainingManifest(actual, r.Split, manifest.Files)
	if err := decorateTrainingManifest(&manifest); err != nil {
		return out, err
	}
	if r.BaseModelVersionID != nil {
		id, _ := util.ParseUUID(*r.BaseModelVersionID)
		assetID, e := q.GetTrainingVersionAsset(ctx, db.GetTrainingVersionAssetParams{WorkspaceID: ws, ID: id})
		if e != nil {
			return out, e
		}
		base, e := q.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: assetID})
		if e != nil {
			return out, e
		}
		bv, e := q.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: assetID, ID: id})
		if e != nil {
			return out, e
		}
		if base.Kind != "model" || base.ArchivedAt.Valid || (project.Valid && base.ProjectID != project) || bv.PublicationStatus != "published" || bv.VerificationStatus != "verified" || bv.ReviewStatus == "rejected" {
			return out, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "base_model_ineligible", Message: "基础模型版本不满足训练条件"}})
		}
	}
	workers, err := q.ListTrainingWorkers(ctx, ws)
	if err != nil {
		return out, err
	}
	matching := 0
	for _, worker := range workers {
		if worker.State == "active" && worker.LastHeartbeatAt.Valid && worker.LastHeartbeatAt.Time.After(s.now().Add(-trainingOfflineAfter)) {
			active, activeErr := q.ListWorkerActiveTrainingJobs(ctx, db.ListWorkerActiveTrainingJobsParams{WorkspaceID: ws, WorkerID: worker.ID})
			if activeErr != nil {
				return out, activeErr
			}
			if len(active) >= int(worker.MaxParallelJobs) {
				continue
			}
			used := make([]int32, 0, len(active))
			usedCPU := int32(0)
			for _, job := range active {
				used = append(used, job.AllocatedGpuIndices...)
				var activeRecipe trainingrecipe.Recipe
				if json.Unmarshal(job.Recipe, &activeRecipe) == nil {
					usedCPU += trainingRequestedCPU(activeRecipe)
				}
			}
			var hw TrainingHardware
			var labels map[string]string
			_ = json.Unmarshal(worker.Hardware, &hw)
			_ = json.Unmarshal(worker.Labels, &labels)
			if _, _, ok := allocateTrainingResources(hw, used, usedCPU, r, labels); ok {
				matching++
			}
		}
	}
	if matching == 0 {
		out.Warnings = append(out.Warnings, "no_online_worker")
	}
	out.NormalizedRecipe = r
	out.RecipeDigest = digest
	out.Manifest = manifest
	out.DatasetManifestDigest = actual
	out.SplitManifestDigest = manifest.SplitManifestDigest
	cpuCount := r.Resources.CPUCount
	if cpuCount == 0 {
		cpuCount = 4 * r.Resources.GPUCount
	}
	out.Estimate = TrainingEstimate{GPUMemoryBytes: trainingMinMemory(r), CPUCount: cpuCount, DiskBytes: size*2 + (1 << 30), TimeoutSeconds: r.Resources.TimeoutSeconds, MatchingWorkers: matching}
	return out, nil
}

func decorateTrainingManifest(manifest *TrainingDatasetManifest) error {
	manifest.SplitManifest = append([]TrainingManifestFile(nil), manifest.Files...)
	trainImages, valImages := 0, 0
	for _, file := range manifest.Files {
		if file.Role != "image" || !strings.HasPrefix(path.Clean(file.RelativePath), "images/") {
			continue
		}
		switch file.Split {
		case "train":
			trainImages++
		case "val":
			valImages++
		}
	}
	if trainImages == 0 || valImages == 0 {
		return trainingDatasetIneligible([]TrainingPreflightReason{{Code: "split_empty", Message: "训练切分后 train 与 val 均须至少包含一张图片，请调整数据量或切分比例"}})
	}
	categories := make([]annotation.CocoCategory, 0, len(manifest.Classes))
	for i, name := range manifest.Classes {
		categories = append(categories, annotation.CocoCategory{ID: i + 1, Name: name})
	}
	var data bytes.Buffer
	testPath := ""
	for _, file := range manifest.Files {
		if file.Split == "test" {
			testPath = "images/test"
			break
		}
	}
	if err := annotation.WriteYOLOSplitDataYAML(&data, categories, annotation.YOLOSplitDataYAMLInput{
		Train: "images/train", Val: "images/val", Test: testPath, Manifest: "split_manifest.json",
	}); err != nil {
		return fmt.Errorf("write training data yaml: %w", err)
	}
	manifest.DataYAML = data.String()
	return nil
}

func splitTrainingManifest(manifestDigest string, split trainingrecipe.Split, files []TrainingManifestFile) ([]TrainingManifestFile, string) {
	out := make([]TrainingManifestFile, 0, len(files))
	for _, file := range files {
		if isYOLOTrainingFile(file) {
			out = append(out, file)
		}
	}
	groups := map[string][]int{}
	for i := range out {
		relative := strings.TrimPrefix(path.Clean(out[i].RelativePath), "./")
		parts := strings.Split(relative, "/")
		if len(parts) > 0 && (parts[0] == "images" || parts[0] == "labels") {
			parts = parts[1:]
		}
		if len(parts) > 0 && (parts[0] == "train" || parts[0] == "val" || parts[0] == "test") {
			parts = parts[1:]
		}
		stem := strings.TrimSuffix(strings.Join(parts, "/"), path.Ext(strings.Join(parts, "/")))
		groups[stem] = append(groups[stem], i)
	}
	groupKeys := make([]string, 0, len(groups))
	for key := range groups {
		groupKeys = append(groupKeys, key)
	}
	sort.Slice(groupKeys, func(i, j int) bool {
		a := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", split.Seed, groupKeys[i])))
		b := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", split.Seed, groupKeys[j])))
		return string(a[:]) < string(b[:])
	})
	for index, key := range groupKeys {
		fraction := (float64(index) + 0.5) / float64(max(len(groupKeys), 1))
		target := "val"
		if fraction < split.Train {
			target = "train"
		} else if split.Test > 0 && fraction >= split.Train+split.Val {
			target = "test"
		} else if fraction < split.Train+split.Val {
			target = "val"
		}
		for _, i := range groups[key] {
			out[i].Split = target
		}
	}
	splitInput := struct {
		Manifest string                 `json:"manifest"`
		Split    trainingrecipe.Split   `json:"split"`
		Files    []TrainingManifestFile `json:"files"`
	}{manifestDigest, split, out}
	return out, trainingrecipe.Digest(trainingJSON(splitInput))
}

func normalizedTrainingDatasetFormat(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func isYOLOTrainingFile(file TrainingManifestFile) bool {
	if !safeTrainingPath(file.RelativePath) {
		return false
	}
	relative := file.RelativePath
	switch file.Role {
	case "image":
		return strings.HasPrefix(relative, "images/") && path.Base(relative) != path.Ext(relative) && isYOLOTrainingImagePath(relative)
	case "label":
		return strings.HasPrefix(relative, "labels/") && path.Ext(relative) == ".txt" && path.Base(relative) != ".txt"
	default:
		return false
	}
}

func isYOLOTrainingImagePath(relative string) bool {
	switch strings.ToLower(path.Ext(relative)) {
	case ".bmp", ".dng", ".jpeg", ".jpg", ".mpo", ".png", ".tif", ".tiff", ".webp", ".pfm", ".heic":
		return true
	default:
		return false
	}
}

func trainingFilesHaveYOLOLayout(files []db.AssetFile) bool {
	manifestFiles := make([]TrainingManifestFile, 0, len(files))
	for _, file := range files {
		manifestFiles = append(manifestFiles, TrainingManifestFile{RelativePath: file.RelativePath, Role: file.Role})
	}
	return trainingManifestHasYOLOLayout(manifestFiles)
}

func trainingManifestHasYOLOLayout(files []TrainingManifestFile) bool {
	images := map[string]bool{}
	labels := map[string]bool{}
	for _, file := range files {
		if !isYOLOTrainingFile(file) || !safeTrainingPath(file.RelativePath) {
			continue
		}
		relative := strings.TrimPrefix(path.Clean(file.RelativePath), "./")
		if file.Role == "image" {
			stem := strings.TrimSuffix(strings.TrimPrefix(relative, "images/"), path.Ext(relative))
			images[stem] = true
		} else if file.Role == "label" {
			stem := strings.TrimSuffix(strings.TrimPrefix(relative, "labels/"), path.Ext(relative))
			labels[stem] = true
		}
	}
	if len(images) == 0 || len(labels) == 0 {
		return false
	}
	for stem := range images {
		if !labels[stem] {
			return false
		}
	}
	return true
}

func safeTrainingPath(p string) bool {
	return p != "" && len(p) <= 512 && p == path.Clean(p) && p != "." && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "../") && !strings.ContainsAny(p, "\\:\x00\r\n")
}
