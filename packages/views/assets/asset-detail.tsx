"use client";

import { AnnotateLink, TrainingActions } from "../annotations/dataset-actions";
import { AskAgent, SourceLink } from "../navigation/source-link";
import { displayText } from "../common/display-text";
import { useMemo, useState } from "react";
import { ChevronDown, Database, FileText, GitCommitHorizontal, Info, MoreHorizontal, Sparkles } from "lucide-react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  assetDetailOptions,
  assetKeys,
  assetWorkflowOptions,
  type AssetDetail as Detail,
} from "@multica/core/assets";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { memberListOptions } from "@multica/core/workspace/queries";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@multica/ui/components/ui/alert-dialog";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { CollectionPageHeader, CollectionPageState } from "../layout/collection-page";
import { AppLink, useNavigation } from "../navigation";
import { useT } from "../i18n";
import { AssetAddFileDialog } from "./asset-add-file-dialog";
import { AssetAnnotationDialog } from "./asset-annotation";
import { AssetCollabIssueDialog } from "./asset-collab-issue-dialog";
import { useAssetError, useAssetLabels } from "./asset-controls";
import { AssetDatasetExport } from "./asset-dataset-export";
import { AssetFileBrowser } from "./asset-file-browser";
import { AssetFormDialog } from "./asset-form";
import { AssetLineageStrip } from "./asset-lineage-strip";
import { deriveAssetReadiness, getAssetReadinessBadgeClass } from "./asset-readiness";
import { AssetTechDrawer } from "./asset-tech-drawer";
import { AssetWorkflowTab } from "./asset-workflow-tab";
import { DatasetAugmentDialog, DatasetCleanDialog } from "./data-processing-dialogs";
import { DatasetTrainingDialog } from "./dataset-training-dialog";

type DetailTab = "files" | "workflow";

export function AssetDetail({ assetId }: { assetId: string }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const nav = useNavigation();
  const result = useQuery(assetDetailOptions(wsId, assetId, nav.searchParams.get("version") ?? ""));
  if (result.isPending) return <p role="status" className="p-6">{t(($) => $.loading)}</p>;
  if (result.isError || !result.data) {
    return (
      <CollectionPageState
        icon={Database}
        title={t(($) => $.not_found)}
        role="alert"
        actions={
          <Button variant="outline" onClick={() => result.refetch()}>
            {t(($) => $.retry)}
          </Button>
        }
      />
    );
  }
  return <AssetDetailBody key={result.data.version.id} detail={result.data} />;
}

