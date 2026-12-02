"use client";

import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import type { PreannotationReview, TrainingProcess } from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";
import { useOperationToken } from "./use-operation-token";

type Props = {
  process: TrainingProcess;
  onSync: (review: PreannotationReview) => void;
};

export function TrainingPreannotation({ process, onSync }: Props) {
  const { t } = useT("ontology");
  const issues = Array.from(new Set(process.tasks.map(task => task.issueId).filter(Boolean)));
  const [selected, setSelected] = useState("");
  const issueId = issues.includes(selected) ? selected : issues[0] ?? "";
  if (!issueId || process.blockedReason) return null;
  return <section className="grid min-w-0 gap-2 rounded-md border p-3">
    <h5 className="text-heading-sm">{t($ => $.preannotation.title)}</h5>
    <label className="grid gap-1">
      {t($ => $.preannotation.source_issue)}
      <select className="min-w-0 rounded-md border bg-background p-2" value={issueId} onChange={event => setSelected(event.target.value)}>
        {issues.map(issue => <option key={issue} value={issue}>{issue}</option>)}
      </select>
    </label>
    <IssueWorkflows key={issueId} process={process} issueId={issueId} onSync={onSync} />
  </section>;
}

function IssueWorkflows({ process, issueId, onSync }: Props & { issueId: string }) {
  const { t } = useT("ontology");
  const [creating, setCreating] = useState(false);
  const query = useQuery({
    queryKey: ["training-processes", process.workspaceId, "preannotation", issueId],
    queryFn: () => api.listPreannotation(issueId),
    refetchInterval: query => query.state.data?.some(item => item.enabled) ? 5000 : false,
  });
  const refresh = () => { void query.refetch(); };
  const action = useMutation({
    mutationFn: async ({ workflowId, kind }: { workflowId: string; kind: "verify-delivery" | "resume" | "export" | "sync" }) => {
      if (kind === "sync") {
        onSync(await api.syncPreannotationReview(process.workspaceId, process.id, workflowId));
      } else if (kind === "export") {
        const result = await api.exportPreannotationDelivery(issueId, workflowId);
        const url = URL.createObjectURL(new Blob([JSON.stringify(result)], { type: "application/json" }));
        const link = document.createElement("a");
        link.href = url;
        link.download = `preannotation-${workflowId}.json`;
        document.body.appendChild(link);
        link.click();
        link.remove();
        window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      } else {
        await api.controlPreannotation(issueId, workflowId, kind);
      }
    },
    onSuccess: refresh,
  });
  return <>
    <div className="flex flex-wrap gap-2">
      <Button type="button" variant="outline" size="sm" onClick={refresh} disabled={query.isFetching}>{t($ => $.dataset.refresh)}</Button>
      {process.canEdit && <Button type="button" variant="outline" size="sm" onClick={() => setCreating(value => !value)}>{t($ => $.preannotation.start)}</Button>}
    </div>
    {creating && <StartPreannotation process={process} issueId={issueId} onSaved={() => { setCreating(false); refresh(); }} />}
    {query.isPending && <p role="status">{t($ => $.loading)}</p>}
    {(query.isError || action.isError) && <p role="alert">{t($ => $.preannotation.error)}</p>}
    {query.data?.map(workflow => {
      const manual = workflow.status === "awaiting_manual_delivery";
      const ready = workflow.status === "ready_for_human_review";
      const known = (["inventory", "annotating", "validating", "importing", "verifying", "awaiting_manual_delivery", "ready_for_human_review", "paused", "failed", "cancelled"] as const).find(state => state === workflow.status);
      return <div key={workflow.id} className="grid min-w-0 gap-2 border-t pt-2">
        <p>{known ? t($ => $.preannotation.states[known]) : t($ => $.unknown)} · {t($ => $.preannotation.progress, { done: workflow.finished_units, total: workflow.total_units })}</p>
        <p className="break-all text-caption">{workflow.id}</p>
        <p className="text-caption">{t($ => $.preannotation.coverage, { detected: workflow.counts.detected, unmarked: workflow.counts.no_detection, review: workflow.counts.needs_review, failed: workflow.counts.failed, pending: workflow.counts.unread + workflow.counts.processing })}</p>
        {workflow.last_error && <p className="break-words text-caption">{workflow.last_error}</p>}
        {manual && <p>{t($ => $.preannotation.manual_help)}</p>}
        <div className="flex flex-wrap gap-2">
          {workflow.can_control && manual && <>
            <Button type="button" variant="outline" size="sm" disabled={action.isPending} onClick={() => action.mutate({ workflowId: workflow.id, kind: "export" })}>{t($ => $.preannotation.export)}</Button>
            <Button type="button" variant="outline" size="sm" disabled={action.isPending} onClick={() => action.mutate({ workflowId: workflow.id, kind: "verify-delivery" })}>{t($ => $.preannotation.verify)}</Button>
          </>}
          {workflow.can_control && workflow.status === "paused" && <Button type="button" variant="outline" size="sm" disabled={action.isPending} onClick={() => action.mutate({ workflowId: workflow.id, kind: "resume" })}>{t($ => $.preannotation.resume)}</Button>}
          {process.canEdit && (manual || ready) && <Button type="button" variant="outline" size="sm" disabled={action.isPending} onClick={() => action.mutate({ workflowId: workflow.id, kind: "sync" })}>{t($ => $.preannotation.sync)}</Button>}
        </div>
      </div>;
    })}
  </>;
}

