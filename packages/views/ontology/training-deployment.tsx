"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { trainingDeploymentsOptions, trainingProcessKeys, type TrainingDeployment, type TrainingRelease } from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useLocale, useT } from "../i18n";
import { useOperationToken } from "./use-operation-token";

export function TrainingDeploymentPanel({ release, disabled }: { release: TrainingRelease; disabled: boolean }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const token = useOperationToken();
  const [reason, setReason] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [confirmed, setConfirmed] = useState(false);
  const { workspaceId, processId, current } = release;
  const query = useQuery(trainingDeploymentsOptions(workspaceId, processId));
  const review = release.state === "approved" ? release.reviews[0] : undefined;
  const refresh = () => client.invalidateQueries({ queryKey: trainingProcessKeys.all(workspaceId) });
  const submit = useMutation({
    mutationFn: () => {
      if (!current || review?.state !== "approved" || !query.data?.canSubmit || !confirmed) {
        throw new Error("Missing deployment authority");
      }
      const input = { releaseId: current.id, contentDigest: current.contentDigest, reviewId: review.id, reason: reason.trim(), confirmed };
      return api.submitTrainingDeployment(workspaceId, processId, { ...input, clientToken: token(input) });
    },
    onSuccess: async () => {
      setConfirming(false);
      setConfirmed(false);
      setReason("");
      await refresh();
    },
  });
  const busy = disabled || query.isFetching || query.isError || submit.isPending;
  const canSubmit = query.data?.canSubmit === true && !!current?.target?.ready && review?.state === "approved" && review.evidence.id === current.id;
  return <section aria-label={t($ => $.deployment.title)} className="grid min-w-0 gap-2 rounded-md border p-3">
    <h6 className="font-medium">{t($ => $.deployment.title)}</h6>
    {query.isPending && <p role="status">{t($ => $.loading)}</p>}
    {query.isError && <div role="alert">
      <p>{t($ => $.deployment.read_error)}</p>
      <Button type="button" size="sm" variant="outline" onClick={() => { void query.refetch(); }}>{t($ => $.retry)}</Button>
    </div>}
    {query.data?.blockedReason === "connector_unavailable" && <p role="status">{t($ => $.deployment.connector_unavailable)}</p>}
    {canSubmit && <Button type="button" size="sm" variant="outline" className="w-fit" disabled={busy} aria-expanded={confirming}
      onClick={() => { setConfirming(value => !value); setConfirmed(false); }}>{t($ => $.deployment.start)}</Button>}
    {confirming && canSubmit && current?.target && <form className="grid min-w-0 gap-2" onSubmit={event => {
      event.preventDefault();
      if (!busy && confirmed && reason.trim()) submit.mutate();
    }}>
      <p className="break-words">{current.target.environment} · {current.target.service} · {current.spec.batches[0]}%</p>
      <label className="grid min-w-0 gap-1">{t($ => $.deployment.reason)}
        <Textarea required maxLength={4000} value={reason} disabled={busy} onChange={event => { setReason(event.target.value); setConfirmed(false); }} />
      </label>
      <label className="flex items-start gap-2">
        <input type="checkbox" checked={confirmed} disabled={busy || !reason.trim()} onChange={event => setConfirmed(event.target.checked)} />
        {t($ => $.deployment.confirm)}
      </label>
      <Button type="submit" size="sm" className="w-fit" disabled={busy || !confirmed || !reason.trim()} aria-busy={submit.isPending}>
        {t($ => $.deployment.submit)}
      </Button>
    </form>}
    {submit.isError && <p role="alert">{t($ => $.deployment.submit_error)}</p>}
    {query.data?.items.map(item => <DeploymentRecord key={item.id} item={item}
      canObserve={query.data.canObserve} disabled={busy} onObserved={refresh} />)}
  </section>;
}

function DeploymentRecord({ item, canObserve, disabled, onObserved }: {
  item: TrainingDeployment; canObserve: boolean; disabled: boolean; onObserved: () => Promise<void>;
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
      <div><dt>{t($ => $.deployment.coverage)}</dt><dd>{observed ? `${observed.coverage}% / ${item.coverage}%` : `${item.coverage}%`}</dd></div>
      {observed && <div><dt>{t($ => $.deployment.observed)}</dt><dd>{new Date(observed.observedAt).toLocaleString(locale)}</dd></div>}
      {observed?.healthEvidence && <div><dt>{t($ => $.deployment.health)}</dt><dd className="break-all">{observed.healthEvidence}</dd></div>}
    </dl>
    {canCheck && <Button type="button" size="sm" variant="outline" className="w-fit" disabled={disabled || observe.isPending}
      aria-busy={observe.isPending} onClick={() => observe.mutate()}>{t($ => $.deployment.observe)}</Button>}
    {!canObserve && ["dispatching", "accepted", "deploying", "unknown", "unhealthy"].includes(item.state) &&
      <p>{t($ => $.deployment.connector_unavailable)}</p>}
    {observe.isError && <p role="alert">{t($ => $.deployment.read_error)}</p>}
    <details>
      <summary className="cursor-pointer">{t($ => $.publication.audit)}</summary>
      <dl className="grid min-w-0 gap-2 text-caption">
        <div><dt>{t($ => $.release.labels.plan)}</dt><dd className="break-all">{item.plan.id} · {item.plan.contentDigest}</dd></div>
        <div><dt>{t($ => $.release.labels.model)}</dt><dd className="break-all">{item.plan.modelVersionId} · {item.plan.modelManifest}</dd></div>
        <div><dt>{t($ => $.deployment.initiator)}</dt><dd className="break-all">{item.initiatedBy} · {item.operationId}</dd></div>
        <div><dt>{t($ => $.deployment.approver)}</dt><dd className="break-all">{item.approvedBy} · {item.reviewId} · {item.approvalOperation}</dd></div>
      </dl>
    </details>
  </article>;
}
