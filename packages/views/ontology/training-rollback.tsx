"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { trainingProcessKeys, trainingRollbacksOptions, type TrainingDeployment, type TrainingReleasePause, type TrainingRollback } from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useLocale, useT } from "../i18n";
import { useOperationToken } from "./use-operation-token";

export function TrainingRollbackPanel({ item, paused, disabled }: { item: TrainingDeployment; paused: boolean; disabled: boolean }) {
  const { t } = useT("ontology");
  const [open, setOpen] = useState(false);
  const client = useQueryClient();
  const { workspaceId, processId } = item.plan;
  const refresh = () => client.invalidateQueries({ queryKey: trainingProcessKeys.all(workspaceId) });
  const query = useQuery({ ...trainingRollbacksOptions(workspaceId, processId, item.id), enabled: open });
  const propose = useMutation({
    mutationFn: () => api.writeTrainingRollback(workspaceId, processId, item.id),
    onSettled: refresh,
  });
  const busy = disabled || query.isFetching || query.isError || propose.isPending;
  const data = query.data;
  return <section aria-label={t($ => $.rollback.title)} className="grid min-w-0 gap-2">
    <Button type="button" variant="outline" size="sm" className="w-fit" aria-expanded={open}
      onClick={() => setOpen(value => !value)}>{t($ => $.rollback.title)}</Button>
    {open && <>
      {query.isPending && <p role="status">{t($ => $.loading)}</p>}
      {query.isError && <div role="alert">
        <p>{t($ => $.rollback.error)}</p>
        <Button type="button" variant="outline" size="sm" onClick={() => { void query.refetch(); }}>{t($ => $.retry)}</Button>
      </div>}
      {propose.isError && <p role="alert">{t($ => $.rollback.error)}</p>}
      {data && <>
        {paused && data.blockedReason && <p role="status">
          {t($ => $.rollback.details[data.blockedReason as keyof typeof $.rollback.details] ?? $.rollback.states.unknown)}
        </p>}
        {data.canPropose && <Button type="button" size="sm" className="w-fit" variant="outline" aria-busy={propose.isPending}
          disabled={busy} onClick={() => propose.mutate()}>{t($ => $.rollback.propose)}</Button>}
        {data.items.filter(record => record.environment === item.plan.target?.environment && record.service === item.plan.target?.service &&
          record.releaseId === item.plan.id && record.releaseDigest === item.plan.contentDigest && record.g5ReviewId === item.reviewId &&
          record.current.modelVersionId === item.plan.modelVersionId && record.target.externalId === item.plan.spec.rollbackDeployment
        ).map(record => <RollbackRecord key={record.id} record={record} item={item} pause={data.pause} busy={busy}
          canConfirm={data.canPropose} canResume={data.canResume} canObserve={data.canObserve} refresh={refresh} />)}
      </>}
    </>}
  </section>;
}

