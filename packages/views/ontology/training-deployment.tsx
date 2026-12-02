"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { trainingDeploymentsOptions, trainingProcessKeys, type TrainingDeployment, type TrainingRelease } from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useLocale, useT } from "../i18n";
import { TrainingFeedbackPanel } from "./training-feedback";
import { TrainingRollbackPanel } from "./training-rollback";
import { TrainingMonitor } from "./training-monitor";
import { useOperationToken } from "./use-operation-token";

export function TrainingDeploymentPanel({ release, disabled }: { release: TrainingRelease; disabled: boolean }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const token = useOperationToken();
  const [reason, setReason] = useState("");
  const [confirmingAction, setConfirmingAction] = useState<string | null>(null);
  const [confirmed, setConfirmed] = useState(false);
  const { workspaceId, processId, current } = release;
  const query = useQuery(trainingDeploymentsOptions(workspaceId, processId));
  const items = query.data?.items ?? [];
  const pauses = query.data?.pauses ?? [];
  const predecessor = items.find(item => item.id === query.data?.advanceFrom);
  const newCoverage = current?.spec.batches[predecessor ? predecessor.batchIndex + 1 : 0];
  const review = release.state === "approved" ? release.reviews[0] : undefined;
  const action = `${review?.id ?? ""}:${predecessor?.id ?? ""}`;
  const confirming = action === confirmingAction;
  const refresh = () => client.invalidateQueries({ queryKey: trainingProcessKeys.all(workspaceId) });
  const submit = useMutation({
    mutationFn: () => {
      if (!current || review?.state !== "approved" || (!query.data?.canSubmit && !predecessor) || !confirmed || !confirming) {
        throw new Error("Missing deployment authority");
      }
      const input = { releaseId: current.id, contentDigest: current.contentDigest, reviewId: review.id, reason: reason.trim(), confirmed };
      const request = { ...input, clientToken: token({ ...input, predecessor: predecessor?.id }) };
      return predecessor ? api.advanceTrainingDeployment(workspaceId, processId, predecessor.id, request)
        : api.submitTrainingDeployment(workspaceId, processId, request);
    },
    onSuccess: () => {
      setConfirmingAction(null);
      setConfirmed(false);
      setReason("");
    },
    onSettled: refresh,
  });
  const busy = disabled || query.isFetching || query.isError || submit.isPending;
  const canSubmit = (query.data?.canSubmit === true || !!predecessor) && !!current?.target?.ready && review?.state === "approved" && review.evidence.id === current.id;
  return <section aria-label={t($ => $.deployment.title)} className="grid min-w-0 gap-2 rounded-md border p-3">
    <h6 className="font-medium">{t($ => $.deployment.title)}</h6>
    {query.isPending && <p role="status">{t($ => $.loading)}</p>}
    {query.isError && <div role="alert">
      <p>{t($ => $.deployment.read_error)}</p>
      <Button type="button" size="sm" variant="outline" onClick={() => { void query.refetch(); }}>{t($ => $.retry)}</Button>
    </div>}
    {query.data?.blockedReason === "connector_unavailable" && <p role="status">{t($ => $.deployment.connector_unavailable)}</p>}
    {query.data?.blockedReason === "target_busy" && <p role="status">{t($ => $.deployment.target_busy)}</p>}
    {canSubmit && <Button type="button" size="sm" variant="outline" className="w-fit" disabled={busy} aria-expanded={confirming}
      onClick={() => { setConfirmingAction(confirming ? null : action); setConfirmed(false); }}>{predecessor ? t($ => $.deployment.prepare_batch) : t($ => $.deployment.start)}</Button>}
    {confirming && canSubmit && current?.target && <form className="grid min-w-0 gap-2" onSubmit={event => {
      event.preventDefault();
      if (!busy && confirmed && reason.trim()) submit.mutate();
    }}>
      <p className="break-words">{current.target.environment} · {current.target.service} · {newCoverage}%</p>
      <label className="grid min-w-0 gap-1">{t($ => $.deployment.reason)}
        <Textarea required maxLength={4000} value={reason} disabled={busy} onChange={event => { setReason(event.target.value); setConfirmed(false); }} />
      </label>
      <label className="flex items-start gap-2">
        <input type="checkbox" checked={confirmed} disabled={busy || !reason.trim()} onChange={event => setConfirmed(event.target.checked)} />
        {predecessor ? t($ => $.deployment.confirm_batch) : t($ => $.deployment.confirm)}
      </label>
      <Button type="submit" size="sm" className="w-fit" disabled={busy || !confirmed || !reason.trim()} aria-busy={submit.isPending}>
        {predecessor ? t($ => $.deployment.advance) : t($ => $.deployment.submit)}
      </Button>
    </form>}
    {submit.isError && <p role="alert">{t($ => $.deployment.submit_error)}</p>}
    {pauses.map(pause => <div key={pause.id} role="status" className="grid min-w-0 gap-1 rounded-md border p-2">
      <p>{t($ => $.deployment.paused_target, { environment: pause.targetEnvironment, service: pause.targetService })}</p>
      <p className="break-words">{pause.source === "monitoring" ?
        t($ => $.monitor.kinds[pause.reason as keyof typeof $.monitor.kinds] ?? $.monitor.kinds.unknown) : pause.reason}</p>
      {pause.pausedBy && <p className="break-all text-caption">{t($ => $.deployment.paused_by, { user: pause.pausedBy })}</p>}
    </div>)}
    {items.map((item, index) => {
      const isLatestForTarget = !items.slice(0, index).some(prior => sameDeploymentTarget(item, prior));
      const paused = pauses.some(pause => pause.targetEnvironment === item.plan.target?.environment && pause.targetService === item.plan.target?.service);
      return <DeploymentRecord key={item.id} item={item}
        canPause={query.data?.canPause === true && isLatestForTarget && !paused}
        canObserve={query.data?.canObserve === true} paused={paused} disabled={busy} onObserved={refresh} />;
    })}
  </section>;
}

