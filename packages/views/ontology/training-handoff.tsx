"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { trainingHandoffsOptions, trainingProcessKeys, type TrainingHandoff, type TrainingHandoffDecision, type TrainingProcess } from "@multica/core/ontology";
import { memberListOptions } from "@multica/core/workspace/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useLocale, useT } from "../i18n";
import { AppLink } from "../navigation";
import { useOperationToken } from "./use-operation-token";

export function TrainingHandoffPanel({ process }: { process: TrainingProcess }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const [cursors, setCursors] = useState([""]);
  const [creating, setCreating] = useState(false);
  const query = useQuery(trainingHandoffsOptions(process.workspaceId, process.id, cursors.at(-1)));
  const members = useQuery(memberListOptions(process.workspaceId));
  const memberName = (id: string) => members.data?.find(member => member.user_id === id)?.name ?? id;
  const refresh = () => client.invalidateQueries({ queryKey: trainingProcessKeys.all(process.workspaceId) });
  const next = query.data?.nextBefore;
  return <section aria-label={t($ => $.handoff.title)} className="grid min-w-0 gap-2">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h4 className="font-medium">{t($ => $.handoff.title)}</h4>
      <div className="flex flex-wrap gap-2">
        <Button type="button" size="sm" variant="outline" onClick={() => { void refresh(); }}>{t($ => $.handoff.refresh)}</Button>
        {process.stage === "data_preparation" && process.canEdit && <Button type="button" size="sm" variant="outline"
          disabled={query.isError} aria-expanded={creating} onClick={() => setCreating(open => !open)}>{t($ => $.handoff.offer)}</Button>}
      </div>
    </div>
    {query.isPending && <p role="status">{t($ => $.loading)}</p>}
    {query.isError && <p role="alert">{t($ => $.handoff.error)}</p>}
    {creating && process.stage === "data_preparation" && process.canEdit && <HandoffForm process={process} onSaved={async () => {
      setCreating(false);
      setCursors([""]);
      await refresh();
    }} />}
    {query.data?.items.map(handoff => <HandoffRecord key={handoff.id} handoff={handoff} wsId={process.workspaceId}
      disabled={query.isFetching || query.isError} memberName={memberName} onSaved={refresh} />)}
    {query.isSuccess && query.data.items.length === 0 && <p className="text-caption">{t($ => $.handoff.empty)}</p>}
    {(cursors.length > 1 || !!next) && <div className="flex gap-2">
      <Button size="sm" variant="outline" disabled={cursors.length === 1} onClick={() => setCursors(value => value.slice(0, -1))}>{t($ => $.previous_page)}</Button>
      <Button size="sm" variant="outline" disabled={!next} onClick={() => { if (next) setCursors(value => [...value, next]); }}>{t($ => $.next_page)}</Button>
    </div>}
  </section>;
}

function HandoffForm({ process, onSaved }: { process: TrainingProcess; onSaved: () => Promise<void> }) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const [taskId, setTaskId] = useState("");
  const [sourceTaskId, setSourceTaskId] = useState("");
  const [nextWork, setNextWork] = useState("");
  const candidates = process.tasks.filter(task => task.status === "queued" || task.status === "deferred");
  const target = candidates.find(task => task.taskId === taskId);
  const sources = process.tasks.filter(task => task.agentId !== target?.agentId && ["running", "completed", "failed", "cancelled"].includes(task.status));
  const save = useMutation({
    mutationFn: () => {
      const input = { expectedRevision: process.revision, taskId, sourceTaskId: sourceTaskId || undefined, nextWork: nextWork.trim() };
      return api.createTrainingHandoff(process.workspaceId, process.id, { ...input, clientToken: token(input) });
    },
    onSuccess: onSaved,
  });
  if (!candidates.length) return <p role="status">{t($ => $.handoff.no_task)}</p>;
  return <form className="grid min-w-0 gap-2 rounded-md border p-2" onSubmit={event => {
    event.preventDefault();
    if (target && nextWork.trim()) save.mutate();
  }}>
    <fieldset className="grid min-w-0 gap-2" disabled={save.isPending}>
      <label className="grid gap-1">{t($ => $.handoff.task)}
        <select className="min-w-0 rounded-md border bg-background p-2" required value={taskId} onChange={event => {
          setTaskId(event.target.value);
          setSourceTaskId("");
        }}>
          <option value="">—</option>
          {candidates.map(task => <option value={task.taskId} key={task.taskId}>
            {process.roles.find(role => role.agentId === task.agentId)?.role} · {task.taskId}
          </option>)}
        </select>
      </label>
      {target && sources.length > 0 && <label className="grid gap-1">{t($ => $.handoff.source_task)}
        <select className="min-w-0 rounded-md border bg-background p-2" value={sourceTaskId} onChange={event => setSourceTaskId(event.target.value)}>
          <option value="">—</option>
          {sources.map(task => <option value={task.taskId} key={task.taskId}>{task.taskId}</option>)}
        </select>
      </label>}
      <label className="grid gap-1">{t($ => $.handoff.next_work)}
        <Textarea required maxLength={4000} value={nextWork} onChange={event => setNextWork(event.target.value)} />
      </label>
      <Button type="submit" size="sm" className="w-fit" disabled={!target || !nextWork.trim()} aria-busy={save.isPending}>{t($ => $.handoff.save)}</Button>
    </fieldset>
    {save.isError && <p role="alert">{t($ => $.handoff.error)}</p>}
  </form>;
}

