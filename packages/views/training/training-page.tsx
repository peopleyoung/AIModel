"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Cpu, ListChecks, Server } from "lucide-react";
import { useWorkspaceId } from "@multica/core/hooks";
import { trainingWorkersOptions } from "@multica/core/api/training-queries";
import { Button } from "@multica/ui/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { useT } from "../i18n";
import { CollectionPageHeader } from "../layout/collection-page";
import { capacity } from "./training-capacity";
import { TrainingCreateDrawer } from "./training-create-drawer";
import { TrainingJobDetail } from "./training-job-detail";
import { TrainingJobsTab } from "./training-jobs-tab";
import { TrainingWorkersPanel } from "./training-workers-tab";

export { MetricCurve } from "./training-job-metrics-tab";
export { safeReportUrl } from "./training-job-artifacts-tab";

export function TrainingPage({ jobId = "" }: { jobId?: string }) {
  const wsId = useWorkspaceId();
  return jobId ? <TrainingJobDetail key={jobId} jobId={jobId} wsId={wsId} /> : <TrainingCenter key={wsId} wsId={wsId} />;
}

function TrainingCenter({ wsId }: { wsId: string }) {
  const { t } = useT("training");
  const [tab, setTab] = useState("jobs");
  const workers = useQuery(trainingWorkersOptions(wsId));
  const nodes = workers.data?.items ?? [];
  const stats = capacity(nodes, workers.dataUpdatedAt);
  const label = workers.isError ? t($ => $.center.load_failed)
    : workers.isPending ? t($ => $.center.loading) : t($ => $.center.capacity, stats);

  return <div className="flex min-h-0 min-w-0 flex-1 flex-col">
    <CollectionPageHeader icon={Server} title={t($ => $.center.title)} actions={<>
      <Button size="sm" variant="outline" className="max-w-64 rounded-full lg:max-w-96" title={label}
        aria-label={t($ => $.center.nodes) + " · " + label} onClick={() => setTab("nodes")}>
        <Cpu aria-hidden />
        <span className="hidden truncate md:inline">{label}</span>
        <span className="md:hidden">{workers.data ? stats.online : "—"}</span>
      </Button>
      <TrainingCreateDrawer wsId={wsId} workers={nodes} now={workers.dataUpdatedAt} />
    </>} />
    <Tabs className="min-h-0 flex-1 gap-0" value={tab} onValueChange={value => setTab(String(value))}>
      <div className="border-b px-4 py-2">
        <TabsList variant="line" aria-label={t($ => $.center.title)} activateOnFocus>
          <TabsTrigger value="jobs"><ListChecks aria-hidden />{t($ => $.center.jobs)}</TabsTrigger>
          <TabsTrigger value="nodes"><Server aria-hidden />{t($ => $.center.nodes)}</TabsTrigger>
        </TabsList>
      </div>
      <TabsContent value="jobs" keepMounted className="min-h-0 overflow-y-auto p-4">
        <TrainingJobsTab wsId={wsId} workers={nodes} />
      </TabsContent>
      <TabsContent value="nodes" className="min-h-0 overflow-y-auto p-4">
        <TrainingWorkersPanel wsId={wsId} workers={workers} />
      </TabsContent>
    </Tabs>
  </div>;
}