function sameDeploymentTarget(a: TrainingDeployment, b: TrainingDeployment) {
  return a.plan.target?.environment === b.plan.target?.environment && a.plan.target?.service === b.plan.target?.service;
}

function DeploymentRecord({ item, canObserve, canPause, paused, disabled, onObserved }: {
  item: TrainingDeployment; canObserve: boolean; canPause: boolean; paused: boolean; disabled: boolean; onObserved: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const observe = useMutation({
    mutationFn: () => api.observeTrainingDeployment(item.plan.workspaceId, item.plan.processId, item.id),
    onSuccess: onObserved,
  });
  const canCheck = canObserve && !["failed", "ready", "blocked"].includes(item.state);
  const observed = item.observation;
  return <article className="grid min-w-0 gap-2 rounded-md border p-2">
    <p role="status">{t($ => $.deployment.states[item.state])}</p>
    {item.blockedReason && <p className="text-caption">{t($ => $.deployment.details[item.blockedReason as keyof typeof $.deployment.details] ?? $.deployment.states.unknown)}</p>}
    <dl className="grid min-w-0 gap-2 text-caption">
      <div><dt>{t($ => $.deployment.target)}</dt><dd className="break-words">{item.plan.target?.environment} · {item.plan.target?.service}</dd></div>
      <div><dt>{t($ => $.deployment.identity)}</dt><dd className="break-all">{item.id}{item.externalId && <> · {item.externalId}</>}</dd></div>
      <div><dt>{t($ => $.deployment.batch)}</dt><dd>{item.batchIndex + 1} / {item.plan.spec.batches.length}</dd></div>
      <div><dt>{t($ => $.deployment.coverage)}</dt><dd>{observed ? `${observed.coverage}% / ${item.coverage}%` : `${item.coverage}%`}</dd></div>
      <div><dt>{t($ => $.deployment.validation)}</dt><dd className="break-words">{item.plan.target?.validationCriteria}</dd></div>
      {observed && <div><dt>{t($ => $.deployment.observed)}</dt><dd>{new Date(observed.observedAt).toLocaleString(locale)}</dd></div>}
      {observed?.healthEvidence && <div><dt>{t($ => $.deployment.health)}</dt><dd className="break-all">{observed.healthEvidence}</dd></div>}
    </dl>
    {canCheck && <Button type="button" size="sm" variant="outline" className="w-fit" disabled={disabled || observe.isPending}
      aria-busy={observe.isPending} onClick={() => observe.mutate()}>{t($ => $.deployment.observe)}</Button>}
    {!canObserve && ["dispatching", "accepted", "deploying", "unknown", "unhealthy"].includes(item.state) &&
      <p>{t($ => $.deployment.connector_unavailable)}</p>}
    {item.externalId && <TrainingMonitor item={item} disabled={disabled} />}
    {item.externalId && <TrainingRollbackPanel item={item} paused={paused} disabled={disabled} />}
    {item.state === "ready" && <TrainingFeedbackPanel item={item} disabled={disabled} />}
    {canPause && <PauseRelease item={item} disabled={disabled || observe.isPending} onPaused={onObserved} />}
    {observe.isError && <p role="alert">{t($ => $.deployment.read_error)}</p>}
    <details>
      <summary className="cursor-pointer">{t($ => $.publication.audit)}</summary>
      <dl className="grid min-w-0 gap-2 text-caption">
        <div><dt>{t($ => $.release.labels.plan)}</dt><dd className="break-all">{item.plan.id} · {item.plan.contentDigest}</dd></div>
        <div><dt>{t($ => $.release.labels.model)}</dt><dd className="break-all">{item.plan.modelVersionId} · {item.plan.modelManifest}</dd></div>
        {item.previousDeploymentId && <div><dt>{t($ => $.deployment.previous_batch)}</dt><dd className="break-all">{item.previousDeploymentId}</dd></div>}
        <div><dt>{t($ => $.deployment.initiator)}</dt><dd className="break-all">{item.initiatedBy} · {item.operationId}</dd></div>
        <div><dt>{t($ => $.deployment.approver)}</dt><dd className="break-all">{item.approvedBy} · {item.reviewId} · {item.approvalOperation}</dd></div>
      </dl>
    </details>
  </article>;
}

function PauseRelease({ item, disabled, onPaused }: {
  item: TrainingDeployment; disabled: boolean; onPaused: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const [open, setOpen] = useState(false);
  const [reason, setReason] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const pause = useMutation({
    mutationFn: () => {
      const input = { reason: reason.trim(), confirmed };
      return api.pauseTrainingRelease(item.plan.workspaceId, item.plan.processId, item.id, { ...input, clientToken: token(input) });
    },
    onSuccess: onPaused,
  });
  const busy = disabled || pause.isPending;
  return <div className="grid min-w-0 gap-2">
    <Button type="button" variant="outline" size="sm" className="w-fit" disabled={busy} aria-expanded={open}
      onClick={() => { setOpen(value => !value); setConfirmed(false); }}>{t($ => $.deployment.pause)}</Button>
    {open && <form className="grid min-w-0 gap-2" onSubmit={event => {
      event.preventDefault();
      if (!busy && confirmed && reason.trim()) pause.mutate();
    }}>
      <label className="grid gap-1">{t($ => $.deployment.pause_reason)}
        <Textarea value={reason} maxLength={4000} required disabled={busy}
          onChange={event => { setReason(event.target.value); setConfirmed(false); }} />
      </label>
      <label className="flex items-start gap-2">
        <input type="checkbox" checked={confirmed} disabled={busy || !reason.trim()} onChange={event => setConfirmed(event.target.checked)} />
        {t($ => $.deployment.pause_confirm)}
      </label>
      <Button type="submit" size="sm" className="w-fit" disabled={busy || !reason.trim() || !confirmed} aria-busy={pause.isPending}>
        {t($ => $.deployment.pause_apply)}
      </Button>
      {pause.isError && <p role="alert">{t($ => $.deployment.pause_error)}</p>}
    </form>}
  </div>;
}
