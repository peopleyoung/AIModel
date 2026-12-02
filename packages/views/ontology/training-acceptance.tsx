"use client";

import { useId, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import type { AssetTrainingRun } from "@multica/core/assets";
import {
  trainingProcessKeys, trainingRunAcceptanceOptions, type StageReviewDecision, type TrainingAcceptanceReview,
  type TrainingEvaluationEvidence, type TrainingEvaluationInput, type TrainingRunAcceptance,
} from "@multica/core/ontology";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useLocale, useT } from "../i18n";
import { AppLink } from "../navigation";
import { TrainingReleasePanel } from "./training-release";
import { TrainingIterationProposal } from "./training-iteration";
import { useOperationToken } from "./use-operation-token";

const selectClass = "min-w-0 rounded-md border bg-background p-2";

export function TrainingAcceptancePanel({ wsId, processId, runs }: {
  wsId: string; processId: string; runs: AssetTrainingRun[];
}) {
  const { t } = useT("ontology");
  const [runId, setRunId] = useState("");
  const selected = runs.find(run => run.id === runId) ?? runs[0];
  if (!selected) return null;
  return <section aria-label={t($ => $.acceptance.title)} className="grid min-w-0 gap-3 rounded-md border p-3">
    <h4 className="font-medium">{t($ => $.acceptance.title)}</h4>
    {runs.length > 1 && <RunSelect label={t($ => $.acceptance.candidate)} runs={runs} value={selected.id} onChange={setRunId} />}
    <AcceptanceCandidate key={selected.id} wsId={wsId} processId={processId} runId={selected.id} runs={runs} />
  </section>;
}

function RunSelect({ label, runs, value, onChange, optional }: {
  label: string; runs: AssetTrainingRun[]; value: string; onChange: (id: string) => void; optional?: boolean;
}) {
  return <label className="grid gap-1">{label}
    <select className={selectClass} value={value} onChange={event => onChange(event.target.value)}>
      {optional && <option value="">—</option>}
      {runs.map(run => <option key={run.id} value={run.id}>{run.runnerId} · {run.outputVersionId}</option>)}
    </select>
  </label>;
}

function AcceptanceCandidate({ wsId, processId, runId, runs }: { wsId: string; processId: string; runId: string; runs: AssetTrainingRun[] }) {
  const { t } = useT("ontology");
  const query = useQuery(trainingRunAcceptanceOptions(wsId, processId, runId));
  if (query.isPending) return <p role="status">{t($ => $.loading)}</p>;
  if (query.isError) return <div role="alert">
    <p>{t($ => $.acceptance.error)}</p>
    <Button size="sm" variant="outline" onClick={() => { void query.refetch(); }}>{t($ => $.retry)}</Button>
  </div>;
  return <CandidateEvidence data={query.data} busy={query.isFetching} runs={runs} />;
}