function HandoffRecord({ handoff, wsId, disabled, memberName, onSaved }: {
  handoff: TrainingHandoff; wsId: string; disabled: boolean; memberName: (id: string) => string; onSaved: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const paths = useWorkspacePaths();
  const token = useOperationToken();
  const [reason, setReason] = useState("");
  const decide = useMutation({
    mutationFn: (action: TrainingHandoffDecision["action"]) => {
      const input = { action, reason: reason.trim() };
      return api.decideTrainingHandoff(wsId, handoff.processId, handoff.id, { ...input, clientToken: token(input) });
    },
    onSuccess: onSaved,
  });
  const blocked = {
    task_unavailable: t($ => $.handoff.blocked.task_unavailable),
    recipient_unavailable: t($ => $.handoff.blocked.recipient_unavailable),
    basis_changed: t($ => $.handoff.blocked.basis_changed),
  };
  const blocker = Object.entries(blocked).find(([key]) => handoff.blockedReason === key)?.[1];
  return <details className="min-w-0 rounded-md border p-2">
    <summary className="cursor-pointer break-words">
      {t($ => $.handoff.states[handoff.state])} · {handoff.recipientRole.role} · {memberName(handoff.recipientUserId)}
    </summary>
    {!!handoff.blockedReason && <p role="status">{blocker ?? t($ => $.unknown)}</p>}
    <dl className="grid min-w-0 gap-2 text-caption">
      <div><dt>{t($ => $.handoff.next_work)}</dt><dd className="whitespace-pre-wrap break-words">{handoff.nextWork}</dd></div>
      <div><dt>{t($ => $.handoff.from)}</dt><dd className="break-all">{memberName(handoff.askedBy)} · <time dateTime={handoff.createdAt}>{new Date(handoff.createdAt).toLocaleString(locale)}</time></dd></div>
      <div><dt>{t($ => $.handoff.task)}</dt><dd className="break-all">
        {handoff.issueId ? <AppLink className="underline" href={paths.issueDetail(handoff.issueId)}>{handoff.taskId}</AppLink> : handoff.taskId}
      </dd></div>
      {handoff.sourceTaskId && <div><dt>{t($ => $.handoff.source_task)}</dt><dd className="break-all">{handoff.sourceTaskId}</dd></div>}
      <div><dt>{t($ => $.handoff.stage)}</dt><dd>{t($ => $.training.stages[handoff.stage])}</dd></div>
      <div><dt>{t($ => $.training.fixed_ontology)}</dt><dd className="break-all">{handoff.ontologyVersion} · {handoff.ontologyDigest} · {handoff.consumerContract} · {handoff.contractDigest}</dd></div>
      <div><dt>{t($ => $.handoff.g1)}</dt><dd className="break-all">{handoff.g1ReviewId} · {memberName(handoff.g1ApproverId)} · {handoff.objectiveDigest}</dd></div>
      {handoff.resolvedAt && <div><dt>{t($ => $.handoff.record)}</dt><dd className="break-all">
        {handoff.resolvedBy && memberName(handoff.resolvedBy)} · <time dateTime={handoff.resolvedAt}>{new Date(handoff.resolvedAt).toLocaleString(locale)}</time>
        {handoff.resolutionReason && <> · {handoff.resolutionReason}</>}
      </dd></div>}
    </dl>
    {handoff.canDecide && <fieldset className="grid min-w-0 gap-2" disabled={disabled || decide.isPending}>
      <label className="grid gap-1">{t($ => $.training.reason)}<Textarea maxLength={4000} value={reason} onChange={event => setReason(event.target.value)} /></label>
      <div className="flex flex-wrap gap-2">
        {(["return", "reject"] as const).map(action => <Button key={action} type="button" size="sm" variant="outline"
          disabled={!reason.trim()} aria-busy={decide.isPending} onClick={() => decide.mutate(action)}>{t($ => $.handoff.actions[action])}</Button>)}
      </div>
    </fieldset>}
    {decide.isError && <p role="alert">{t($ => $.handoff.error)}</p>}
  </details>;
}