function AssetDetailBody({ detail }: { detail: Detail }) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const userId = useAuthStore((s) => s.user?.id);
  const members = useQuery(memberListOptions(wsId));
  const role = members.data?.find((m) => m.user_id === userId)?.role;
  const admin = role === "owner" || role === "admin";
  const { asset, version } = detail;

  const [activeTab, setActiveTab] = useState<DetailTab>("files");
  const [techDrawerOpen, setTechDrawerOpen] = useState(false);
  const [collabOpen, setCollabOpen] = useState(false);
  const [editOpen, setEditOpen] = useState(false);
  const [newVersionOpen, setNewVersionOpen] = useState(false);
  const [archiveOpen, setArchiveOpen] = useState(false);
  const [showManualTools, setShowManualTools] = useState(false);

  const storage = useQuery({
    queryKey: [...assetKeys.all(wsId), "storage"],
    queryFn: () => api.getAssetStorage(wsId),
  });
  const versions = useInfiniteQuery({
    queryKey: [...assetKeys.all(wsId), asset.id, "versions"],
    initialPageParam: "",
    queryFn: ({ pageParam }) => api.listAssetVersions(wsId, asset.id, pageParam),
    getNextPageParam: (page) => page.nextCursor || undefined,
  });
  const workflow = useQuery(assetWorkflowOptions(wsId, asset.id, version.id));

  const versionItems = useMemo(
    () => versions.data?.pages.flatMap((p) => p.items) ?? [version],
    [versions.data, version],
  );

  const readiness = deriveAssetReadiness(asset, version);
  const ownerName = members.data?.find((m) => m.user_id === asset.ownerId)?.name ?? "—";
  const primaryIssue = workflow.data?.linkedIssues[0] ?? null;

  const modelKpis = useMemo(() => {
    if (asset.kind !== "model") return [];
    const merged: Record<string, string | number> = {};
    for (const [k, v] of Object.entries(version.metadata.metrics)) {
      merged[k] = v;
    }
    const evalMetrics = workflow.data?.latestEvaluation?.metrics ?? {};
    for (const [k, v] of Object.entries(evalMetrics)) {
      if (typeof v === "number" || typeof v === "string") {
        merged[k] = v;
      }
    }
    return Object.entries(merged).slice(0, 4);
  }, [asset.kind, version.metadata.metrics, workflow.data?.latestEvaluation?.metrics]);

  const canManualDatasetTools =
    !asset.archivedAt &&
    asset.kind === "dataset" &&
    version.publicationStatus === "published" &&
    version.verificationStatus === "verified";

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <CollectionPageHeader
        icon={Database}
        title={
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <Badge variant="outline">{label(asset.kind)}</Badge>
            <span className="truncate">{displayText(asset.name)}</span>
            <select
              aria-label={t(($) => $.version)}
              value={version.id}
              onChange={(e) => {
                if (e.target.value && e.target.value !== version.id) {
                  nav.push(paths.assetDetail(asset.id, e.target.value));
                }
              }}
              className="h-7 rounded-md border bg-background px-2 font-mono text-caption"
            >
              {versionItems.map((v) => (
                <option key={v.id} value={v.id}>
                  {displayText(v.label)}
                </option>
              ))}
            </select>
            <Badge
              variant="outline"
              className={getAssetReadinessBadgeClass(readiness)}
              title={`${t(($) => $.publication)}: ${label(version.publicationStatus)} · ${t(($) => $.verification)}: ${label(version.verificationStatus)} · ${t(($) => $.review)}: ${label(version.reviewStatus, "review")}`}
            >
              {label(`readiness_${readiness}`)}
            </Badge>
          </div>
        }
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {!asset.archivedAt && (
              <Button size="sm" onClick={() => setCollabOpen(true)}>
                <Sparkles className="mr-1.5 size-3.5" />
                {t(($) => $.collab_action)}
              </Button>
            )}

            {!asset.archivedAt && admin && version.publicationStatus === "draft" && (
              <AssetLifecycleAction detail={detail} action="publish" />
            )}

            {!asset.archivedAt &&
              version.publicationStatus === "published" &&
              asset.kind === "dataset" &&
              detail.datasetExport.available && <AssetDatasetExport detail={detail} />}

            <Button size="sm" variant="outline" onClick={() => setTechDrawerOpen(true)}>
              <Info className="mr-1.5 size-3.5" />
              {t(($) => $.tech_details_action)}
            </Button>

            {!asset.archivedAt && (
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={
                    <Button size="sm" variant="outline" aria-label={t(($) => $.more_actions)}>
                      <MoreHorizontal className="mr-1 size-4" />
                      <ChevronDown className="size-3.5" />
                    </Button>
                  }
                />
                <DropdownMenuContent align="end">
                  {canManualDatasetTools && (
                    <>
                      <DropdownMenuItem onClick={() => setShowManualTools((v) => !v)}>
                        {t(($) => $.manual_shortcuts_toggle)}
                      </DropdownMenuItem>
                      <DropdownMenuSeparator />
                    </>
                  )}
                  {version.publicationStatus === "draft" && (
                    <DropdownMenuItem onClick={() => setEditOpen(true)}>
                      {t(($) => $.edit)}
                    </DropdownMenuItem>
                  )}
                  <DropdownMenuItem onClick={() => setNewVersionOpen(true)}>
                    {t(($) => $.new_version)}
                  </DropdownMenuItem>
                  <DropdownMenuItem onClick={() => setTechDrawerOpen(true)}>
                    {t(($) => $.tech_drawer_title)}
                  </DropdownMenuItem>
                  {admin && (
                    <>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem
                        className="text-destructive focus:text-destructive"
                        onClick={() => setArchiveOpen(true)}
                      >
                        {t(($) => $.archive)}
                      </DropdownMenuItem>
                    </>
                  )}
                </DropdownMenuContent>
              </DropdownMenu>
            )}
          </div>
        }
      />

      <div className="flex-1 space-y-5 overflow-auto p-4 md:p-6">
        <div className="flex flex-wrap items-center justify-between gap-2 text-caption text-muted-foreground">
          <div className="flex flex-wrap items-center gap-3">
            <SourceLink />
            <AskAgent topic="assets" name={asset.name + " · " + version.label} />
            <AnnotateLink asset={asset} version={version} />
            {canManualDatasetTools && version.metadata.format.toLowerCase() === "coco" && <TrainingActions key={version.id} assetId={asset.id} versionId={version.id} />}
            <AppLink href={paths.assets()} className="underline underline-offset-4">
              {t(($) => $.back)}
            </AppLink>
            {version.sourceSummary && <span>{displayText(version.sourceSummary)}</span>}
          </div>
          {primaryIssue && (
            <AppLink
              href={paths.issueDetail(primaryIssue.id)}
              className="inline-flex items-center gap-1.5 rounded border bg-muted/40 px-2 py-0.5 font-mono text-foreground hover:bg-surface-hover"
            >
              <span>{primaryIssue.identifier}</span>
              <span className="text-muted-foreground">· {primaryIssue.statusName || primaryIssue.status}</span>
            </AppLink>
          )}
        </div>

        {showManualTools && canManualDatasetTools && (
          <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/20 p-3">
            <span className="mr-2 text-caption font-medium text-muted-foreground">
              {t(($) => $.manual_shortcuts_label)}
            </span>
            <DatasetAugmentDialog detail={detail} />
            <DatasetCleanDialog detail={detail} />
            <AssetAnnotationDialog detail={detail} workspaceId={wsId} />
            <DatasetTrainingDialog detail={detail} />
          </div>
        )}

        <AssetLineageStrip
          lineage={workflow.data?.lineage}
          isPublishedModel={asset.kind === "model" && version.publicationStatus === "published"}
          archived={!!asset.archivedAt}
          onStartDownstream={() => setCollabOpen(true)}
        />

        <div role="tablist" className="flex items-center gap-2 border-b pb-2">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "files"}
            onClick={() => setActiveTab("files")}
            className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-body transition-colors ${
              activeTab === "files"
                ? "bg-accent font-medium text-foreground"
                : "text-muted-foreground hover:bg-surface-hover hover:text-foreground"
            }`}
          >
            <FileText className="size-4" />
            <span>{t(($) => $.tab_files_preview)}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "workflow"}
            onClick={() => setActiveTab("workflow")}
            className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-body transition-colors ${
              activeTab === "workflow"
                ? "bg-accent font-medium text-foreground"
                : "text-muted-foreground hover:bg-surface-hover hover:text-foreground"
            }`}
          >
            <GitCommitHorizontal className="size-4" />
            <span>{t(($) => $.tab_workflow_records)}</span>
            {workflow.data && workflow.data.linkedIssues.length > 0 && (
              <Badge variant="secondary">{workflow.data.linkedIssues.length}</Badge>
            )}
          </button>
        </div>

        {activeTab === "files" ? (
          <div className="space-y-4">
            {asset.kind === "model" && modelKpis.length > 0 && (
              <section className="space-y-2">
                <div className="flex items-center justify-between">
                  <h2 className="text-body font-medium">{t(($) => $.model_kpi_title)}</h2>
                  <Button size="sm" variant="ghost" onClick={() => setTechDrawerOpen(true)}>
                    {t(($) => $.model_kpi_view_eval)}
                  </Button>
                </div>
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                  {modelKpis.map(([k, v]) => (
                    <div key={k} className="rounded-lg border bg-muted/20 p-3">
                      <div className="text-caption text-muted-foreground">{k}</div>
                      <div className="mt-1 font-mono text-title-sm font-semibold">{String(v)}</div>
                    </div>
                  ))}
                </div>
              </section>
            )}

            {!asset.archivedAt && version.publicationStatus === "draft" && (
              <div className="flex justify-end">
                <AssetAddFileDialog detail={detail} storage={storage.data} />
              </div>
            )}

            <AssetFileBrowser
              detail={detail}
              storage={storage.data}
              storageSuccess={storage.isSuccess}
              storageError={storage.isError}
              onRetryStorage={() => {
                void storage.refetch();
              }}
            />
          </div>
        ) : (
          <AssetWorkflowTab
            workflow={workflow.data}
            isPending={workflow.isPending}
            isError={workflow.isError}
            onRetry={() => {
              void workflow.refetch();
            }}
            archived={!!asset.archivedAt}
            onStartCollaboration={() => setCollabOpen(true)}
          />
        )}
      </div>

      <AssetCollabIssueDialog
        asset={asset}
        version={version}
        open={collabOpen}
        onOpenChange={setCollabOpen}
        hideTrigger
      />

      {version.publicationStatus === "draft" && (
        <AssetFormDialog
          detail={detail}
          open={editOpen}
          onOpenChange={setEditOpen}
          hideTrigger
        />
      )}

      <AssetFormDialog
        detail={detail}
        newVersion
        open={newVersionOpen}
        onOpenChange={setNewVersionOpen}
        hideTrigger
      />

      {admin && !asset.archivedAt && (
        <AssetLifecycleAction
          detail={detail}
          action="archive"
          open={archiveOpen}
          onOpenChange={setArchiveOpen}
          hideTrigger
        />
      )}

      <AssetTechDrawer
        open={techDrawerOpen}
        onOpenChange={setTechDrawerOpen}
        detail={detail}
        ownerName={ownerName}
        versions={versionItems}
        hasMoreVersions={Boolean(versions.hasNextPage)}
        loadingMoreVersions={versions.isFetchingNextPage}
        onLoadMoreVersions={() => {
          void versions.fetchNextPage();
        }}
        evaluations={workflow.data?.evaluations ?? []}
      />
    </div>
  );
}

