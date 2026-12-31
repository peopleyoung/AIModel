package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/annotation"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

const maxTrainingCocoBytes = 64 << 20

type derivedTrainingDatasetFile struct {
	file    db.CreateAssetFileParams
	receipt db.CreateAssetObjectReceiptParams
}

// DeriveYOLODataset creates a new, trainable YOLO version from a published,
// verified and approved COCO dataset version. Source objects and metadata are
// only read. Image objects are linked by immutable managed receipts while the
// generated labels are stored as new managed objects.
func (s *TrainingService) DeriveYOLODataset(ctx context.Context, ws, project, actor, assetID, sourceVersionID pgtype.UUID) (TrainingDatasetView, error) {
	if s.Queries == nil || s.TxStarter == nil || s.Transfers == nil || s.Transfers.Bytes == nil || !ws.Valid || !actor.Valid || !assetID.Valid || !sourceVersionID.Valid {
		return TrainingDatasetView{}, ErrTrainingInvalid
	}
	asset, err := s.Queries.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: assetID})
	if err != nil {
		return TrainingDatasetView{}, err
	}
	if asset.Kind != "dataset" || asset.ArchivedAt.Valid {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_dataset_invalid", Message: "只能从未归档的数据集资产派生 YOLO 版本"}})
	}
	if project.Valid && asset.ProjectID != project {
		return TrainingDatasetView{}, ErrTrainingForbidden
	}
	source, err := s.Queries.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: assetID, ID: sourceVersionID})
	if err != nil {
		return TrainingDatasetView{}, err
	}
	if err := validateYOLODerivationSource(source); err != nil {
		return TrainingDatasetView{}, err
	}
	var sourceMetadata AssetMetadata
	if json.Unmarshal(source.Metadata, &sourceMetadata) != nil || !strings.EqualFold(strings.TrimSpace(sourceMetadata.Format), annotation.FormatCOCO) {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_format_invalid", Message: "源数据集版本必须是 COCO 格式"}})
	}
	if _, ok := NormalizeTrainingTaskType(sourceMetadata.TaskType); !ok {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_task_type_invalid", Message: "源 COCO 版本缺少受支持的 detection 或 segmentation 任务类型"}})
	}
	files, err := ListAllAssetFiles(ctx, s.Queries, ws, assetID, sourceVersionID)
	if err != nil {
		return TrainingDatasetView{}, err
	}
	receipts, err := s.Queries.ListActiveAssetObjectReceipts(ctx, db.ListActiveAssetObjectReceiptsParams{WorkspaceID: ws, AssetID: assetID, VersionID: sourceVersionID})
	if err != nil {
		return TrainingDatasetView{}, err
	}
	actualDigest, verified, err := assetManifest(asset.Kind, source.Metadata, files, receipts)
	if err != nil || !verified || !source.ManifestDigest.Valid || actualDigest != source.ManifestDigest.String {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_manifest_invalid", Message: "源 COCO 版本的完整清单校验未通过"}})
	}
	fileByPath := make(map[string]db.AssetFile, len(files))
	receiptByFile := make(map[pgtype.UUID]db.AssetObjectReceipt, len(receipts))
	receiptByKey := make(map[string]db.AssetObjectReceipt, len(receipts))
	for _, file := range files {
		fileByPath[annotation.CleanRelativePath(file.RelativePath)] = file
	}
	for _, receipt := range receipts {
		receiptByFile[receipt.FileID] = receipt
		receiptByKey[receipt.ObjectKey] = receipt
	}
	cocoFile, ok := fileByPath["annotations/coco.json"]
	if !ok {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_coco_missing", Message: "源版本缺少 annotations/coco.json"}})
	}
	cocoReceipt, ok := receiptByFile[cocoFile.ID]
	if !ok || cocoReceipt.StoreID != s.Transfers.Bytes.ID() || cocoReceipt.SizeBytes > maxTrainingCocoBytes {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_coco_invalid", Message: "源 annotations/coco.json 缺少有效的受管存储收据或超过大小限制"}})
	}
	cocoBytes, err := s.readVerifiedTrainingObject(ctx, cocoReceipt, maxTrainingCocoBytes)
	if err != nil {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_coco_invalid", Message: "源 annotations/coco.json 完整性校验失败"}})
	}
	doc, err := annotation.ParseCocoDoc(cocoBytes)
	if err != nil || len(doc.Categories) == 0 {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_coco_invalid", Message: "源 annotations/coco.json 无效或类别为空"}})
	}

	imageFiles := make(map[int]db.AssetFile, len(doc.Images))
	imageReceipts := make(map[int]db.AssetObjectReceipt, len(doc.Images))
	normalizedImageNames := make(map[int]string, len(doc.Images))
	targetPaths := make(map[string]struct{}, len(doc.Images))
	labelStems := make(map[string]struct{}, len(doc.Images))
	for _, image := range doc.Images {
		sourceRelative := annotation.CleanRelativePath(image.FileName)
		targetRelative, valid := normalizeTrainingCOCOImagePath(image.FileName)
		if !valid || !safeTrainingPath(sourceRelative) || !safeTrainingPath(path.Join("images", targetRelative)) {
			return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_image_invalid", Message: "COCO 清单包含无效图片路径"}})
		}
		stem := annotation.ImageStem(targetRelative)
		if _, exists := targetPaths[targetRelative]; exists {
			return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_image_invalid", Message: "COCO 图片路径规范化后发生冲突"}})
		}
		if _, exists := labelStems[stem]; exists {
			return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_image_invalid", Message: "COCO 图片标签 stem 规范化后发生冲突"}})
		}
		targetPaths[targetRelative] = struct{}{}
		labelStems[stem] = struct{}{}
		normalizedImageNames[image.ID] = targetRelative
		file, found := fileByPath[sourceRelative]
		receipt, hasReceipt := receiptByFile[file.ID]
		if !found || (file.Role != "image" && file.Role != "data") || !hasReceipt || receipt.StoreID != s.Transfers.Bytes.ID() {
			return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_image_missing", Message: "COCO 清单引用的图片缺少有效的图片文件或受管存储收据"}})
		}
		imageFiles[image.ID] = file
		imageReceipts[image.ID] = receipt
	}
	normalizedDoc := doc
	normalizedDoc.Images = append([]annotation.CocoImage(nil), doc.Images...)
	for i := range normalizedDoc.Images {
		normalizedDoc.Images[i].FileName = normalizedImageNames[normalizedDoc.Images[i].ID]
	}

	maskPrefix := "annotation-masks/" + ws.String() + "/"
	maskDigests := make(map[string]string)
	taskType, _ := NormalizeTrainingTaskType(sourceMetadata.TaskType)
	if taskType == "yolo_seg" {
		for _, ann := range doc.Annotations {
			mask := ann.Segmentation
			if mask.Kind != "png_ref" {
				continue
			}
			digest := strings.ToLower(mask.SHA256)
			if existing, exists := maskDigests[mask.ObjectKey]; exists && existing != digest {
				return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_mask_invalid", Message: "源 COCO 标注对同一 PNG mask 记录了不一致的摘要"}})
			}
			maskDigests[mask.ObjectKey] = digest
		}
	}
	var maskReadErr error
	maskLoader := func(objectKey string) ([]byte, error) {
		var data []byte
		var err error
		if receipt, found := receiptByKey[objectKey]; found && receipt.StoreID == s.Transfers.Bytes.ID() {
			data, err = s.readVerifiedTrainingObject(ctx, receipt, maxTrainingCocoBytes)
		} else if strings.HasPrefix(objectKey, maskPrefix) && trainingDigestValid(maskDigests[objectKey]) {
			// Annotation overflow PNGs are managed separately from asset-file
			// receipts. The verified COCO document carries their SHA-256.
			data, err = s.readTrainingObject(ctx, objectKey, maxTrainingCocoBytes)
		} else {
			err = fmt.Errorf("mask object is not linked to the source version or a verified workspace annotation")
		}
		if digest := maskDigests[objectKey]; err == nil && digest != "" {
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != digest {
				err = fmt.Errorf("mask object digest mismatch")
			}
		}
		if err != nil {
			maskReadErr = err
		}
		return data, err
	}
	metadata, labelFiles, err := buildTrainingYOLODerivative(sourceMetadata, normalizedDoc, maskLoader)
	if maskReadErr != nil {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_mask_invalid", Message: "源 COCO 标注引用的 PNG mask 无法读取或完整性校验失败"}})
	}
	if err != nil {
		return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_coco_invalid", Message: "源 COCO 标注无法转换为 YOLO 标签"}})
	}
	labelsByPath := make(map[string][]byte, len(labelFiles))
	for _, label := range labelFiles {
		if !safeTrainingPath(label.RelativePath) {
			return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_coco_invalid", Message: "转换结果包含无效标签路径"}})
		}
		labelsByPath[label.RelativePath] = label.Data
	}

	versionID := dbid.NewV7()
	versionLabel := fmt.Sprintf("%s-yolo-%s", source.Label, versionID.String())
	metadata.SourceVersionID = sourceVersionID.String()
	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return TrainingDatasetView{}, err
	}
	derivedFiles := make([]derivedTrainingDatasetFile, 0, len(doc.Images)*2)
	cleanupIDs := make([]pgtype.UUID, 0, len(labelFiles))
	for _, image := range doc.Images {
		cleanName := normalizedImageNames[image.ID]
		imageFile := imageFiles[image.ID]
		imageReceipt := imageReceipts[image.ID]
		newImageFileID := dbid.NewV7()
		derivedFiles = append(derivedFiles, derivedTrainingDatasetFile{
			file:    db.CreateAssetFileParams{ID: newImageFileID, WorkspaceID: ws, AssetID: assetID, VersionID: versionID, RelativePath: path.Join("images", cleanName), Role: "image", SizeBytes: imageFile.SizeBytes, Sha256: imageFile.Sha256, ContentType: imageFile.ContentType},
			receipt: db.CreateAssetObjectReceiptParams{ID: dbid.NewV7(), WorkspaceID: ws, AssetID: assetID, VersionID: versionID, FileID: newImageFileID, StoreID: imageReceipt.StoreID, ObjectKey: imageReceipt.ObjectKey, SizeBytes: imageReceipt.SizeBytes, Sha256: imageReceipt.Sha256},
		})
		labelPath := "labels/" + annotation.ImageStem(cleanName) + ".txt"
		labelData, found := labelsByPath[labelPath]
		if !found {
			return TrainingDatasetView{}, trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_coco_invalid", Message: "COCO 图片未生成对应的 YOLO 标签文件"}})
		}
		labelFileID := dbid.NewV7()
		objectKey := fmt.Sprintf("assets/%s/%s/%s/%s", ws.String(), assetID.String(), versionID.String(), labelFileID.String())
		if err := s.Queries.ScheduleAssetCleanup(ctx, db.ScheduleAssetCleanupParams{ID: labelFileID, WorkspaceID: ws, StoreID: s.Transfers.Bytes.ID(), ObjectKey: objectKey, NotBefore: trainingTime(s.now().Add(time.Hour))}); err != nil {
			return TrainingDatasetView{}, err
		}
		storedReceipt, err := s.Transfers.StoreBytes(ctx, objectKey, labelData)
		if err != nil {
			return TrainingDatasetView{}, err
		}
		labelDigest := sha256.Sum256(labelData)
		labelSHA := hex.EncodeToString(labelDigest[:])
		derivedFiles = append(derivedFiles, derivedTrainingDatasetFile{
			file:    db.CreateAssetFileParams{ID: labelFileID, WorkspaceID: ws, AssetID: assetID, VersionID: versionID, RelativePath: labelPath, Role: "label", SizeBytes: pgtype.Int8{Int64: int64(len(labelData)), Valid: true}, Sha256: pgtype.Text{String: labelSHA, Valid: true}, ContentType: "text/plain"},
			receipt: db.CreateAssetObjectReceiptParams{ID: dbid.NewV7(), WorkspaceID: ws, AssetID: assetID, VersionID: versionID, FileID: labelFileID, StoreID: storedReceipt.StoreID, ObjectKey: storedReceipt.Key, SizeBytes: storedReceipt.Size, Sha256: storedReceipt.SHA256},
		})
		cleanupIDs = append(cleanupIDs, labelFileID)
	}

	var created db.AssetVersion
	err = s.transaction(ctx, ws, func(q *db.Queries) error {
		if _, err := q.LockAsset(ctx, db.LockAssetParams{WorkspaceID: ws, ID: assetID}); err != nil {
			return err
		}
		currentAsset, err := q.GetAsset(ctx, db.GetAssetParams{WorkspaceID: ws, ID: assetID})
		if err != nil {
			return err
		}
		if currentAsset.Kind != "dataset" || currentAsset.ArchivedAt.Valid || (project.Valid && currentAsset.ProjectID != project) {
			return ErrTrainingForbidden
		}
		currentSource, err := q.GetAssetVersion(ctx, db.GetAssetVersionParams{WorkspaceID: ws, AssetID: assetID, ID: sourceVersionID})
		if err != nil {
			return err
		}
		if err := validateYOLODerivationSource(currentSource); err != nil || !bytes.Equal(currentSource.Metadata, source.Metadata) || currentSource.ManifestDigest != source.ManifestDigest {
			return ErrTrainingConflict
		}
		created, err = q.CreateAssetVersion(ctx, db.CreateAssetVersionParams{ID: versionID, WorkspaceID: ws, AssetID: assetID, Label: versionLabel, Metadata: metadataJSON, SourceSummary: "YOLO training dataset derived from COCO version " + sourceVersionID.String(), CreatedBy: actor})
		if err != nil {
			return err
		}
		for _, item := range derivedFiles {
			item.file.VersionID = versionID
			item.receipt.VersionID = versionID
			if err := q.CreateAssetFile(ctx, item.file); err != nil {
				return err
			}
			if _, err := q.CreateAssetObjectReceipt(ctx, item.receipt); err != nil {
				return err
			}
			if err := q.VerifyAssetFile(ctx, db.VerifyAssetFileParams{WorkspaceID: ws, ID: item.file.ID, SizeBytes: item.file.SizeBytes, Sha256: item.file.Sha256}); err != nil {
				return err
			}
		}
		if err := q.CreateAssetRelation(ctx, db.CreateAssetRelationParams{ID: dbid.NewV7(), WorkspaceID: ws, AssetID: assetID, VersionID: versionID, SourceVersionID: sourceVersionID, Kind: "derived_from"}); err != nil {
			return err
		}
		verifiedVersion, err := RefreshAssetManifest(ctx, q, created)
		if err != nil {
			return fmt.Errorf("derived YOLO manifest verification failed: %w", err)
		}
		if !verifiedVersion.ManifestDigest.Valid || verifiedVersion.VerificationStatus != "verified" {
			return fmt.Errorf("derived YOLO manifest verification did not produce verified evidence")
		}
		created, err = q.MarkAssetVersionPublishedApproved(ctx, db.MarkAssetVersionPublishedApprovedParams{WorkspaceID: ws, AssetID: assetID, ID: versionID, ManifestDigest: verifiedVersion.ManifestDigest})
		if err != nil {
			return err
		}
		if len(cleanupIDs) > 0 {
			settled, err := q.CompleteAssetCleanupIntents(ctx, db.CompleteAssetCleanupIntentsParams{WorkspaceID: ws, Ids: cleanupIDs})
			if err != nil {
				return fmt.Errorf("derived YOLO object cleanup settlement failed: %w", err)
			}
			if settled != int64(len(cleanupIDs)) {
				return fmt.Errorf("derived YOLO object cleanup settlement count mismatch")
			}
		}
		if err := q.TouchAsset(ctx, db.TouchAssetParams{WorkspaceID: ws, ID: assetID}); err != nil {
			return err
		}
		return q.CreateAssetAudit(ctx, db.CreateAssetAuditParams{ID: dbid.NewV7(), WorkspaceID: ws, AssetID: assetID, VersionID: versionID, ActorID: actor, Action: "derived_yolo", Revision: pgtype.Int8{Int64: created.Revision, Valid: true}})
	})
	if err != nil {
		return TrainingDatasetView{}, err
	}
	return TrainingDatasetView{
		AssetID: assetID, VersionID: created.ID, Name: asset.Name, VersionLabel: created.Label,
		PublicationStatus: created.PublicationStatus, VerificationStatus: created.VerificationStatus, ReviewStatus: created.ReviewStatus,
		Format: metadata.Format, TaskType: metadata.TaskType, ManifestDigest: created.ManifestDigest.String, Classes: metadata.Classes, SampleCount: len(doc.Images),
		Eligible: true, BlockingReasons: []string{},
	}, nil
}

