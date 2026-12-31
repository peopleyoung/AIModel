"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { trainingKeys } from "@multica/core/api/training-queries";
import { assetDetailOptions, assetKeys, type AssetRecord, type AssetVersion } from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import { AppLink, currentPath, useNavigation } from "../navigation";
import { withSource } from "../navigation/source-link";

export function AnnotateLink({ asset, version }: Pick<AssetRecord, "asset" | "version">) {
  const { t } = useT("assets");
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  if (asset.archivedAt || asset.kind !== "dataset" || version.publicationStatus !== "published" || version.verificationStatus !== "verified") return null;
  const params = new URLSearchParams({ asset_id: asset.id, version_id: version.id });
  if (asset.projectId) params.set("project_id", asset.projectId);
  return <AppLink href={withSource(paths.annotations() + "?" + params, currentPath(nav))}
    className="inline-flex items-center rounded-md border px-2 py-1 text-caption hover:bg-accent">{t($ => $.flow.annotate)}</AppLink>;
}

function published(version: AssetVersion) {
  return version.publicationStatus === "published" && version.verificationStatus === "verified" && version.reviewStatus === "approved";
}

export async function findYOLO(wsId: string, assetId: string, source: string) {
  let cursor = "";
  const seen = new Set<string>();
  do {
    seen.add(cursor);
    const page = await api.getAssetLineage(wsId, assetId, cursor);
    for (const link of page.items) {
      if (link.kind !== "derived_from" || link.sourceVersionId !== source) continue;
      const target = await api.getAsset(wsId, assetId, link.versionId);
      if (target && target.version.id === link.versionId && published(target.version) &&
        target.version.metadata.format.trim().toLowerCase() === "yolo") return target.version.id;
    }
    cursor = page.nextCursor;
  } while (cursor && !seen.has(cursor));
  return null;
}

export function TrainingActions({ assetId, versionId }: { assetId: string; versionId: string }) {
  const wsId = useWorkspaceId();
  const { role } = useCurrentMember(wsId);
  const admin = role === "owner" || role === "admin";
  const nav = useNavigation();
  const paths = useWorkspacePaths();
  const { t } = useT("assets");
  const client = useQueryClient();
  const source = useQuery(assetDetailOptions(wsId, assetId, versionId));
  const version = source.data?.version;
  const eligible = !!version && !source.data?.asset.archivedAt && published(version) &&
    version.metadata.format.trim().toLowerCase() === "coco" &&
    ["detection", "segmentation", "yolo_detect", "yolo_seg"].includes(version.metadata.taskType.trim().toLowerCase());
  const key = [...assetKeys.detail(wsId, assetId, versionId), "derived-yolo"];
  const derived = useQuery({ queryKey: key, queryFn: () => findYOLO(wsId, assetId, versionId), enabled: eligible });
  const derive = useMutation({
    mutationFn: () => api.deriveYOLOTrainingDataset(wsId, assetId, versionId),
    onSuccess: async result => {
      client.setQueryData(key, result.version_id);
      await client.invalidateQueries({ queryKey: trainingKeys.datasets(wsId) });
    },
  });
  if (!eligible) return null;
  const target = derived.data || derive.data?.version_id;
  const href = target ? withSource(paths.training() + "?create=1&dataset_version_id=" + encodeURIComponent(target), currentPath(nav)) : "";
  return <div className="flex flex-wrap items-center gap-2 text-caption">
    {!target && <Button size="sm" variant="outline" disabled={!admin || !derived.isSuccess || derived.isFetching || derive.isPending}
      onClick={() => derive.mutate()}>{t($ => $.flow.derive)}</Button>}
    {!target && !admin && <span>{t($ => $.flow.admin)}</span>}
    {derived.isError && <Button size="sm" variant="ghost" onClick={() => derived.refetch()}>{t($ => $.retry)}</Button>}
    {derive.isError && <span role="alert">{t($ => $.flow.failed)}</span>}
    {target ? <AppLink className="rounded-md border px-2 py-1 hover:bg-accent" href={href}>{t($ => $.flow.train)}</AppLink> :
      <Button size="sm" variant="outline" disabled>{t($ => $.flow.train)}</Button>}
  </div>;
}