function StartPreannotation({ process, issueId, onSaved }: { process: TrainingProcess; issueId: string; onSaved: () => void }) {
  const { t } = useT("ontology");
  const operationToken = useOperationToken();
  const [agentId, setAgentId] = useState(process.roles[0]?.agentId ?? "");
  const [connection, setConnection] = useState("");
  const [target, setTarget] = useState("");
  const [labels, setLabels] = useState("");
  const [instructions, setInstructions] = useState("");
  const scope = { agent_id: agentId, connection: connection.trim(), cvat_task_id: target.trim(), labels: labels.split(",").map(value => value.trim()).filter(Boolean), instructions: instructions.trim() };
  const valid = scope.agent_id && scope.connection && /^[1-9]\d*$/.test(scope.cvat_task_id) && scope.labels.length > 0 && scope.instructions;
  const start = useMutation({
    mutationFn: () => api.createPreannotation(issueId, { ...scope, workflow_id: operationToken(scope) }),
    onSuccess: onSaved,
  });
  return <form className="grid min-w-0 gap-2" onSubmit={event => { event.preventDefault(); if (valid) start.mutate(); }}>
    <fieldset className="grid min-w-0 gap-2" disabled={start.isPending}>
      <label className="grid gap-1">{t($ => $.binding.agent)}
        <select className="min-w-0 rounded-md border bg-background p-2" value={agentId} onChange={event => setAgentId(event.target.value)}>
          {process.roles.map(role => <option key={role.bindingId} value={role.agentId}>{role.role}</option>)}
        </select>
      </label>
      <label className="grid gap-1">{t($ => $.preannotation.connection)}<Input required value={connection} maxLength={40} onChange={event => setConnection(event.target.value)} /></label>
      <label className="grid gap-1">{t($ => $.preannotation.target)}<Input required value={target} inputMode="numeric" onChange={event => setTarget(event.target.value)} /></label>
      <p className="text-caption text-muted-foreground">{t($ => $.preannotation.inventory_help)}</p>
      <label className="grid gap-1">{t($ => $.preannotation.labels)}<Input required value={labels} onChange={event => setLabels(event.target.value)} /></label>
      <label className="grid gap-1">{t($ => $.preannotation.instructions)}<textarea required value={instructions} maxLength={16000} className="min-w-0 rounded-md border bg-background p-2" onChange={event => setInstructions(event.target.value)} /></label>
      <Button type="submit" size="sm" className="justify-self-start" disabled={!valid} aria-busy={start.isPending}>{t($ => $.preannotation.start)}</Button>
    </fieldset>
    {start.isError && <p role="alert">{t($ => $.preannotation.error)}</p>}
  </form>;
}
