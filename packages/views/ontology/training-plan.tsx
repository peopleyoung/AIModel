"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { trainingPlanOptions, trainingProcessKeys, type TrainingPlan, type TrainingPlanInput, type TrainingPlanReview, type TrainingPlanRevision } from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";
import { useOperationToken } from "./use-operation-token";

export function TrainingPlanPanel({ wsId, processId }: { wsId: string; processId: string }) {
  const { t } = useT("ontology");
  const cache = useQueryClient();
  const query = useQuery(trainingPlanOptions(wsId, processId));
  const [editing, setEditing] = useState(false);
  const token = useOperationToken();
  const refresh = () => { void cache.invalidateQueries({ queryKey: trainingProcessKeys.all(wsId) }); };
  const request = useMutation({
    mutationFn: (plan: TrainingPlanRevision) => {
      const body = { expectedRevision: plan.revision, contentDigest: plan.contentDigest };
      return api.requestTrainingPlanReview(wsId, processId, { ...body, clientToken: token(body) });
    },
    onSuccess: refresh,
  });
  if (query.isPending) return <p role="status">{t($ => $.loading)}</p>;
  if (query.isError) return <div role="alert">
    <p>{t($ => $.plan.error)}</p>
    <Button size="sm" variant="outline" onClick={() => { void query.refetch(); }}>{t($ => $.retry)}</Button>
  </div>;
  const data = query.data;
  const busy = query.isFetching || request.isPending;
  const blocker = (["g2_required", "runner_unavailable", "plan_required", "inputs_changed", "resource_budget_unavailable", "invalid_runner_spec"] as const).find(value => value === data.blockedReason);
  const { state } = data;
  const stateLabel = state === "waiting" || state === "ready" ? t($ => $.plan[state]) : t($ => $.publication.states[state]);
  return <section aria-label={t($ => $.plan.title)} className="grid min-w-0 gap-3 rounded-md border p-3">
    <h4 className="text-heading-sm">{t($ => $.plan.title)} · {stateLabel}</h4>
    <p className="text-caption">{t($ => $.authorization.title)} · {t($ => $.authorization.states[data.authorizationState])}</p>
    {data.blockedReason && <p role="status">{blocker ? t($ => $.plan.blockers[blocker]) : t($ => $.unknown)}</p>}
    {data.current && <PlanEvidence value={data.current} previous={data.revisions[1]} />}
    <div className="flex flex-wrap gap-2">
      {data.canEdit && <Button size="sm" variant="outline" disabled={busy} onClick={() => setEditing(value => !value)}>{t($ => $.plan.edit)}</Button>}
      {data.canRequest && data.current && <Button size="sm" disabled={busy} aria-busy={request.isPending} onClick={() => { if (data.current) request.mutate(data.current); }}>{t($ => $.plan.request)}</Button>}
      <Button size="sm" variant="outline" disabled={busy} onClick={refresh}>{t($ => $.training.refresh)}</Button>
    </div>
    {editing && data.canEdit && <PlanForm key={data.current?.revision ?? 0} data={data} onSaved={() => { setEditing(false); refresh(); }} />}
    {request.isError && <p role="alert">{t($ => $.plan.error)}</p>}
    {data.reviews.map(review => <PlanReview key={`${review.id}:${review.events.at(-1)?.sequence}`} data={data} review={review} busy={busy} onSaved={refresh} />)}
  </section>;
}

