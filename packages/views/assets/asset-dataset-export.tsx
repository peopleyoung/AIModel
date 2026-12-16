"use client";

import { useState } from "react";
import { Download } from "lucide-react";
import { useMutation } from "@tanstack/react-query";
import { api, ApiError } from "@multica/core/api";
import type { AssetDetail, DatasetExportFormat } from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { downloadURL } from "../platform/download-url";
import { useT } from "../i18n";
import { AssetSelect } from "./asset-controls";

export function AssetDatasetExport({ detail }: { detail: AssetDetail }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const { available, formats } = detail.datasetExport;
  const defaultFormat: DatasetExportFormat = formats[0] ?? "coco";
  const [format, setFormat] = useState<DatasetExportFormat>(defaultFormat);
  const [includeImages, setIncludeImages] = useState(true);

  const selectedFormat: DatasetExportFormat = formats.includes(format) ? format : defaultFormat;

  const formatLabels: Record<DatasetExportFormat, string> = {
    coco: t($ => $.dataset_export.formats.coco),
    voc: t($ => $.dataset_export.formats.voc),
    yolo: t($ => $.dataset_export.formats.yolo),
    yolo_seg: t($ => $.dataset_export.formats.yolo_seg),
  };

  const mutation = useMutation({
    mutationFn: async () => {
      const grant = await api.mintDatasetExportDownload(
        wsId,
        detail.asset.id,
        detail.version.id,
        selectedFormat,
        includeImages,
      );
      const url = resolvePublicFileUrl(grant.downloadPath);
      if (!url) throw new Error("Missing export download URL");
      await downloadURL(url);
    },
    gcTime: 0,
  });

  if (!available || formats.length === 0) return null;

  const options = formats.map((f) => ({ value: f, label: formatLabels[f] }));
  const errorMessage =
    mutation.error instanceof ApiError && mutation.error.message
      ? mutation.error.message
      : t($ => $.dataset_export.failed);

  return (
    <section className="space-y-3 rounded-lg border p-4">
      <h2 className="text-title-sm font-medium">{t($ => $.dataset_export.title)}</h2>
      <div className="flex flex-wrap items-end gap-4">
        <div className="w-56">
          <AssetSelect
            label={t($ => $.dataset_export.format)}
            value={selectedFormat}
            onChange={(value) => {
              if (formats.includes(value as DatasetExportFormat)) {
                setFormat(value as DatasetExportFormat);
              }
            }}
            options={options}
          />
        </div>
        <label className="flex h-9 cursor-pointer items-center gap-2 text-body">
          <Checkbox
            checked={includeImages}
            onCheckedChange={(checked) => setIncludeImages(checked === true)}
          />
          <span>{t($ => $.dataset_export.include_images)}</span>
        </label>
        <Button
          size="sm"
          disabled={mutation.isPending}
          aria-busy={mutation.isPending}
          onClick={() => mutation.mutate()}
        >
          <Download className="size-4" />
          {mutation.isPending ? t($ => $.dataset_export.downloading) : t($ => $.dataset_export.download_zip)}
        </Button>
      </div>
      {mutation.isError && (
        <p role="alert" className="text-caption text-destructive">
          {errorMessage}
        </p>
      )}
    </section>
  );
}