function CandidateEvidence({ data, busy, runs }: { data: TrainingRunAcceptance; busy: boolean; runs: AssetTrainingRun[] }) {
  const { t } = useT("ontology");
  const paths = useWorkspacePaths();
  const client = useQueryClient();
  const token = useOperationToken();
  const [recording, setRecording] = useState(false);
  const [evaluationId, setEvaluationId] = useState("");
  const evaluation = data.evaluations.find(item => item.id === evaluationId) ?? data.evaluations[0];
  const refresh = () => client.invalidateQueries({ queryKey: trainingProcessKeys.all(data.workspaceId) });
  const request = useMutation({
    mutationFn: (record: TrainingEvaluationEvidence) => {
      const input = { evaluationId: record.id, evidenceDigest: record.digest };
      const prior = data.reviews[0];
      const clientToken = token({ input, prior: prior?.id, event: prior?.events.at(-1)?.sequence });
      return api.requestTrainingAcceptance(data.workspaceId, data.processId, data.runId, { ...input, clientToken });
    },
    onSuccess: refresh,
  });
  const states = {
    waiting: t($ => $.plan.waiting), missing_evidence: t($ => $.acceptance.missing), ready: t($ => $.plan.ready),
    pending: t($ => $.publication.states.pending), approved: t($ => $.publication.states.approved),
    returned: t($ => $.publication.states.returned), rejected: t($ => $.publication.states.rejected),
    revoked: t($ => $.publication.states.revoked), expired: t($ => $.publication.states.expired),
    invalidated: t($ => $.publication.states.invalidated), unknown: t($ => $.unknown),
  };
  const blockers: Record<string, string> = {
    model_unavailable: t($ => $.acceptance.model_unavailable), test_split_unavailable: t($ => $.acceptance.test_unavailable),
    inputs_changed: t($ => $.acceptance.inputs_changed),
  };
  return <>
    <p role="status">{states[data.state]}{data.blockedReason && <> · {blockers[data.blockedReason] ?? t($ => $.unknown)}</>}</p>
    {data.accepted && <div className="grid gap-1">
      <AppLink href={paths.assetDetail(data.accepted.assetId, data.accepted.modelVersionId)} className="underline">
        {t($ => $.acceptance.delivered_model)}
      </AppLink>
    </div>}
    {data.testBasis && <div className="grid gap-1 text-caption">
      <AppLink href={paths.assetDetail(data.testBasis.assetId, data.testBasis.dataset.versionId)} className="w-fit underline">
        {t($ => $.acceptance.fixed_test)} · {data.testBasis.split}
      </AppLink>
      <p className="whitespace-pre-wrap break-words">{data.testBasis.protocol}</p>
    </div>}
    {data.canRecord && <div>
      <Button type="button" size="sm" variant="outline" aria-expanded={recording} onClick={() => setRecording(open => !open)}>
        {t($ => $.acceptance.record)}
      </Button>
      {recording && <EvaluationForm key={data.model?.manifestDigest} data={data} busy={busy} onSaved={async record => {
        setEvaluationId(record.id);
        setRecording(false);
        await refresh();
      }} />}
    </div>}
    {evaluation && <div className="grid min-w-0 gap-2">
      <EvaluationSelect records={data.evaluations} value={evaluation.id} onChange={setEvaluationId} />
      <EvaluationDetails record={evaluation} />
      <EvaluationComparison data={data} record={evaluation} runs={runs} />
      {data.canRequest && evaluation.source !== "unknown" && evaluation.status !== "unknown" &&
        evaluation.modelManifest === data.model?.manifestDigest &&
        <Button size="sm" className="w-fit" disabled={busy || request.isPending} aria-busy={request.isPending}
          onClick={() => request.mutate(evaluation)}>{t($ => $.acceptance.request)}</Button>}
      {request.isError && <p role="alert">{t($ => $.acceptance.error)}</p>}
    </div>}
    {data.reviews.map(review => <ReviewCard key={review.id} data={data} review={review} busy={busy || request.isPending} onSaved={refresh} />)}
    <TrainingIterationProposal data={data} disabled={busy || request.isPending} />
    <TrainingReleasePanel wsId={data.workspaceId} processId={data.processId} disabled={busy}
      accepted={data.accepted && data.reviews[0]?.state === "approved" ? data.reviews[0] : undefined} />
  </>;
}

function EvaluationSelect({ records, value, onChange }: { records: TrainingEvaluationEvidence[]; value: string; onChange: (id: string) => void }) {
  const { t } = useT("ontology");
  const locale = useLocale();
  return <label className="grid min-w-0 gap-1">{t($ => $.acceptance.evidence)}
    <select className={selectClass} value={value} onChange={event => onChange(event.target.value)}>
      {records.map(item => <option key={item.id} value={item.id}>
        {t($ => $.acceptance.source[item.source])} · {item.device} · {new Date(item.recordedAt).toLocaleString(locale)}
      </option>)}
    </select>
  </label>;
}

function EvaluationDetails({ record }: { record: TrainingEvaluationEvidence }) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const fields = [
    [t($ => $.acceptance.source_label), t($ => $.acceptance.source[record.source])],
    [t($ => $.acceptance.status_label), t($ => $.acceptance.status[record.status])],
    [t($ => $.acceptance.recorded_by), record.recordedBy],
    [t($ => $.acceptance.fixed_test), `${record.dataset.versionId} · ${record.dataset.manifestDigest} · ${record.split}`],
    [t($ => $.training.fields.evaluationProtocol), record.protocol],
    [t($ => $.plan.evaluation_code), record.codeSHA256],
    [t($ => $.plan.environment), record.environmentSHA256],
    [t($ => $.acceptance.device), record.device],
    [t($ => $.acceptance.reference), record.reference],
    [t($ => $.acceptance.limitations), record.limitations || t($ => $.acceptance.limits_missing)],
  ];
  return <div className="grid min-w-0 gap-2 rounded-md bg-muted/30 p-2 text-caption">
    <dl className="grid gap-1">{fields.filter(([, value]) => value).map(([label, value]) =>
      <div key={label}><dt className="text-muted-foreground">{label}</dt><dd className="whitespace-pre-wrap break-all">{value}</dd></div>)}
      {Object.entries(record.metrics).map(([key, value]) => <div key={key}>
        <dt className="break-all">{key}</dt><dd>{value.toLocaleString(locale, { maximumSignificantDigits: 10 })}</dd>
      </div>)}
    </dl>
    {record.errors.length > 0 && <div>
      <h5 className="font-medium">{t($ => $.acceptance.errors)}</h5>
      <ul>{record.errors.map(example => <li className="break-words" key={example.path}>{example.path} · {example.analysis}</li>)}</ul>
    </div>}
  </div>;
}