function RollbackRecord({ record, item, pause, busy, canConfirm, canResume, canObserve, refresh }: {
  record: TrainingRollback; item: TrainingDeployment; pause: TrainingReleasePause | null; busy: boolean;
  canConfirm: boolean; canResume: boolean; canObserve: boolean; refresh: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const token = useOperationToken();
  const [confirmingAction, setConfirmingAction] = useState<"confirm" | "resume" | null>(null);
  const [confirmed, setConfirmed] = useState(false);
  const [reason, setReason] = useState("");
  const { workspaceId, processId } = item.plan;
  const action = record.state === "verified" ? "resume" : "confirm";
  const confirming = confirmingAction === action;
  const operation = useMutation<TrainingRollback | TrainingReleasePause, Error, "confirm" | "observation" | "resume">({
    mutationFn: (mode: "confirm" | "observation" | "resume") => {
      if (mode === "observation") return api.writeTrainingRollback(workspaceId, processId, item.id, { action: mode, id: record.id });
      const input = { reason: reason.trim(), confirmed, contentDigest: record.contentDigest };
      const request = { ...input, clientToken: token({ ...input, mode }) };
      return mode === "resume" ? api.resumeTrainingRelease(workspaceId, processId, item.id, record.pauseId, record.id, request)
        : api.writeTrainingRollback(workspaceId, processId, item.id, { action: mode, id: record.id, input: request });
    },
    onSuccess: () => { setConfirmingAction(null); setConfirmed(false); setReason(""); },
    onSettled: refresh,
  });
  const stillPaused = pause?.id === record.pauseId && !pause.resumedAt;
  const showConfirm = record.state === "proposed" && canConfirm && stillPaused && record.feasible && Date.parse(record.expiresAt) > Date.now();
  const showResume = record.state === "verified" && stillPaused && canResume;
  const showObserve = canObserve && !!record.operationId && !["blocked", "verified"].includes(record.state);
  const disabled = busy || operation.isPending;
  return <article className="grid min-w-0 gap-2 rounded-md border p-2">
    <p role="status">{t($ => $.rollback.states[record.state])}</p>
    {record.blockedReason && <p>{t($ => $.rollback.details[record.blockedReason as keyof typeof $.rollback.details] ?? $.rollback.states.unknown)}</p>}
    <div className="grid min-w-0 gap-2 md:grid-cols-2">
      <ServingIdentity value={record.current} label={t($ => $.rollback.current)} />
      <ServingIdentity value={record.target} label={t($ => $.rollback.target)} />
    </div>
    <dl className="grid min-w-0 gap-2 text-caption">
      <div><dt>{t($ => $.rollback.impact)}</dt><dd className="break-words">{new Intl.NumberFormat(locale, { style: "percent" }).format(record.coverage / 100)} · {record.impact}</dd></div>
      <div><dt>{t($ => $.release.labels.rollbackPlan)}</dt><dd className="break-words">{record.plan}</dd></div>
      <div><dt>{t($ => $.rollback.evidence)}</dt><dd className="break-all">{record.inspectionEvidence}</dd></div>
      <div><dt>{t($ => $.rollback.pause)}</dt><dd className="break-all">{record.pauseId}</dd></div>
      <div><dt>{t($ => $.rollback.proposed_by)}</dt><dd className="break-all">{record.proposedBy}</dd></div>
      {record.state === "proposed" && <div><dt>{t($ => $.rollback.expires)}</dt><dd>{new Date(record.expiresAt).toLocaleString(locale)}</dd></div>}
      {record.confirmedBy && <div><dt>{t($ => $.rollback.confirmed_by)}</dt><dd className="break-all">{record.confirmedBy} · {record.operationId}</dd></div>}
      {record.reason && <div><dt>{t($ => $.rollback.reason)}</dt><dd className="break-words">{record.reason}</dd></div>}
      {record.observation && <div><dt>{t($ => $.deployment.observed)}</dt><dd className="break-all">
        {record.observation.serving.externalId} · {new Date(record.observation.observedAt).toLocaleString(locale)}
      </dd></div>}
      {record.observation?.healthEvidence && <div><dt>{t($ => $.deployment.health)}</dt><dd className="break-all">{record.observation.healthEvidence}</dd></div>}
      {pause?.id === record.pauseId && pause.resumedAt && <div><dt>{t($ => $.rollback.resumed)}</dt>
        <dd className="break-all">{new Date(pause.resumedAt).toLocaleString(locale)} · {pause.resumedBy} · {pause.resumeOperationId}</dd>
        <dd className="break-words">{pause.resumeReason}</dd>
      </div>}
    </dl>
    {showObserve && <Button type="button" variant="outline" size="sm" className="w-fit" disabled={disabled} aria-busy={operation.isPending}
      onClick={() => operation.mutate("observation")}>{t($ => $.rollback.observe)}</Button>}
    {(showConfirm || showResume) && <>
      <Button type="button" variant="outline" size="sm" className="w-fit" aria-expanded={confirming} disabled={disabled}
        onClick={() => { setConfirmingAction(confirming ? null : action); setConfirmed(false); }}>
        {showResume ? t($ => $.rollback.resume) : t($ => $.rollback.review)}
      </Button>
      {confirming && <form className="grid min-w-0 gap-2" onSubmit={event => {
        event.preventDefault();
        if (!disabled && confirmed && reason.trim()) operation.mutate(action);
      }}>
        <label className="grid gap-1">{t($ => $.rollback.reason)}
          <Textarea required value={reason} maxLength={4000} disabled={disabled}
            onChange={event => { setReason(event.target.value); setConfirmed(false); }} />
        </label>
        <label className="flex items-start gap-2">
          <input type="checkbox" checked={confirmed} disabled={disabled || !reason.trim()} onChange={event => setConfirmed(event.target.checked)} />
          {showResume ? t($ => $.rollback.resume_confirm) : t($ => $.rollback.confirm)}
        </label>
        <Button type="submit" size="sm" className="w-fit" disabled={disabled || !confirmed || !reason.trim()} aria-busy={operation.isPending}>
          {showResume ? t($ => $.rollback.resume_apply) : t($ => $.rollback.apply)}
        </Button>
      </form>}
    </>}
    {operation.isError && <p role="alert">{t($ => $.rollback.error)}</p>}
  </article>;
}

function ServingIdentity({ value, label }: { value: TrainingRollback["current"]; label: string }) {
  const { t } = useT("ontology");
  return <div className="grid min-w-0 gap-1">
    <p className="font-medium">{label}</p>
    <dl className="grid min-w-0 gap-1 text-caption">
      <div><dt>{t($ => $.deployment.identity)}</dt><dd className="break-all">{value.externalId}</dd></div>
      <div><dt>{t($ => $.release.labels.model)}</dt><dd className="break-all">{value.modelVersionId} · {value.manifest}</dd></div>
      <div><dt>{t($ => $.release.labels.programDigest)}</dt><dd className="break-all">{value.program}</dd></div>
      <div><dt>{t($ => $.release.labels.configurationDigest)}</dt><dd className="break-all">{value.configuration}</dd></div>
    </dl>
  </div>;
}
