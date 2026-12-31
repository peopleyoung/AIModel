"use client";

import { AskAgent } from "../navigation/source-link";
import { displayText } from "../common/display-text";
import { useCallback, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  AlertTriangle,
  ArrowLeft,
  CopyPlus,
  Database,
  ExternalLink,
  FileBox,
  FileText,
  Sparkles,
} from "lucide-react";
import {
  trainingJobOptions,
  trainingKeys,
  trainingLogsOptions,
  trainingMetricsOptions,
  trainingWorkersOptions,
} from "@multica/core/api/training-queries";
import { useTrainingJobAction } from "@multica/core/api/training-mutations";
import { trainingConflict } from "@multica/core/api/training-schemas";
import { assetDetailOptions } from "@multica/core/assets";
import { useWorkspacePaths } from "@multica/core/paths";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { AssetCollabIssueDialog } from "../assets/asset-collab-issue-dialog";
import { useT } from "../i18n";
import { CollectionPageHeader } from "../layout/collection-page";
import { AppLink } from "../navigation";
import { TrainingCreateDrawer } from "./training-create-drawer";
import { trainingStage } from "./training-display";
import { TrainingJobArtifactsTab } from "./training-job-artifacts-tab";
import { TrainingJobLogsTab } from "./training-job-logs-tab";
import { TrainingJobMetricsTab } from "./training-job-metrics-tab";
import { TrainingJobOverview } from "./training-job-overview";
import { TrainingProposalCard } from "./training-proposal-card";

const TERMINAL_STATUSES = new Set(["succeeded", "failed", "cancelled"]);
export const CANCELLABLE_STATUSES = new Set(["queued", "claimed", "preparing", "running", "uploading"]);

type KnownErrorKey =
  | "failure_worker_offline"
  | "failure_dataset_integrity"
  | "failure_pretrained_weight_unavailable"
  | "failure_onnx_validation_failed"
  | "failure_artifact_validation_failed";

const ERROR_KEYS = new Map<string, KnownErrorKey>([
  ["worker_offline", "failure_worker_offline"],
  ["dataset_integrity", "failure_dataset_integrity"],
  ["pretrained_weight_unavailable", "failure_pretrained_weight_unavailable"],
  ["onnx_validation_failed", "failure_onnx_validation_failed"],
  ["artifact_validation_failed", "failure_artifact_validation_failed"],
]);

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : "Request failed";
}

