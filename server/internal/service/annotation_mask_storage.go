package service

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/assetstore"
)

func AnnotationMaskObjectKeyPrefix(workspaceID, taskID, itemID pgtype.UUID) string {
	return fmt.Sprintf("annotation-masks/%s/%s/%s/", uuidToStr(workspaceID), uuidToStr(taskID), uuidToStr(itemID))
}

func StoreAnnotationMaskPNG(ctx context.Context, transfers *AssetTransferService, workspaceID, taskID, itemID pgtype.UUID, data []byte) (assetstore.Receipt, error) {
	if transfers == nil || transfers.Bytes == nil {
		return assetstore.Receipt{}, ErrAssetStorageDisabled
	}
	key := AnnotationMaskObjectKeyPrefix(workspaceID, taskID, itemID) + uuid.NewString() + ".png"
	return transfers.StoreBytes(ctx, key, data)
}
