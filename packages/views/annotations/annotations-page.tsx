"use client";

import { assetDetailOptions, assetListOptions } from "@multica/core/assets";
import { AssetAnnotationDialog } from "../assets/asset-annotation";
import { useCursorPage, usePagedRows } from "../common/pagination";
import { displayText } from "../common/display-text";
import { currentPath } from "../navigation";
import { SourceLink, withSource } from "../navigation/source-link";
import { useT } from "../i18n";
import { AnnotateLink, TrainingActions } from "./dataset-actions";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ScanSearch, X } from "lucide-react";
import { api } from "@multica/core/api";
import { annotationKeys, annotationTasksOptions } from "@multica/core/annotations";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { memberListOptions } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import { CollectionPageHeader } from "../layout/collection-page";
import { AppLink, useNavigation } from "../navigation";

type FilterTab = "all" | "mine_annotate" | "mine_review" | "proposed" | "approved";

export function AnnotationsPage() {
  const wsId = useWorkspaceId();
  const userId = useAuthStore((s) => s.user?.id) ?? "";
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const client = useQueryClient();

  const [tab, setTab] = useState<FilterTab>("all");
  const members = useQuery(memberListOptions(wsId));
  const { t } = useT("assets");
  const assetId = nav.searchParams.get("asset_id") ?? "";
  const versionId = nav.searchParams.get("version_id") ?? "";
  const projectId = nav.searchParams.get("project_id");
  const activeOnly = nav.searchParams.get("status") === "in_progress";
  const picking = nav.searchParams.get("create") === "1";
  const versions = useCursorPage(wsId);
  const choices = useQuery({ ...assetListOptions(wsId, { kind: "dataset", publication: "published", verification: "verified" }, versions.cursor, versions.size), enabled: picking });
  const context = useQuery(assetDetailOptions(wsId, assetId, versionId));
  const filters: Record<string, string> = {};
  if (versionId) filters.version_id = versionId;
  if (projectId) filters.project_id = projectId;
  if (tab === "mine_annotate" && userId) filters.annotator_id = userId;
  if (tab === "mine_review" && userId) {
    filters.reviewer_id = userId;
    filters.status = "awaiting_review";
  }
  if (tab === "proposed") filters.status = "proposed";
  if (activeOnly) filters.status = "in_progress";
  // ListAnnotationTasks returns at most 100 rows. Only task items support offset.
  const tasks = useQuery(annotationTasksOptions(wsId, Object.keys(filters).length ? filters : undefined));

  const confirmTask = useMutation({
    mutationFn: (taskId: string) => api.confirmAnnotationTask(taskId),
    onSuccess: async (task) => {
      await client.invalidateQueries({ queryKey: annotationKeys.all(wsId) });
      nav.push(withSource(paths.annotationDetail(task.id), currentPath(nav)));
    },
  });

  const cancelTask = useMutation({
    mutationFn: (taskId: string) => api.cancelAnnotationTask(taskId),
    onSuccess: () => client.invalidateQueries({ queryKey: annotationKeys.all(wsId) }),
  });

  const memberName = (id: string) => displayText(members.data?.find((m) => m.user_id === id)?.name) || "—";

  const filtered = (tasks.data ?? []).filter((t) => {
    if (tab === "mine_annotate") return t.annotator_id === userId && ["draft", "in_progress", "returned"].includes(t.status);
    if (tab === "mine_review") return t.reviewer_id === userId && t.status === "awaiting_review";
    if (tab === "proposed") return t.status === "proposed";
    if (tab === "approved") return t.status === "approved" || t.status === "published";
    return true;
  });

  const page = usePagedRows(filtered, JSON.stringify([wsId, filters, tab]));
  const tabs: { key: FilterTab; label: string }[] = [
    { key: "all", label: t($ => $.labeling.all) },
    { key: "mine_annotate", label: t($ => $.labeling.mine) },
    { key: "mine_review", label: t($ => $.labeling.my_review) },
    { key: "proposed", label: t($ => $.flow.proposed) },
    { key: "approved", label: t($ => $.labeling.completed) },
  ];

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <CollectionPageHeader icon={ScanSearch} title={t($ => $.labeling.center)} />
      <div className="flex-1 space-y-5 overflow-auto p-4 md:p-6">
        <SourceLink />
        {(versionId || activeOnly || picking) && <div className="flex flex-wrap items-center gap-2 text-label">
          <span>{activeOnly ? t($ => $.flow.in_progress) : context.data ? displayText(context.data.asset.name + " · " + context.data.version.label) : t($ => $.dataset)}</span>
          <Button variant="outline" size="sm" onClick={() => nav.replace(paths.annotations())}><X />{t($ => $.flow.clear)}</Button>
        </div>}
        {picking && <section className="rounded-lg border p-2">
          {choices.data?.items.map(({ asset, version }) => <div className="flex flex-wrap justify-between gap-2 p-2" key={version.id}>
            {displayText(asset.name + " · " + version.label)}<AnnotateLink asset={asset} version={version} />
          </div>)}
          {choices.isSuccess && !choices.data.items.length && t($ => $.empty)}
          {choices.isError && <Button onClick={() => choices.refetch()}>{t($ => $.retry)}</Button>}
          {versions.controls(choices.data?.nextCursor, choices.isFetching)}
        </section>}
        {context.data && context.data.version.id === versionId && <AssetAnnotationDialog key={versionId} detail={context.data} workspaceId={wsId} />}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap gap-1.5" role="tablist" aria-label={t($ => $.labeling.filters)}>
            {tabs.map((item) => (
              <Button
                key={item.key}
                type="button"
                size="sm"
                variant={tab === item.key ? "default" : "outline"}
                onClick={() => setTab(item.key)}
              >
                {item.label}
              </Button>
            ))}
          </div>
          <AppLink
            href={paths.assets()}
            className="inline-flex items-center rounded-md border px-3 py-1.5 text-body hover:bg-accent"
          >
            {t($ => $.labeling.create_assets)}
          </AppLink>
        </div>

        {tasks.isPending && <p role="status" className="text-body text-muted-foreground">{t($ => $.labeling.loading_tasks)}</p>}
        {tasks.isError && (
          <p role="alert" className="text-body text-destructive">
            {t($ => $.labeling.load_error)}
            <Button variant="outline" size="sm" className="ml-2" onClick={() => tasks.refetch()}>
              {t($ => $.labeling.retry)}
            </Button>
          </p>
        )}

        {tasks.isSuccess && filtered.length === 0 && (
          <div className="rounded-lg border border-dashed p-8 text-center text-body text-muted-foreground">
            {t($ => $.labeling.no_tasks)}
          </div>
        )}

        <div className="grid gap-3">
          {page.items.map((task) => {
            const pct = task.total_items > 0 ? Math.round((task.completed_items / task.total_items) * 100) : 0;
            return (
              <div key={task.id} className="flex flex-wrap items-center justify-between gap-4 rounded-lg border p-4">
                <div className="min-w-0 flex-1 space-y-1.5">
                  <div className="flex flex-wrap items-center gap-2">
                    {task.status === "proposed" ? (
                      <span className="font-medium text-foreground">{displayText(task.title)}</span>
                    ) : (
                      <AppLink
                        href={withSource(paths.annotationDetail(task.id), currentPath(nav))}
                        className="font-medium text-foreground underline underline-offset-4"
                      >
                        {displayText(task.title)}
                      </AppLink>
                    )}
                    <span className="rounded-full border px-2 py-0.5 text-caption">
                      {t($ => $.flow[task.status])}
                    </span>
                    {task.created_by_type === "agent" && (
                      <span className="rounded-full bg-primary/10 px-2 py-0.5 text-caption text-primary">
                        {t($ => $.labeling.proposal)}
                      </span>
                    )}
                  </div>

                  <p className="text-caption text-muted-foreground">
                    {t($ => $.labeling.dataset)} {displayText(task.asset_name) || "—"} ({displayText(task.version_label) || "—"}{t($ => $.labeling.annotator_sep)} {memberName(task.annotator_id)} {t($ => $.labeling.reviewer_sep)} {memberName(task.reviewer_id)} {t($ => $.labeling.geometry_sep)} {task.spec.geometry_types.join(" / ")}
                  </p>

                  <div className="flex flex-wrap items-center gap-3 text-caption">
                    <div className="h-1.5 w-36 overflow-hidden rounded-full bg-muted">
                      <div className="h-full bg-primary" style={{ width: `${pct}%` }} />
                    </div>
                    <span className="tabular-nums text-muted-foreground">
                      {t($ => $.labeling.annotated)} {task.completed_items}/{task.total_items} {t($ => $.labeling.approved_sep)} {task.approved_items}/{task.total_items}
                    </span>
                    <div className="flex flex-wrap gap-1">
                      {task.spec.labels.map((l) => (
                        <span key={l.id} className="inline-flex items-center gap-1 rounded border px-1.5 py-0.2">
                          <span className="size-2 rounded-full" style={{ backgroundColor: l.color }} />
                          {displayText(l.name)}
                        </span>
                      ))}
                    </div>
                  </div>
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  {task.output_version_id && task.status === "published" && <TrainingActions assetId={task.asset_id} versionId={task.output_version_id} />}
                  {task.status === "proposed" ? (
                    <>
                      <Button
                        size="sm"
                        disabled={confirmTask.isPending}
                        onClick={() => confirmTask.mutate(task.id)}
                      >
                        <Check className="mr-1 size-3.5" />
                        {t($ => $.labeling.confirm)}
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={cancelTask.isPending}
                        onClick={() => cancelTask.mutate(task.id)}
                      >
                        <X className="mr-1 size-3.5" />
                        {t($ => $.labeling.reject)}
                      </Button>
                    </>
                  ) : (
                    <>
                      <AppLink
                        href={withSource(paths.annotationDetail(task.id), currentPath(nav))}
                        className="inline-flex items-center rounded-md bg-primary px-3 py-1.5 text-caption font-medium text-primary-foreground hover:opacity-90"
                      >
                        {t($ => $.labeling.open)}
                      </AppLink>
                      {task.output_version_id && (
                        <AppLink
                          href={withSource(paths.assetDetail(task.asset_id, task.output_version_id), currentPath(nav))}
                          className="inline-flex items-center rounded-md border px-3 py-1.5 text-caption hover:bg-accent"
                        >
                          {t($ => $.labeling.sealed)}
                        </AppLink>
                      )}
                    </>
                  )}
                </div>
              </div>
            );
          })}
        </div>
        {page.controls}
      </div>
    </div>
  );
}
