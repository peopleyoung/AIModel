"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  trainingProcessKeys, trainingReleaseOptions, type StageReviewDecision, type TrainingAcceptanceReview,
  type TrainingRelease, type TrainingReleaseRevision, type TrainingReleaseReview, type TrainingReleaseSpec,
} from "@multica/core/ontology";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useLocale, useT } from "../i18n";
import { AppLink } from "../navigation";
import { TrainingDeploymentPanel } from "./training-deployment";
import { useOperationToken } from "./use-operation-token";

export function TrainingReleasePanel({ wsId, processId, accepted, disabled }: {
  wsId: string; processId: string; accepted?: TrainingAcceptanceReview; disabled: boolean;
}) {
  const { t } = useT("ontology");
  const release = useQuery(trainingReleaseOptions(wsId, processId));
  if (!release.data?.current && !accepted) return null;
  return <section aria-label={t($ => $.release.title)} className="grid min-w-0 gap-3 rounded-md border p-3">
    <h5 className="font-medium">{t($ => $.release.title)}</h5>
    {release.isPending && <p role="status">{t($ => $.loading)}</p>}
    {release.isError && <p role="alert">{t($ => $.release.error)}{" "}
      <Button size="sm" variant="outline" onClick={() => { void release.refetch(); }}>{t($ => $.retry)}</Button>
    </p>}
    {release.data && <ReleaseReviewPanel key={release.data.current?.id ?? "new"} data={release.data} accepted={accepted}
      disabled={disabled || release.isFetching || release.isError} />}
  </section>;
}

function ReleaseReviewPanel({ data, accepted, disabled }: {
  data: TrainingRelease; accepted?: TrainingAcceptanceReview; disabled: boolean;
}) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const token = useOperationToken();
  const [editing, setEditing] = useState(false);
  const refresh = () => client.invalidateQueries({ queryKey: trainingProcessKeys.all(data.workspaceId) });
  const request = useMutation({
    mutationFn: () => {
      if (!data.current || !data.canRequest) throw new Error("Missing G5 release evidence");
      const prior = data.reviews[0];
      const input = { expectedRevision: data.current.revision, contentDigest: data.current.contentDigest };
      const clientToken = token({ ...input, review: prior?.id, event: prior?.events.at(-1)?.sequence });
      return api.requestTrainingRelease(data.workspaceId, data.processId, { ...input, clientToken });
    },
    onSuccess: refresh,
  });
  const busy = disabled || request.isPending;
  const state = data.state === "waiting" ? undefined : t($ => $.publication.states[data.state === "waiting" ? "unknown" : data.state]);
  const blocker = data.blockedReason ? t($ => $.release.blockers[data.blockedReason || "unknown"]) : undefined;
  return <>
    <p role="status">{[state, blocker].filter(Boolean).join(" · ")}</p>
    {data.current && <ReleaseEvidence plan={data.current} previous={data.previous ?? undefined} />}
    <div className="flex flex-wrap gap-2">
      {data.canEdit && accepted && <Button type="button" size="sm" variant="outline" disabled={busy} aria-expanded={editing}
        onClick={() => setEditing(value => !value)}>{data.current ? t($ => $.release.edit) : t($ => $.release.create)}</Button>}
      {data.canRequest && <Button type="button" size="sm" disabled={busy || editing} aria-busy={request.isPending}
        onClick={() => request.mutate()}>{t($ => $.release.request)}</Button>}
    </div>
    {editing && data.canEdit && accepted && <ReleasePlanForm data={data} accepted={accepted} disabled={busy} onSaved={async () => {
      setEditing(false);
      await refresh();
    }} />}
    {request.isError && <p role="alert">{t($ => $.release.error)}</p>}
    {data.reviews.map(review => <ReleaseDecision key={`${review.id}:${review.events.at(-1)?.sequence}`} review={review}
      disabled={busy || editing} showEvidence={review.evidence.id !== data.current?.id} onSaved={refresh} />)}
    {data.current && <TrainingDeploymentPanel key={data.reviews[0]?.id ?? data.current.id} release={data} disabled={busy || editing} />}
  </>;
}