function EvaluationComparison({ data, record, runs }: {
  data: TrainingRunAcceptance; record: TrainingEvaluationEvidence; runs: AssetTrainingRun[];
}) {
  const { t } = useT("ontology");
  const [runId, setRunId] = useState("");
  const comparison = useQuery(trainingRunAcceptanceOptions(data.workspaceId, data.processId, runId === data.runId ? "" : runId));
  const candidates = runId === data.runId ? data.evaluations.filter(item => item.id !== record.id) : comparison.data?.evaluations;
  if (runs.length === 1 && data.evaluations.length < 2) return null;
  return <div className="grid min-w-0 gap-2">
    <RunSelect label={t($ => $.acceptance.compare)} runs={runs} value={runId} onChange={setRunId} optional />
    {runId && runId !== data.runId && comparison.isPending && <p role="status">{t($ => $.loading)}</p>}
    {runId && comparison.isError && <p role="alert">{t($ => $.acceptance.error)}</p>}
    {runId && candidates?.length === 0 && <p role="status">{t($ => $.acceptance.missing)}</p>}
    {!!candidates?.length && <ComparisonMetrics key={`${runId}:${record.id}`} record={record} candidates={candidates} />}
  </div>;
}

function ComparisonMetrics({ record, candidates }: { record: TrainingEvaluationEvidence; candidates: TrainingEvaluationEvidence[] }) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const [id, setId] = useState("");
  const other = candidates.find(item => item.id === id) ?? candidates[0];
  if (!other) return null;
  const keys = Object.keys(record.metrics).sort();
  const compatible = !!record.comparisonDigest && record.comparisonDigest === other.comparisonDigest &&
    keys.length === Object.keys(other.metrics).length && keys.every(key => Object.hasOwn(other.metrics, key));
  return <>
    <EvaluationSelect records={candidates} value={other.id} onChange={setId} />
    {compatible ? <div className="overflow-auto"><table className="w-full text-left text-caption">
      <caption className="text-left">{t($ => $.acceptance.compatible)}</caption>
      <thead><tr><th scope="col">{t($ => $.acceptance.metric)}</th><th scope="col">{t($ => $.acceptance.selected)}</th><th scope="col">{t($ => $.acceptance.comparison)}</th></tr></thead>
      <tbody>{keys.map(key => <tr key={key}><th scope="row" className="break-all">{key}</th>
        <td>{record.metrics[key]?.toLocaleString(locale, { maximumSignificantDigits: 10 })}</td>
        <td>{other.metrics[key]?.toLocaleString(locale, { maximumSignificantDigits: 10 })}</td>
      </tr>)}</tbody>
    </table></div> : <p role="status">{t($ => $.acceptance.incompatible)}</p>}
  </>;
}

