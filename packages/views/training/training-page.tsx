"use client";

import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Server } from "lucide-react";
import { useWorkspaceId } from "@multica/core/hooks";
import { trainingWorkersOptions } from "@multica/core/api/training-queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { useNavigation } from "../navigation";
import { SourceLink } from "../navigation/source-link";
import { useT } from "../i18n";
import { CollectionPageHeader } from "../layout/collection-page";
import { TrainingCreateDrawer } from "./training-create-drawer";
import { TrainingJobDetail } from "./training-job-detail";
import { TrainingJobsTab } from "./training-jobs-tab";

export { MetricCurve } from "./training-job-metrics-tab";
export { safeReportUrl } from "./training-job-artifacts-tab";

export function TrainingPage({ jobId = "" }: { jobId?: string }) {
  const wsId = useWorkspaceId();
  return jobId ? <TrainingJobDetail key={jobId} jobId={jobId} wsId={wsId} /> : <TrainingCenter key={wsId} wsId={wsId} />;
}

function TrainingCenter({ wsId }: { wsId: string }) {
  const { t } = useT("training");
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const query = navigation.searchParams;
  const nodes = query.get("tab") === "nodes";
  const [creating, setCreating] = useState(false);
  const workers = useQuery({ ...trainingWorkersOptions(wsId), enabled: !nodes && !!wsId });
  const status = query.get("status");
  const version = query.get("dataset_version_id") ?? "";
  const requested = query.get("create") === "1" || !!version;
  const settings = paths.settings() + "?tab=training-workers";
  useEffect(() => {
    if (nodes) navigation.replace(settings);
  }, [navigation, nodes, settings]);
  if (nodes) return null;
  return <div className="flex min-h-0 min-w-0 flex-1 flex-col">
    <CollectionPageHeader icon={Server} title={t($ => $.center.title)} actions={
      <TrainingCreateDrawer wsId={wsId} workers={workers.data?.items ?? []} now={workers.dataUpdatedAt}
        open={creating || requested} initialDatasetId={version}
        onOpenChange={open => {
          setCreating(open);
          if (!open && requested) {
            const next = new URLSearchParams(query);
            next.delete("create");
            next.delete("dataset_version_id");
            navigation.replace(paths.training() + (next.size ? "?" + next : ""));
          }
        }} />
    } />
    <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-4">
      <SourceLink />
      <TrainingJobsTab key={status} initialStatus={status === "active" || status === "proposed" ? status : undefined}
        wsId={wsId} workers={workers.data?.items ?? []} />
    </div>
  </div>;
}