function PlanForm({ data, onSaved }: { data: TrainingPlan; onSaved: () => void }) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const current = data.current;
  const [runnerId, setRunnerId] = useState(current?.spec.runnerId ?? data.runners[0]?.id ?? "");
  const [cpus, setCPUs] = useState(current ? String(current.resources.cpus) : "");
  const [memory, setMemory] = useState(current ? String(current.resources.memoryMiB) : "");
  const [gpus, setGPUs] = useState(current ? String(current.resources.gpus) : "0");
  const [duration, setDuration] = useState(current ? String(current.spec.timeoutSeconds) : "");
  const [config, setConfig] = useState(JSON.stringify(current?.spec.config ?? {}, null, 2));
  const [outputName, setOutputName] = useState(current?.spec.outputName ?? "");
  const [stop, setStop] = useState(current?.stopConditions ?? "");
  const [reason, setReason] = useState("");
  const [split, setSplit] = useState(current?.spec.evaluationSplit ?? "");
  const [protocol, setProtocol] = useState(current?.spec.evaluationProtocol ?? "");
  const [evaluationCode, setEvaluationCode] = useState(current?.spec.evaluationCodeSHA256 ?? "");
  const runner = data.runners.find(item => item.id === runnerId);
  const reference = (role: string) => {
    const input = data.dataset?.inputs.find(item => item.role === role);
    return input ? { versionId: input.versionId, manifestDigest: input.manifestDigest } : undefined;
  };
  const dataset = reference("dataset");
  const evaluation = reference("evaluation");
  const save = useMutation({
    mutationFn: () => {
      if (!runner || !dataset) throw new Error("Missing fixed training inputs");
      const params: unknown = JSON.parse(config);
      if (!params || typeof params !== "object" || Array.isArray(params)) throw new Error("Invalid runner configuration");
      const configValues: Record<string, unknown> = Object.fromEntries(Object.entries(params));
      const body: Omit<TrainingPlanInput, "clientToken"> = {
        spec: { runnerId: runner.id, dataset, baseModel: reference("base_model"), evaluation, codeSHA256: runner.codeSHA256, environmentSHA256: runner.environmentSHA256,
          config: configValues, outputName: outputName.trim(), timeoutSeconds: Number(duration),
          evaluationSplit: split, evaluationProtocol: protocol, evaluationCodeSHA256: evaluationCode },
        resources: { cpus: Number(cpus), memoryMiB: Number(memory), gpus: Number(gpus) },
        stopConditions: stop.trim(), reason: reason.trim(), expectedRevision: current?.revision ?? 0,
      };
      return api.trainingPlan(data.workspaceId, data.processId, { ...body, clientToken: token(body) });
    },
    onSuccess: onSaved,
  });
  return <form onSubmit={event => { event.preventDefault(); save.mutate(); }} className="grid min-w-0 gap-2 rounded-md border p-3">
    <fieldset className="grid min-w-0 gap-2" disabled={save.isPending}>
      <label className="grid gap-1">{t($ => $.plan.runner)}
        <select required className="rounded-md border bg-background p-2" value={runnerId} onChange={event => setRunnerId(event.target.value)}>
          {data.runners.map(r => <option key={r.id} value={r.id}>{r.id}</option>)}
        </select>
      </label>
      {runner && <p className="break-all text-caption">{t($ => $.plan.code)} · {runner.codeSHA256}<br />{t($ => $.plan.environment)} · {runner.environmentSHA256}</p>}
      <div className="grid gap-2 sm:grid-cols-2">
        <label>{t($ => $.plan.cpus)}<Input type="number" required min={1} max={runner?.resources.cpus} value={cpus} onChange={e => setCPUs(e.target.value)} /></label>
        <label>{t($ => $.plan.memory)}<Input type="number" required min={1} max={runner?.resources.memoryMiB} value={memory} onChange={e => setMemory(e.target.value)} /></label>
        <label>{t($ => $.plan.gpus)}<Input type="number" required min={0} max={runner?.resources.gpus} value={gpus} onChange={e => setGPUs(e.target.value)} /></label>
        <label>{t($ => $.plan.duration)}<Input type="number" required min={60} max={604800} value={duration} onChange={e => setDuration(e.target.value)} /></label>
      </div>
      <label className="grid gap-1">{t($ => $.plan.config)}<textarea required rows={4} maxLength={65536} className="rounded-md border bg-background p-2 font-mono" value={config} onChange={e => setConfig(e.target.value)} /></label>
      {!!runner?.configKeys.length && <p className="break-words text-caption">{t($ => $.plan.parameters)} · {runner.configKeys.join(", ")}</p>}
      <label>{t($ => $.plan.output)}<Input required maxLength={200} value={outputName} onChange={e => setOutputName(e.target.value)} /></label>
      {evaluation && <>
        <label>{t($ => $.plan.split)}<Input required maxLength={200} value={split} onChange={e => setSplit(e.target.value)} /></label>
        <label>{t($ => $.training.fields.evaluationProtocol)}<Input required maxLength={2000} value={protocol} onChange={e => setProtocol(e.target.value)} /></label>
        <label>{t($ => $.plan.evaluation_code)}<Input required pattern="[a-f0-9]{64}" value={evaluationCode} onChange={e => setEvaluationCode(e.target.value)} /></label>
      </>}
      <label>{t($ => $.plan.stop)}<Input required maxLength={2000} value={stop} onChange={e => setStop(e.target.value)} /></label>
      <label>{t($ => $.training.reason)}<Input required maxLength={4000} value={reason} onChange={e => setReason(e.target.value)} /></label>
      <Button size="sm" type="submit" className="justify-self-start" aria-busy={save.isPending}>{t($ => $.plan.save)}</Button>
    </fieldset>
    {save.isError && <p role="alert">{t($ => $.plan.error)}</p>}
  </form>;
}