func buildTrainingYOLODerivative(sourceMetadata AssetMetadata, doc annotation.CocoDoc, maskLoader func(string) ([]byte, error)) (AssetMetadata, []annotation.YOLOLabelFile, error) {
	if !strings.EqualFold(strings.TrimSpace(sourceMetadata.Format), annotation.FormatCOCO) {
		return AssetMetadata{}, nil, fmt.Errorf("source dataset format is not COCO")
	}
	taskType, ok := NormalizeTrainingTaskType(sourceMetadata.TaskType)
	if !ok {
		return AssetMetadata{}, nil, fmt.Errorf("source dataset task type is unsupported")
	}
	labelFiles, _, err := annotation.CocoYOLOLabelFiles(doc, taskType == "yolo_seg", maskLoader)
	if err != nil {
		return AssetMetadata{}, nil, err
	}
	classes := make([]string, 0, len(doc.Categories))
	for _, category := range annotation.SortedCategories(doc) {
		classes = append(classes, category.Name)
	}
	sampleCount := int64(len(doc.Images))
	return AssetMetadata{
		Format: "yolo", Framework: "ultralytics", TaskType: taskType,
		SampleCount: &sampleCount, Classes: classes,
	}, labelFiles, nil
}

func normalizeTrainingCOCOImagePath(fileName string) (string, bool) {
	cleanName := annotation.CleanRelativePath(fileName)
	if !safeTrainingPath(cleanName) {
		return "", false
	}
	cleanName = strings.TrimPrefix(cleanName, "images/")
	if !safeTrainingPath(cleanName) || !isYOLOTrainingImagePath(cleanName) {
		return "", false
	}
	for _, part := range strings.Split(cleanName, "/") {
		if part == "images" {
			return "", false
		}
	}
	return cleanName, true
}

func validateYOLODerivationSource(source db.AssetVersion) error {
	if source.PublicationStatus != "published" || source.VerificationStatus != "verified" || source.ReviewStatus != "approved" {
		return trainingDatasetIneligible([]TrainingPreflightReason{{Code: "source_version_unavailable", Message: "仅能从已发布、已验证且已审核通过的 COCO 版本派生"}})
	}
	return nil
}

func (s *TrainingService) readVerifiedTrainingObject(ctx context.Context, receipt db.AssetObjectReceipt, maxBytes int64) ([]byte, error) {
	data, err := s.readTrainingObject(ctx, receipt.ObjectKey, maxBytes)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != receipt.SizeBytes {
		return nil, fmt.Errorf("managed object size mismatch")
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != receipt.Sha256 {
		return nil, fmt.Errorf("managed object digest mismatch")
	}
	return data, nil
}

func (s *TrainingService) readTrainingObject(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	rc, err := s.Transfers.OpenBytes(ctx, key)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	closeErr := rc.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("managed object exceeds size limit")
	}
	return data, nil
}