function AssetLifecycleAction({
  detail,
  action,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  hideTrigger = false,
}: {
  detail: Detail;
  action: "publish" | "archive";
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  hideTrigger?: boolean;
}) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const client = useQueryClient();
  const errorLabel = useAssetError();
  const [internalOpen, setInternalOpen] = useState(false);
  const open = controlledOpen ?? internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;
  const title = action === "publish" ? t(($) => $.publish) : t(($) => $.archive);
  const mutation = useMutation({
    mutationFn: async () => {
      const result =
        action === "publish"
          ? await api.publishAssetVersion(wsId, detail.asset.id, detail.version.id, detail.version.revision)
          : await api.archiveAsset(wsId, detail.asset.id);
      if (!result) throw new Error("invalid response");
    },
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: assetKeys.all(wsId) });
      setOpen(false);
    },
  });
  return (
    <AlertDialog open={open} onOpenChange={(next) => { if (!mutation.isPending) setOpen(next); }}>
      {!hideTrigger && <AlertDialogTrigger render={<Button size="sm" variant="outline" />}>{title}</AlertDialogTrigger>}
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>
            {action === "publish" ? t(($) => $.publish_help) : t(($) => $.archive_help)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {mutation.isError && <p role="alert" className="text-body text-destructive">{errorLabel(mutation.error)}</p>}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={mutation.isPending}>{t(($) => $.cancel)}</AlertDialogCancel>
          <Button disabled={mutation.isPending} aria-busy={mutation.isPending} onClick={() => mutation.mutate()}>
            {title}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