function ReviewCard({ data, review, busy, onSaved }: {
  data: TrainingRunAcceptance; review: TrainingAcceptanceReview; busy: boolean; onSaved: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const token = useOperationToken();
  const [reason, setReason] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const decide = useMutation({
    mutationFn: (action: StageReviewDecision["action"]) => {
      const input = {
        action, expectedEvent: review.events.at(-1)!.sequence, contentDigest: review.contentDigest,
        reason: reason.trim(), confirmed,
      };
      return api.decideTrainingAcceptance(data.workspaceId, data.processId, data.runId, review.id, { ...input, clientToken: token(input) });
    },
    onSuccess: onSaved,
  });
  const evidence = review.evidence;
  const actions = review.state === "approved" ? ["revoke"] as const : ["approve", "return", "reject"] as const;
  return <details open={review.canDecide}>
    <summary>{t($ => $.publication.states[review.state])}</summary>
    {review.waitingForReviewer && <p role="status">{t($ => $.acceptance.reviewer)}</p>}
    <dl className="grid min-w-0 gap-2 text-caption">
      <div><dt>{t($ => $.training.fields.goal)}</dt><dd className="whitespace-pre-wrap break-words">{evidence.objective.goal}</dd></div>
      <div><dt>{t($ => $.training.fields.successCriteria)}</dt><dd className="whitespace-pre-wrap break-words">{evidence.objective.successCriteria}</dd></div>
      <div><dt>{t($ => $.training.fields.evaluationProtocol)}</dt><dd className="whitespace-pre-wrap break-words">{evidence.objective.evaluationProtocol}</dd></div>
      <div><dt>{t($ => $.acceptance.candidate)}</dt><dd className="break-all">{evidence.modelVersionId} · {evidence.manifestDigest}</dd></div>
      <div><dt>{t($ => $.acceptance.materials)}</dt><dd><ul>
        {evidence.files.map(file => <li key={file.path} className="break-all">{file.path} · {file.role} · {file.sha256}</li>)}
      </ul></dd></div>
      <div><dt>{t($ => $.acceptance.trace)}</dt><dd className="break-all">{`${evidence.trainingRunId} · G1 ${evidence.objectiveDigest} · G2 ${evidence.datasetDigest} · G3 ${evidence.run.planReviewId}`}</dd></div>
    </dl>
    <EvaluationDetails record={evidence.evaluation} />
    {review.canDecide && review.state === "pending" && !review.canApprove && <p role="status">{t($ => $.acceptance.approval_unavailable)}</p>}
    <ol className="grid gap-1 text-caption" aria-label={t($ => $.publication.audit)}>
      {review.events.map(event => <li key={event.sequence} className="break-words">
        {t($ => $.publication.states[event.state])} · {event.reason} · {event.actorId} · <time dateTime={event.createdAt}>{new Date(event.createdAt).toLocaleString(locale)}</time>
      </li>)}
    </ol>
    {review.canDecide && <fieldset disabled={busy || decide.isPending} className="grid min-w-0 gap-2">
      <label className="grid gap-1">{t($ => $.training.reason)}
        <Input value={reason} maxLength={4000} onChange={event => { setReason(event.target.value); setConfirmed(false); }} />
      </label>
      <label className="flex items-start gap-2">
        <input type="checkbox" checked={confirmed} onChange={event => setConfirmed(event.target.checked)} />
        {t($ => $.acceptance.confirm)}
      </label>
      <div className="flex flex-wrap gap-2">
        {actions.map(action => <Button key={action} size="sm" type="button" variant={action === "approve" ? "default" : "outline"}
          aria-busy={decide.isPending} disabled={!confirmed || !reason.trim() || (action === "approve" && !review.canApprove)}
          onClick={() => decide.mutate(action)}>{t($ => $.acceptance.actions[action])}</Button>)}
      </div>
    </fieldset>}
    {decide.isError && <p role="alert">{t($ => $.acceptance.error)}</p>}
  </details>;
}

type EvaluationFormValues = Pick<TrainingEvaluationInput, "status" | "protocol" | "codeSHA256" | "environmentSHA256" | "device" | "reference" | "limitations">;

function EvaluationForm({ data, busy, onSaved }: {
  data: TrainingRunAcceptance; busy: boolean; onSaved: (evaluation: TrainingEvaluationEvidence) => Promise<void>;
}) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const [values, setValues] = useState<EvaluationFormValues>({
    status: "completed", protocol: data.testBasis?.protocol ?? "", codeSHA256: "", environmentSHA256: "", device: "", reference: "", limitations: "",
  });
  const [metrics, setMetrics] = useState("");
  const [samples, setSamples] = useState<{ path: string; analysis: string }[]>([]);
  const [invalid, setInvalid] = useState(false);
  const instructionsId = useId();
  const save = useMutation({
    mutationFn: (body: Omit<TrainingEvaluationInput, "clientToken">) =>
      api.recordTrainingEvaluation(data.workspaceId, data.processId, data.runId, { ...body, clientToken: token(body) }),
    onSuccess: onSaved,
  });

  function submit(event: React.FormEvent) {
    event.preventDefault();
    const results = new Map<string, number>();
    if (values.status === "completed") {
      for (const line of metrics.split("\n").filter(line => line.trim())) {
        const parts = line.split("=");
        const name = parts[0]?.trim();
        const value = parts[1]?.trim();
        if (parts.length !== 2 || !name || !value || results.has(name) || !Number.isFinite(Number(value))) {
          setInvalid(true);
          return;
        }
        results.set(name, Number(value));
      }
      if (!results.size || results.size > 30) {
        setInvalid(true);
        return;
      }
    }
    setInvalid(false);
    save.mutate({ ...values, metrics: Object.fromEntries(results), errors: samples });
  }
  return <form className="mt-2 grid min-w-0 gap-2" onSubmit={submit}>
    <fieldset disabled={busy || save.isPending} className="grid min-w-0 gap-2">
      <legend className="text-caption">{t($ => $.acceptance.record_form)}</legend>
      <label className="grid gap-1">{t($ => $.acceptance.status_label)}
        <select className={selectClass} value={values.status} onChange={event => {
          const status = event.target.value === "failed" ? "failed" : "completed";
          setValues(value => ({ ...value, status }));
        }}>
          <option value="completed">{t($ => $.acceptance.status.completed)}</option>
          <option value="failed">{t($ => $.acceptance.status.failed)}</option>
        </select>
      </label>
      <label className="grid gap-1">{t($ => $.training.fields.evaluationProtocol)}
        <Textarea required maxLength={8000} value={values.protocol} onChange={event => setValues(value => ({ ...value, protocol: event.target.value }))} />
      </label>
      {([
        ["codeSHA256", t($ => $.plan.evaluation_code), 64],
        ["environmentSHA256", t($ => $.plan.environment), 64],
        ["device", t($ => $.acceptance.device), 2000],
        ["reference", t($ => $.acceptance.reference), 2000],
      ] as const).map(([key, label, length]) => <label className="grid gap-1" key={key}>{label}
        <Input required maxLength={length} pattern={length === 64 ? "[a-f0-9]{64}" : undefined}
          value={values[key]} onChange={event => setValues(value => ({ ...value, [key]: event.target.value }))} />
      </label>)}
      <label className="grid gap-1">{t($ => $.acceptance.limitations)}
        <Textarea required maxLength={4000} value={values.limitations}
          onChange={event => setValues(value => ({ ...value, limitations: event.target.value }))} />
      </label>
      {values.status === "completed" && <label className="grid gap-1">{t($ => $.acceptance.metrics)}
        <Textarea required maxLength={8000} aria-describedby={instructionsId} value={metrics} onChange={event => setMetrics(event.target.value)} />
        <span id={instructionsId} className="text-caption text-muted-foreground">{t($ => $.acceptance.metric_help)}</span>
      </label>}
      {samples.map((sample, index) => <fieldset className="grid min-w-0 gap-2 rounded-md border p-2" key={index}>
        <legend>{t($ => $.acceptance.example)}</legend>
        <label className="grid gap-1">{t($ => $.acceptance.path)}
          <Input required value={sample.path} onChange={event => setSamples(items => items.map((item, i) => i === index ? { ...item, path: event.target.value } : item))} />
        </label>
        <label className="grid gap-1">{t($ => $.acceptance.analysis)}
          <Textarea required maxLength={2000} value={sample.analysis} onChange={event => setSamples(items => items.map((item, i) => i === index ? { ...item, analysis: event.target.value } : item))} />
        </label>
        <Button size="sm" type="button" variant="outline" className="w-fit"
          onClick={() => setSamples(items => items.filter((_, i) => i !== index))}>{t($ => $.acceptance.remove_example)}</Button>
      </fieldset>)}
      <div className="flex flex-wrap gap-2">
        <Button type="button" size="sm" variant="outline" disabled={samples.length >= 30}
          onClick={() => setSamples(items => [...items, { path: "", analysis: "" }])}>{t($ => $.acceptance.add_example)}</Button>
        <Button type="submit" size="sm" aria-busy={save.isPending}>{t($ => $.acceptance.save)}</Button>
      </div>
    </fieldset>
    {invalid && <p role="alert">{t($ => $.acceptance.metric_help)}</p>}
    {save.isError && <p role="alert">{t($ => $.acceptance.error)}</p>}
  </form>;
}