type ReleaseFields = Omit<TrainingReleaseSpec, "batches"> & { batches: string; reason: string };
const fields = [
  "target", "programDigest", "configurationDigest", "batches", "validationPolicy", "rollbackDeployment", "impact", "rollbackPlan", "reason",
] as const;

function ReleasePlanForm({ data, accepted, disabled, onSaved }: {
  data: TrainingRelease; accepted: TrainingAcceptanceReview; disabled: boolean; onSaved: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const prior = data.current?.spec;
  const [form, setForm] = useState<ReleaseFields>({
    target: "", programDigest: "", configurationDigest: "", validationPolicy: "",
    rollbackDeployment: "", impact: "", rollbackPlan: "", ...prior, batches: prior?.batches.join(", ") ?? "100", reason: "",
  });
  const save = useMutation({
    mutationFn: () => {
      const { reason, batches, ...spec } = form;
      const input = {
        runId: accepted.evidence.trainingRunId, acceptanceReviewId: accepted.id, expectedRevision: data.current?.revision ?? 0,
        reason: reason.trim(), spec: { ...spec, batches: batches.split(",").map(value => Number(value.trim())) },
      };
      return api.saveTrainingRelease(data.workspaceId, data.processId, { ...input, clientToken: token(input) });
    },
    onSuccess: onSaved,
  });
  const busy = disabled || save.isPending;
  return <form className="grid min-w-0 gap-2" onSubmit={event => { event.preventDefault(); if (!busy) save.mutate(); }}>
    <p className="break-all text-caption">{t($ => $.release.labels.model)} · {accepted.evidence.modelVersionId}</p>
    <p className="text-caption">{t($ => $.release.references)}</p>
    <fieldset disabled={busy} className="grid min-w-0 gap-2">
      {fields.map(key => {
        const change = (value: string) => setForm(current => ({ ...current, [key]: value }));
        const long = key === "impact" || key === "rollbackPlan" || key === "reason";
        const digest = key === "programDigest" || key === "configurationDigest";
        return <label key={key} className="grid min-w-0 gap-1">{t($ => $.release.labels[key])}
          {long ? <Textarea required maxLength={4000} value={form[key]} onChange={event => change(event.target.value)} /> :
            <Input required pattern={digest ? "[a-f0-9]{64}" : key === "batches" ? "[0-9, ]+" : undefined}
              maxLength={digest ? 64 : 160} value={form[key]} onChange={event => change(event.target.value)} />}
        </label>;
      })}
      <Button type="submit" size="sm" className="w-fit" disabled={busy} aria-busy={save.isPending}>{t($ => $.release.save)}</Button>
    </fieldset>
    {save.isError && <p role="alert">{t($ => $.release.error)}</p>}
  </form>;
}

function releaseFields(plan: TrainingReleaseRevision) {
  return {
    model: `${plan.modelVersionId} · ${plan.modelManifest}`,
    g4: `${plan.acceptanceReviewId} · ${plan.acceptanceDigest}`,
    target: [plan.spec.target, plan.target?.environment, plan.target?.service].filter(Boolean).join(" · "),
    programDigest: plan.spec.programDigest,
    configurationDigest: plan.spec.configurationDigest,
    batches: plan.spec.batches.map(batch => `${batch}%`).join(" → "),
    validationPolicy: [plan.spec.validationPolicy, plan.target?.validationCriteria].filter(Boolean).join("\n"),
    rollbackDeployment: plan.spec.rollbackDeployment,
    rollbackModelManifest: plan.target?.rollbackModelManifest ?? "",
    rollbackProgramDigest: plan.target?.rollbackProgramDigest ?? "",
    rollbackConfigurationDigest: plan.target?.rollbackConfigurationDigest ?? "",
    impact: plan.spec.impact,
    rollbackPlan: plan.spec.rollbackPlan,
    ontology: `${plan.ontologyVersion} · ${plan.ontologyDigest}`,
    connector: plan.target ? `${plan.target.connectorVersion} · ${plan.target.policyDigest}` : "",
  };
}

function ReleaseEvidence({ plan, previous }: { plan: TrainingReleaseRevision; previous?: TrainingReleaseRevision }) {
  const { t } = useT("ontology");
  const paths = useWorkspacePaths();
  const values = releaseFields(plan);
  const prior = previous ? releaseFields(previous) : undefined;
  const keys = Object.keys(values) as (keyof typeof values)[];
  return <div className="grid min-w-0 gap-2 text-caption">
    <p className="break-all">{t($ => $.release.labels.plan)} · {t($ => $.revision)} {plan.revision} · {plan.id} · {plan.contentDigest}</p>
    <AppLink className="w-fit underline" href={paths.assetDetail(plan.modelAssetId, plan.modelVersionId)}>
      {t($ => $.acceptance.delivered_model)}
    </AppLink>
    <dl className="grid min-w-0 gap-2">
      {keys.filter(key => values[key]).map(key => <div key={key} className="min-w-0">
        <dt className="font-medium">{t($ => $.release.labels[key])}</dt>
        {prior?.[key] && prior[key] !== values[key] && <dd className="whitespace-pre-wrap break-words text-muted-foreground">
          {t($ => $.publication.before)} · {prior[key]}
        </dd>}
        <dd className="whitespace-pre-wrap break-words">{values[key]}</dd>
      </div>)}
    </dl>
    <p className="whitespace-pre-wrap break-words">{plan.reason}</p>
  </div>;
}

function ReleaseDecision({ review, disabled, showEvidence, onSaved }: {
  review: TrainingReleaseReview; disabled: boolean; showEvidence: boolean; onSaved: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const token = useOperationToken();
  const [reason, setReason] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const last = review.events.at(-1);
  const decide = useMutation({
    mutationFn: (action: StageReviewDecision["action"]) => {
      if (!last || !review.canDecide || !confirmed) throw new Error("Missing G5 decision evidence");
      const { workspaceId, processId, contentDigest } = review.evidence;
      const input = { action, contentDigest, expectedEvent: last.sequence, reason: reason.trim(), confirmed };
      return api.decideTrainingRelease(workspaceId, processId, review.id, { ...input, clientToken: token(input) });
    },
    onSuccess: onSaved,
  });
  const options = review.state === "approved" ? ["revoke"] as const : ["approve", "return", "reject"] as const;
  const state = review.state === "waiting" ? t($ => $.publication.waiting) : t($ => $.publication.states[review.state === "waiting" ? "unknown" : review.state]);
  return <details className="rounded-md border p-2" open={review.canDecide || undefined}>
    <summary className="cursor-pointer">{t($ => $.release.review)} · {t($ => $.revision)} {review.evidence.revision} · {state}</summary>
    {showEvidence && <ReleaseEvidence plan={review.evidence} />}
    <p className="text-caption">{t($ => $.release.expires)} · {new Date(review.expiresAt).toLocaleString(locale)}</p>
    <ol className="grid min-w-0 gap-2 text-caption">
      {review.events.map(event => <li key={event.operationId} className="break-words">
        <p>{event.state === "waiting" ? t($ => $.publication.waiting) : t($ => $.publication.states[event.state === "waiting" ? "unknown" : event.state])} · {event.reason}</p>
        <p className="break-all text-muted-foreground">{event.actorId} · {event.operationId} · {new Date(event.createdAt).toLocaleString(locale)}</p>
      </li>)}
    </ol>
    {review.canDecide && <fieldset className="grid min-w-0 gap-2" disabled={disabled || decide.isPending}>
      <label className="grid gap-1">{t($ => $.release.decision_reason)}
        <Textarea required maxLength={4000} value={reason} onChange={event => { setReason(event.target.value); setConfirmed(false); }} />
      </label>
      <label className="flex items-start gap-2">
        <input type="checkbox" checked={confirmed} disabled={!reason.trim()} onChange={event => setConfirmed(event.target.checked)} />
        {t($ => $.release.confirm)}
      </label>
      <div className="flex flex-wrap gap-2">
        {options.map(action => <Button key={action} type="button" size="sm" variant={action === "approve" ? "default" : "outline"}
          disabled={!confirmed || !reason.trim()} aria-busy={decide.isPending} onClick={() => decide.mutate(action)}>
          {action === "approve" ? t($ => $.release.approve) : t($ => $.plan.actions[action])}
        </Button>)}
      </div>
    </fieldset>}
    {decide.isError && <p role="alert">{t($ => $.release.error)}</p>}
  </details>;
}