export function TrainingJobDetail({ wsId, jobId }: { wsId: string; jobId: string }) {
  const { t } = useT("training");
  const paths = useWorkspacePaths();
  const client = useQueryClient();
  const [activeTab, setActiveTab] = useState("metrics");
  const [focusErrorToken, setFocusErrorToken] = useState(0);
  const [collabOpen, setCollabOpen] = useState(false);
  const [retrainOpen, setRetrainOpen] = useState(false);

  const job = useQuery(trainingJobOptions(wsId, jobId));
  const active = !job.data || !TERMINAL_STATUSES.has(job.data.status);
  const workers = useQuery(trainingWorkersOptions(wsId, active));
  const metrics = useQuery(trainingMetricsOptions(client, wsId, jobId, active));
  const logs = useQuery(trainingLogsOptions(client, wsId, jobId, active));
  const cancel = useTrainingJobAction(wsId, jobId);

  const outputAssetId = job.data?.output_asset_id ?? "";
  const outputVersionId = job.data?.output_version_id ?? "";
  const outputAssetDetail = useQuery({
    ...assetDetailOptions(wsId, outputAssetId, outputVersionId),
    enabled: Boolean(wsId && outputAssetId),
  });

  const handleErrorFocusHandled = useCallback(() => {
    setFocusErrorToken(0);
  }, []);

  const backLink = (
    <AppLink href={paths.training()} className="inline-flex items-center gap-1 text-label hover:underline">
      <ArrowLeft aria-hidden className="size-4" />
      {t($ => $.center.back)}
    </AppLink>
  );

  if (job.isPending) {
    return <p role="status" className="p-6">{t($ => $.center.loading)}</p>;
  }
  if (job.isError || !job.data) {
    return (
      <div className="space-y-3 p-6">
        {backLink}
        <p role="alert">{t($ => $.center.load_failed)}</p>
        <Button variant="outline" onClick={() => void job.refetch()}>{t($ => $.retry)}</Button>
      </div>
    );
  }

  const currentJob = job.data;
  const workerList = workers.data?.items ?? [];
  const assignedWorker = currentJob.worker_id
    ? workerList.find(worker => worker.id === currentJob.worker_id)
    : undefined;
  const canCancel = CANCELLABLE_STATUSES.has(currentJob.status) && !currentJob.pending_cancel_proposal;
  const hasProposal = currentJob.status === "proposed" || Boolean(currentJob.pending_cancel_proposal);
  const cancelConflict = Boolean(trainingConflict(cancel.error));
  const knownErrorKey = currentJob.error_code
    ? ERROR_KEYS.get(currentJob.error_code)
    : undefined;
  const assetArchived = Boolean(outputAssetDetail.data?.asset.archivedAt);

  const refreshJobState = () => {
    cancel.reset();
    void client.invalidateQueries({ queryKey: trainingKeys.detail(wsId, currentJob.id) });
    void client.invalidateQueries({ queryKey: trainingKeys.jobs(wsId) });
  };

  const handleLocateErrorLog = () => {
    setActiveTab("logs");
    setFocusErrorToken(current => current + 1);
  };

  const headerActions = (
    <div className="flex flex-wrap items-center gap-2">
      {backLink}
      <AskAgent topic="training" name={currentJob.title} />
      {canCancel && (
        <Button
          type="button"
          size="sm"
          variant="destructive"
          disabled={cancel.isPending}
          aria-busy={cancel.isPending}
          onClick={() => cancel.mutate({ action: "cancel", version: currentJob.version })}
        >
          {t($ => $.cancel)}
        </Button>
      )}
      {currentJob.status === "succeeded" && currentJob.output_asset_id && (
        <>
          <AppLink
            href={paths.assetDetail(currentJob.output_asset_id, outputVersionId)}
            className="inline-flex h-8 items-center gap-1.5 rounded-md border px-2.5 text-label hover:bg-surface-hover"
          >
            <ExternalLink aria-hidden className="size-3.5" />
            {t($ => $.detail.open_model_asset)}
          </AppLink>
          <Button
            type="button"
            size="sm"
            disabled={!outputAssetDetail.data || assetArchived}
            onClick={() => setCollabOpen(true)}
          >
            <Sparkles aria-hidden className="size-3.5" />
            {t($ => $.detail.create_downstream_issue)}
          </Button>
        </>
      )}
      {currentJob.status === "failed" && currentJob.recipe && (
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={() => setRetrainOpen(true)}
        >
          <CopyPlus aria-hidden className="size-3.5" />
          {t($ => $.detail.copy_recipe_retrain)}
        </Button>
      )}
    </div>
  );

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      <CollectionPageHeader
        icon={Database}
        title={displayText(currentJob.title) || t($ => $.title)}
        actions={headerActions}
      />

      <div className="min-h-0 flex-1 space-y-5 overflow-auto p-4 md:p-6">
        <TrainingJobOverview
          job={currentJob}
          metricEpoch={metrics.data?.items.reduce((epoch, metric) => Math.max(epoch, metric.epoch), 0) ?? 0}
          worker={assignedWorker}
          workersUpdatedAt={workers.dataUpdatedAt}
        />

        {cancel.isError && (
          <div role="alert" className="flex flex-wrap items-center gap-2 rounded-md border border-destructive p-3 text-body text-destructive">
            <span>{cancelConflict ? t($ => $.detail.conflict_refresh) : errorMessage(cancel.error)}</span>
            {cancelConflict && (
              <Button size="sm" variant="outline" onClick={refreshJobState}>
                {t($ => $.refresh)}
              </Button>
            )}
          </div>
        )}

        {hasProposal && (
          <section className="space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              {currentJob.status === "proposed" && (
                <Badge variant="secondary">{t($ => $.detail.proposal_notice)}</Badge>
              )}
              {currentJob.pending_cancel_proposal && (
                <Badge variant="destructive">{t($ => $.detail.cancel_proposal_notice)}</Badge>
              )}
            </div>
            <TrainingProposalCard key={currentJob.id} workspaceId={wsId} job={currentJob} />
          </section>
        )}

        {currentJob.status === "queued" && (
          <p role="status" className="rounded-md border bg-muted/30 px-3 py-2 text-body">
            {t($ => $.waiting_worker)}
          </p>
        )}

        {currentJob.status === "failed" && (
          <section role="alert" className="space-y-3 rounded-lg border border-destructive bg-destructive/5 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="flex items-center gap-2 text-body font-medium text-destructive">
                <AlertTriangle aria-hidden className="size-4" />
                {t($ => $.detail.failure_title)}
              </h2>
              <div className="flex flex-wrap items-center gap-2">
                <Button type="button" size="sm" variant="outline" onClick={handleLocateErrorLog}>
                  {t($ => $.detail.locate_error_log)}
                </Button>
                {currentJob.recipe && (
                  <Button type="button" size="sm" variant="outline" onClick={() => setRetrainOpen(true)}>
                    <CopyPlus aria-hidden className="size-3.5" />
                    {t($ => $.detail.copy_recipe_retrain)}
                  </Button>
                )}
              </div>
            </div>

            <dl className="grid gap-3 text-caption sm:grid-cols-2 lg:grid-cols-4">
              <div>
                <dt className="text-muted-foreground">{t($ => $.detail.error_code)}</dt>
                <dd className="font-mono font-medium">{currentJob.error_code || "—"}</dd>
              </div>
              <div>
                <dt className="text-muted-foreground">{t($ => $.detail.stage)}</dt>
                <dd>{trainingStage(t, currentJob.progress_stage) || "—"}</dd>
              </div>
              <div className="sm:col-span-2">
                <dt className="text-muted-foreground">{t($ => $.detail.error_message)}</dt>
                <dd className="break-words">{displayText(currentJob.error_message) || "—"}</dd>
              </div>
              <div className="sm:col-span-2 lg:col-span-4">
                <dt className="text-muted-foreground">{t($ => $.detail.suggested_action)}</dt>
                <dd>
                  {knownErrorKey ? t($ => $[knownErrorKey]) : t($ => $.detail.unknown_error_action)}
                </dd>
              </div>
            </dl>

            {currentJob.warnings.length > 0 && (
              <div className="space-y-1 text-caption">
                <p className="font-medium text-muted-foreground">{t($ => $.warning)}</p>
                <ul className="list-disc space-y-0.5 pl-5">
                  {currentJob.warnings.map((warning, index) => (
                    <li key={`${warning}-${index}`}>
                      {warning === "no_online_worker" ? t($ => $.no_online_worker) : displayText(warning)}
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </section>
        )}

        <Tabs value={activeTab} onValueChange={value => setActiveTab(String(value))} className="gap-4">
          <div className="border-b">
            <TabsList variant="line" aria-label={t($ => $.detail.tabs_label)} activateOnFocus>
              <TabsTrigger value="metrics">
                <Activity aria-hidden className="size-4" />
                {t($ => $.detail.tab_metrics)}
              </TabsTrigger>
              <TabsTrigger value="logs">
                <FileText aria-hidden className="size-4" />
                {t($ => $.detail.tab_logs)}
              </TabsTrigger>
              <TabsTrigger value="artifacts">
                <FileBox aria-hidden className="size-4" />
                {t($ => $.detail.tab_artifacts)}
              </TabsTrigger>
            </TabsList>
          </div>

          <TabsContent value="metrics">
            <TrainingJobMetricsTab job={currentJob} metrics={metrics.data?.items ?? []} />
          </TabsContent>

          <TabsContent value="logs">
            <TrainingJobLogsTab
              logs={logs.data?.items ?? []}
              isLoading={logs.isPending}
              serverTruncated={Boolean(logs.data?.truncated)}
              errorCode={currentJob.error_code}
              errorMessage={displayText(currentJob.error_message)}
              focusErrorToken={focusErrorToken}
              onErrorFocusHandled={handleErrorFocusHandled}
            />
          </TabsContent>

          <TabsContent value="artifacts">
            <TrainingJobArtifactsTab
              wsId={wsId}
              job={currentJob}
              outputAssetDetail={outputAssetDetail.data}
              onStartDownstreamIssue={
                currentJob.output_asset_id ? () => setCollabOpen(true) : undefined
              }
            />
          </TabsContent>
        </Tabs>
      </div>

      {outputAssetDetail.data && !assetArchived && (
        <AssetCollabIssueDialog
          asset={outputAssetDetail.data.asset}
          version={outputAssetDetail.data.version}
          open={collabOpen}
          onOpenChange={setCollabOpen}
          hideTrigger
        />
      )}

      {currentJob.recipe && (
        <TrainingCreateDrawer
          wsId={wsId}
          workers={workerList}
          now={workers.dataUpdatedAt}
          open={retrainOpen}
          onOpenChange={setRetrainOpen}
          hideTrigger
          initialRecipe={currentJob.recipe}
          initialTitle={currentJob.title}
        />
      )}
    </div>
  );
}