function PlanEvidence({ value, previous }: { value: TrainingPlanRevision; previous?: TrainingPlanRevision }) {
  const { t } = useT("ontology");
  const { spec, resources } = value;
  const priorKeys = new Set([...Object.keys(previous?.spec.config ?? {}), ...Object.keys(spec.config)]);
  const differences = previous ? [...priorKeys].filter(key => previous.spec.config[key] !== spec.config[key]) : [];
  return <dl className="grid min-w-0 gap-1 break-all text-caption">
    <div><dt>{t($ => $.revision)} {value.revision}</dt><dd>{value.contentDigest}</dd></div>
    <div><dt>{t($ => $.plan.runner)}</dt><dd>{spec.runnerId}</dd></div>
    <div><dt>{t($ => $.plan.code)}</dt><dd>{spec.codeSHA256}</dd></div>
    <div><dt>{t($ => $.plan.environment)}</dt><dd>{spec.environmentSHA256}</dd></div>
    {([["dataset", spec.dataset], ["base_model", spec.baseModel], ["evaluation", spec.evaluation]] as const).map(([role, input]) => input && <div key={role}><dt>{t($ => $.dataset.roles[role])}</dt><dd>{input.versionId} · {input.manifestDigest}</dd></div>)}
    <div><dt>{t($ => $.plan.config)}</dt><dd><pre className="whitespace-pre-wrap">{JSON.stringify(spec.config, null, 2)}</pre></dd></div>
    {differences.length > 0 && <div><dt>{t($ => $.plan.changed_parameters)}</dt><dd>{differences.join(", ")}</dd></div>}
    <div><dt>{t($ => $.plan.budget)}</dt><dd>{t($ => $.plan.cpus)} {resources.cpus} · {t($ => $.plan.memory)} {resources.memoryMiB} · {t($ => $.plan.gpus)} {resources.gpus} · {t($ => $.plan.duration)} {spec.timeoutSeconds}</dd></div>
    <div><dt>{t($ => $.plan.output)}</dt><dd>{spec.outputName}</dd></div>
    {spec.evaluation && <div><dt>{t($ => $.training.fields.evaluationProtocol)}</dt><dd>{spec.evaluationSplit} · {spec.evaluationProtocol} · {spec.evaluationCodeSHA256}</dd></div>}
    <div><dt>{t($ => $.plan.stop)}</dt><dd>{value.stopConditions}</dd></div>
  </dl>;
}

function PlanReview({ data, review, busy, onSaved }: { data: TrainingPlan; review: TrainingPlanReview; busy: boolean; onSaved: () => void }) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const [reason, setReason] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const decide = useMutation({
    mutationFn: (action: "approve" | "return" | "reject" | "revoke") => {
      const body = { action, contentDigest: review.contentDigest, expectedEvent: review.events.at(-1)!.sequence, reason: reason.trim(), confirmed };
      return api.decideTrainingPlanReview(data.workspaceId, data.processId, review.id, { ...body, clientToken: token(body) });
    },
    onSuccess: onSaved,
  });
  const options = review.state === "approved" ? ["revoke"] as const : ["approve", "return", "reject"] as const;
  return <details open={review.canDecide}>
    <summary>{"G3"} · {t($ => $.publication.states[review.state])} · {t($ => $.revision)} {review.evidence.revision}</summary>
    {review.waitingForReviewer && <p role="status">{t($ => $.plan.reviewer)}</p>}
    <PlanEvidence value={review.evidence} />
    <ul className="grid gap-1 text-caption">
      {review.events.map(event => <li key={event.sequence} className="break-words">{t($ => $.publication.states[event.state])} · {event.reason}</li>)}
    </ul>
    {review.canDecide && <fieldset className="grid gap-2" disabled={busy || decide.isPending}>
      <label>{t($ => $.training.reason)}<Input value={reason} maxLength={4000} onChange={e => { setReason(e.target.value); setConfirmed(false); }} /></label>
      <label className="flex gap-2"><input type="checkbox" checked={confirmed} onChange={e => setConfirmed(e.target.checked)} />{t($ => $.plan.confirm)}</label>
      <div className="flex flex-wrap gap-2">
        {options.map(action => <Button key={action} type="button" size="sm" variant={action === "approve" ? "default" : "outline"} disabled={!confirmed || !reason.trim()} onClick={() => decide.mutate(action)}>{t($ => $.plan.actions[action])}</Button>)}
      </div>
    </fieldset>}
    {decide.isError && <p role="alert">{t($ => $.plan.error)}</p>}
  </details>;
}
