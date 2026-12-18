"use client";

import { useState, type FormEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import { Database } from "lucide-react";
import { assetListOptions, type AssetFilters } from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { CollectionPageHeader, CollectionPageState } from "../layout/collection-page";
import { AppLink, useNavigation } from "../navigation";
import { useLocale, useT } from "../i18n";
import { AssetField, AssetSelect, AssetStatuses, useAssetLabels } from "./asset-controls";
import { AssetQuickImportDialog } from "./asset-quick-import";
import {
  DataProcessingJobsBanner,
  DatasetMergeDialog,
  VideoExtractDialog,
} from "./data-processing-dialogs";

const filterKeys = ["search", "kind", "publication", "format", "framework", "taskType", "verification", "review", "projectId", "tag", "sort"] as const;
export function AssetsPage() {
  const { t } = useT("assets");
  const locale = useLocale();
  const wsId = useWorkspaceId();
  const projects = useQuery(projectListOptions(wsId));
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const filters: AssetFilters = {};
  for (const key of filterKeys) {
    const value = nav.searchParams.get(key);
    if (value) filters[key] = value;
  }
  const cursor = nav.searchParams.get("cursor") ?? "";
  const result = useQuery(assetListOptions(wsId, filters, cursor));
  const navigate = (values: AssetFilters, nextCursor = "") => {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(values)) if (value) params.set(key, value);
    if (nextCursor) params.set("cursor", nextCursor);
    nav.push(`${paths.assets()}${params.size ? `?${params}` : ""}`);
  };
  return <div className="flex min-h-0 flex-1 flex-col">
    <CollectionPageHeader
      icon={Database}
      title={t($ => $.title)}
      actions={
        <div className="flex flex-wrap items-center gap-2">
          <VideoExtractDialog />
          <DatasetMergeDialog />
          <AssetQuickImportDialog />
        </div>
      }
    />
    <div className="flex-1 overflow-auto p-4 md:p-6">
      <DataProcessingJobsBanner />
      <AssetFiltersForm key={nav.searchParams.toString()} filters={filters} onApply={navigate} />
      {result.isPending ? <p role="status" className="py-8 text-body text-muted-foreground">{t($ => $.loading)}</p> : result.isError ?
        <CollectionPageState icon={Database} title={t($ => $.error)} role="alert" tone="destructive" actions={<Button variant="outline" onClick={() => result.refetch()}>{t($ => $.retry)}</Button>} /> :
        result.data.items.length === 0 ? <CollectionPageState icon={Database} title={t($ => $.empty)} /> : <>
          <ul className="divide-y rounded-lg border">
            {result.data.items.map(({ asset, version }) => <li key={asset.id}>
              <AppLink href={paths.assetDetail(asset.id, version.id)} className="flex flex-col gap-2 p-4 hover:bg-surface-hover focus-visible:outline-ring">
                <div className="flex min-w-0 flex-wrap items-center gap-2"><span className="break-all text-body font-medium">{asset.name}</span><span className="text-caption text-muted-foreground">{version.label}</span></div>
                {asset.description && <p className="line-clamp-2 break-words text-caption text-muted-foreground">{asset.description}</p>}
                <AssetStatuses version={version} archived={!!asset.archivedAt} />
                <div className="flex flex-wrap gap-x-4 gap-y-1 text-caption text-muted-foreground">
                  <AssetKind kind={asset.kind} />
                  {version.metadata.format && <span>{t($ => $.format)}: {version.metadata.format}</span>}
                  {version.metadata.framework && <span>{t($ => $.framework)}: {version.metadata.framework}</span>}
                  {asset.kind === "dataset" && version.metadata.sampleCount !== null && <span>{t($ => $.sample_count)}: {version.metadata.sampleCount.toLocaleString(locale)}</span>}
                  {asset.projectId && <span>{t($ => $.project)}: {projects.data?.find(p => p.id === asset.projectId)?.title ?? asset.projectId}</span>}
                  <span>{t($ => $.updated_at)}: <time dateTime={asset.updatedAt}>{new Date(asset.updatedAt).toLocaleString(locale)}</time></span>
                  {asset.tags.map(tag => <span key={tag}>#{tag}</span>)}
                </div>
              </AppLink>
            </li>)}
          </ul>
          <div className="mt-4 flex gap-2">
            {cursor && <Button variant="outline" onClick={() => navigate(filters)}>{t($ => $.previous)}</Button>}
            {result.data.nextCursor && <Button variant="outline" onClick={() => navigate(filters, result.data.nextCursor)}>{t($ => $.next)}</Button>}
          </div>
        </>}
    </div>
  </div>;
}
function AssetKind({ kind }: { kind: string }) { const label = useAssetLabels(); return <span>{label(kind)}</span>; }
function AssetFiltersForm({ filters, onApply }: { filters: AssetFilters; onApply: (filters: AssetFilters) => void }) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const wsId = useWorkspaceId();
  const projects = useQuery(projectListOptions(wsId));
  const [value, setValue] = useState(filters);
  const update = (key: keyof AssetFilters, v: string) => setValue(f => ({ ...f, [key]: v }));
  const select = (key: keyof AssetFilters, title: string, choices: string[], fallback = "") => <AssetSelect label={title} value={value[key] ?? fallback} onChange={v => update(key, v)} options={choices.map(v => ({ value: v, label: !v ? t($ => $.all) : label(v, key === "review" ? "review" : undefined) }))} />;
  const text = (key: keyof AssetFilters, title: string) => <AssetField label={title}>{id => <Input id={id} value={value[key] ?? ""} onChange={e => update(key, e.target.value)} />}</AssetField>;
  return <form className="mb-5 space-y-3" onSubmit={(e: FormEvent) => { e.preventDefault(); onApply(value); }}>
    <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      {text("search", t($ => $.search))}
      {select("kind", t($ => $.kind), ["", "dataset", "model"])}
      {select("publication", t($ => $.publication), ["published", "draft", "all", "archived"], "published")}
      {select("sort", t($ => $.sort), ["updated_desc", "name_asc"], "updated_desc")}
    </div>
    <details className="text-body"><summary className="cursor-pointer py-1 text-muted-foreground">{t($ => $.filter)}</summary>
      <div className="grid gap-3 py-3 sm:grid-cols-2 lg:grid-cols-4">
        {text("format", t($ => $.format))}{text("framework", t($ => $.framework))}{text("taskType", t($ => $.task_type))}{text("tag", t($ => $.tag))}
        {select("verification", t($ => $.verification), ["", "pending", "verified", "failed"])}
        {select("review", t($ => $.review), ["", "unknown", "pending", "approved", "rejected"])}
        <AssetSelect label={t($ => $.project)} value={value.projectId ?? ""} onChange={v => update("projectId", v)} options={[{ value: "", label: t($ => $.all) }, ...(projects.data ?? []).map(p => ({ value: p.id, label: p.title }))]} />
      </div>
    </details>
    <div className="flex gap-2"><Button type="submit" size="sm">{t($ => $.filter)}</Button><Button type="button" variant="ghost" size="sm" onClick={() => onApply({})}>{t($ => $.reset)}</Button></div>
  </form>;
}
