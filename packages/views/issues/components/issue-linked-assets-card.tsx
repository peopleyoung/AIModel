"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, Database, Box, ExternalLink } from "lucide-react";
import { useTranslation } from "react-i18next";
import { issueAssetsOptions } from "@multica/core/issues";
import type { IssueLinkedAssetItem } from "@multica/core/assets";
import { useWorkspacePaths } from "@multica/core/paths";
import { Badge } from "@multica/ui/components/ui/badge";
import { useNavigation } from "../../navigation";

interface IssueLinkedAssetsCardProps {
  workspaceId: string;
  issueId: string;
  compact?: boolean;
}

function AssetKindIcon({ kind }: { kind: IssueLinkedAssetItem["kind"] }) {
  if (kind === "model") {
    return <Box className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />;
  }
  return <Database className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />;
}

export function IssueLinkedAssetsCard({
  workspaceId,
  issueId,
  compact = false,
}: IssueLinkedAssetsCardProps) {
  const { t } = useTranslation("issues");
  const nav = useNavigation();
  const paths = useWorkspacePaths();
  const [open, setOpen] = useState(true);

  const { data, isLoading, isError } = useQuery(
    issueAssetsOptions(workspaceId, issueId),
  );

  const inputs = data?.inputs ?? [];
  const outputs = data?.outputs ?? [];
  const totalCount = inputs.length + outputs.length;

  const sourceLabel = (source: string): string => {
    switch (source) {
      case "asset_location":
        return t(($) => $.linked_assets.sources.asset_location);
      case "asset_import_proposal":
        return t(($) => $.linked_assets.sources.asset_import_proposal);
      case "annotation_task":
        return t(($) => $.linked_assets.sources.annotation_task);
      case "dataset_processing_job":
        return t(($) => $.linked_assets.sources.dataset_processing_job);
      case "training_job":
        return t(($) => $.linked_assets.sources.training_job);
      case "evaluation_job":
        return t(($) => $.linked_assets.sources.evaluation_job);
      case "conversion_job":
        return t(($) => $.linked_assets.sources.conversion_job);
      default:
        return source;
    }
  };

  const kindLabel = (kind: IssueLinkedAssetItem["kind"]): string => {
    if (kind === "dataset") return t(($) => $.linked_assets.kinds.dataset);
    if (kind === "model") return t(($) => $.linked_assets.kinds.model);
    return t(($) => $.linked_assets.kinds.unknown);
  };

  const handleOpenAsset = (item: IssueLinkedAssetItem) => {
    nav.push(paths.assetDetail(item.assetId, item.versionId || undefined));
  };

  if (compact) {
    if (isLoading || isError || totalCount === 0) return null;
    const allItems = [
      ...inputs.map((item) => ({ item, role: "input" as const })),
      ...outputs.map((item) => ({ item, role: "output" as const })),
    ];
    return (
      <div
        className="mt-3 flex flex-wrap items-center gap-1.5 rounded-md border bg-muted/20 px-2.5 py-2"
        data-testid="issue-linked-assets-compact"
      >
        <span className="text-caption font-medium text-muted-foreground mr-1">
          {t(($) => $.linked_assets.title)} ({totalCount})
        </span>
        {allItems.map(({ item, role }) => (
          <button
            key={`${role}:${item.assetId}:${item.versionId}`}
            type="button"
            onClick={() => handleOpenAsset(item)}
            className="inline-flex items-center gap-1 rounded border bg-background px-2 py-0.5 text-caption hover:bg-accent transition-colors"
            title={t(($) => $.linked_assets.view_asset)}
          >
            <AssetKindIcon kind={item.kind} />
            <span className="max-w-[140px] truncate font-medium">
              {item.assetName || item.assetId}
            </span>
            {item.versionLabel && (
              <span className="text-muted-foreground">{item.versionLabel}</span>
            )}
          </button>
        ))}
      </div>
    );
  }

  const renderItem = (item: IssueLinkedAssetItem, role: "input" | "output") => (
    <button
      key={`${role}:${item.assetId}:${item.versionId}`}
      type="button"
      onClick={() => handleOpenAsset(item)}
      className="group flex w-full items-start gap-2 rounded-md border border-transparent px-2 py-1.5 text-left transition-colors hover:border-border hover:bg-accent/60"
      data-testid={`issue-linked-asset-${role}-${item.assetId}-${item.versionId || "latest"}`}
    >
      <div className="mt-0.5">
        <AssetKindIcon kind={item.kind} />
      </div>
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5">
          <span className="truncate text-caption font-medium text-foreground">
            {item.assetName || item.assetId}
          </span>
          {item.versionLabel && (
            <Badge variant="outline" className="h-4 px-1 text-[10px] font-normal shrink-0">
              {item.versionLabel}
            </Badge>
          )}
          <ExternalLink className="ml-auto h-3 w-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100" />
        </div>
        <div className="mt-0.5 flex flex-wrap items-center gap-1">
          <Badge variant="secondary" className="h-4 px-1 text-[10px] font-normal">
            {kindLabel(item.kind)}
          </Badge>
          {item.sources.map((src) => (
            <span
              key={src}
              className="text-[11px] text-muted-foreground"
            >
              {sourceLabel(src)}
            </span>
          ))}
        </div>
      </div>
    </button>
  );

  return (
    <div data-testid="issue-linked-assets-card">
      <button
        type="button"
        className={`flex w-full items-center gap-1 rounded-md px-2 py-1 text-caption font-medium transition-colors mb-1 hover:bg-accent/70 ${open ? "" : "text-muted-foreground hover:text-foreground"}`}
        onClick={() => setOpen((prev) => !prev)}
      >
        {open ? (
          <ChevronDown className="h-3.5 w-3.5 text-muted-foreground" />
        ) : (
          <ChevronRight className="h-3.5 w-3.5 text-muted-foreground" />
        )}
        <span>{t(($) => $.linked_assets.title)}</span>
        {totalCount > 0 && (
          <Badge variant="secondary" className="ml-auto h-4 px-1.5 text-[10px] font-normal">
            {totalCount}
          </Badge>
        )}
      </button>

      {open && (
        <div className="space-y-2.5 px-1">
          {isLoading ? (
            <div className="px-2 py-1 text-caption text-muted-foreground">
              {t(($) => $.linked_assets.loading)}
            </div>
          ) : isError ? (
            <div className="px-2 py-1 text-caption text-muted-foreground">
              {t(($) => $.linked_assets.load_error)}
            </div>
          ) : totalCount === 0 ? (
            <div className="px-2 py-1 text-caption text-muted-foreground">
              {t(($) => $.linked_assets.empty)}
            </div>
          ) : (
            <>
              {inputs.length > 0 && (
                <div className="space-y-1">
                  <div className="px-2 text-[11px] font-medium text-muted-foreground">
                    {t(($) => $.linked_assets.inputs)}
                  </div>
                  <div className="space-y-1">
                    {inputs.map((item) => renderItem(item, "input"))}
                  </div>
                </div>
              )}
              {outputs.length > 0 && (
                <div className="space-y-1">
                  <div className="px-2 text-[11px] font-medium text-muted-foreground">
                    {t(($) => $.linked_assets.outputs)}
                  </div>
                  <div className="space-y-1">
                    {outputs.map((item) => renderItem(item, "output"))}
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      )}
    </div>
  );
}
