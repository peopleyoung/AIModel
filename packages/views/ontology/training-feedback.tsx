"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  trainingFeedbackKinds, trainingFeedbackOptions, trainingIterationAreas, trainingProcessKeys,
  type TrainingDeployment, type TrainingFeedback, type TrainingFeedbackInput, type TrainingIterationArea,
} from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useLocale, useT } from "../i18n";
import { useOperationToken } from "./use-operation-token";

export function TrainingFeedbackPanel({ item, disabled }: { item: TrainingDeployment; disabled: boolean }) {
  const { t } = useT("ontology");
  const [open, setOpen] = useState(false);
  const [record, setRecord] = useState(false);
  const client = useQueryClient();
  const { workspaceId, processId } = item.plan;
  const query = useQuery({ ...trainingFeedbackOptions(workspaceId, processId, item.id), enabled: open });
  const refresh = () => client.invalidateQueries({ queryKey: trainingProcessKeys.all(workspaceId) });
  const data = query.data;
  const busy = disabled || query.isFetching || query.isError;
  return <section className="grid min-w-0 gap-2" aria-label={t($ => $.feedback.title)}>
    <Button type="button" size="sm" variant="outline" className="w-fit" aria-expanded={open}
      onClick={() => setOpen(value => !value)}>{t($ => $.feedback.title)}</Button>
    {open && <>
      {query.isPending && <p role="status">{t($ => $.loading)}</p>}
      {query.isError && <div role="alert">
        <p>{t($ => $.feedback.error)}</p>
        <Button type="button" size="sm" variant="outline" onClick={() => { void query.refetch(); }}>{t($ => $.retry)}</Button>
      </div>}
      {data?.canRecord && <>
        <Button type="button" size="sm" variant="outline" className="w-fit" aria-expanded={record} disabled={busy}
          onClick={() => setRecord(value => !value)}>{t($ => $.feedback.record)}</Button>
        {record && <FeedbackForm item={item} action="record" disabled={busy} saved={async () => { setRecord(false); await refresh(); }} />}
      </>}
      {data?.items.filter(feedback => feedback.basis.modelVersionId === item.plan.modelVersionId &&
        feedback.basis.externalId === item.externalId && feedback.basis.releaseId === item.plan.id
      ).map(feedback => <FeedbackRecord key={`${feedback.id}:${feedback.revision}`} item={item} feedback={feedback} busy={busy}
        canPropose={data.canPropose} refresh={refresh} />)}
    </>}
  </section>;
}

function FeedbackRecord({ item, feedback, busy, canPropose, refresh }: {
  item: TrainingDeployment; feedback: TrainingFeedback; busy: boolean; canPropose: boolean; refresh: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const [edit, setEdit] = useState(false);
  const [iterate, setIterate] = useState(false);
  const [history, setHistory] = useState(false);
  const options = trainingFeedbackOptions(item.plan.workspaceId, item.plan.processId, item.id, feedback.id);
  const revisions = useQuery({ ...options, enabled: history });
  return <article className="grid min-w-0 gap-2 rounded-md border p-2">
    <p role="status">{t($ => $.feedback.kinds[feedback.kind])} · {t($ => $.feedback.states[feedback.state])} · {t($ => $.feedback.scopes[feedback.scope])}</p>
    <p className="break-words">{feedback.summary}</p>
    <p className="break-all text-caption">{feedback.id} · {feedback.actorId} · {new Date(feedback.observedAt).toLocaleString(locale)}</p>
    {feedback.material && <p className="break-all text-caption">{t($ => $.feedback.material)} · {feedback.material.id} · {feedback.material.revision}</p>}
    {feedback.signalId && <p className="break-all text-caption">{t($ => $.feedback.signal)} · {feedback.signalId}</p>}
    {feedback.candidate && <p className="break-all text-caption">{t($ => $.feedback.candidate)} · {feedback.candidate.versionId} · {feedback.candidate.manifestDigest}</p>}
    {feedback.correction && <p className="break-words">{t($ => $.feedback.correct)} · {feedback.correction}</p>}
    {feedback.review && <p className="break-words">{t($ => $.feedback.review)} · {feedback.review}</p>}
    <details>
      <summary className="cursor-pointer">{t($ => $.publication.audit)}</summary>
      <dl className="grid gap-1 text-caption">
        <div><dt>{t($ => $.release.labels.g4)}</dt><dd className="break-all">{feedback.basis.acceptanceId} · {feedback.basis.acceptanceDigest}</dd></div>
        <div><dt>{t($ => $.release.title)}</dt><dd className="break-all">{feedback.basis.releaseId} · {feedback.basis.g5ReviewId}</dd></div>
        <div><dt>{t($ => $.feedback.training_data)}</dt><dd className="break-all">{feedback.basis.runId} · {feedback.basis.datasetDigest}</dd></div>
        <div><dt>{t($ => $.release.labels.ontology)}</dt><dd className="break-all">{feedback.basis.ontologyVersion} · {feedback.basis.ontologyDigest}</dd></div>
        <div><dt>{t($ => $.feedback.objective)}</dt><dd className="break-all">{feedback.basis.objectiveDigest}</dd></div>
      </dl>
    </details>
    <div className="flex flex-wrap gap-2">
      {(feedback.canCorrect || feedback.canReview) && <Button type="button" size="sm" variant="outline" aria-expanded={edit}
        disabled={busy} onClick={() => setEdit(value => !value)}>{feedback.canReview ? t($ => $.feedback.review) : t($ => $.feedback.correct)}</Button>}
      {canPropose && feedback.state === "reviewed" && feedback.scope === "workspace" && <Button type="button" size="sm" variant="outline"
        aria-expanded={iterate} disabled={busy} onClick={() => setIterate(value => !value)}>{t($ => $.feedback.propose)}</Button>}
      <Button type="button" size="sm" variant="outline" aria-expanded={history} onClick={() => setHistory(value => !value)}>{t($ => $.feedback.history)}</Button>
    </div>
    {edit && (feedback.canCorrect || feedback.canReview) && <FeedbackForm item={item} feedback={feedback}
      action={feedback.canReview ? "review" : "correct"} disabled={busy} saved={async () => { setEdit(false); await refresh(); }} />}
    {iterate && canPropose && <FeedbackIterationForm item={item} feedback={feedback} busy={busy} saved={async () => { setIterate(false); await refresh(); }} />}
    {history && <>
      {revisions.isPending && <p role="status">{t($ => $.loading)}</p>}
      {revisions.isError && <p role="alert">{t($ => $.feedback.error)}</p>}
      {revisions.data && <ul className="grid gap-1 text-caption">{revisions.data.items.map(entry => <li key={entry.operationId}>
        <p>{entry.revision} · {t($ => $.feedback.states[entry.state])} · {new Date(entry.createdAt).toLocaleString(locale)}</p>
        <p className="break-all">{entry.actorId} · {entry.digest}</p>
        <p className="break-words">{entry.review || entry.correction || entry.summary}</p>
      </li>)}</ul>}
    </>}
  </article>;
}

function FeedbackForm({ item, feedback, action, disabled, saved }: {
  item: TrainingDeployment; feedback?: TrainingFeedback; action: TrainingFeedbackInput["action"]; disabled: boolean; saved: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const [kind, setKind] = useState<typeof trainingFeedbackKinds[number]>("opinion");
  const [summary, setSummary] = useState("");
  const [materialId, setMaterialId] = useState("");
  const [materialRevision, setMaterialRevision] = useState("1");
  const [signal, setSignal] = useState("");
  const [version, setVersion] = useState("");
  const [manifest, setManifest] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const needsCandidate = action === "correct" && feedback?.kind === "sample" && feedback.scope === "workspace";
  const recordSample = action === "record" && kind === "sample";
  const recordSignal = action === "record" && (kind === "signal" || kind === "verified_fact");
  const valid = !!summary.trim() && (!recordSample || !!materialId.trim() && Number(materialRevision) > 0) &&
    (!recordSignal || !!signal.trim()) && (!needsCandidate || !!version.trim() && /^[0-9a-f]{64}$/.test(manifest.trim())) &&
    (action !== "review" || confirmed);
  const update = useMutation({
    mutationFn: () => {
      const details = { summary: summary.trim() };
      let input: TrainingFeedbackInput;
      if (action === "record") {
        const data = { ...details, action, kind, material: recordSample ? { id: materialId.trim(), revision: Number(materialRevision) } : undefined,
          signalId: recordSignal ? signal.trim() : undefined };
        input = { ...data, clientToken: token(data) };
      } else {
        if (!feedback) throw new Error("Missing feedback revision");
        const data = { ...details, action, expectedRevision: feedback.revision, expectedDigest: feedback.digest, confirmed,
          candidate: needsCandidate ? { versionId: version.trim(), manifestDigest: manifest.trim() } : undefined };
        input = { ...data, clientToken: token(data) };
      }
      return api.writeTrainingFeedback(item.plan.workspaceId, item.plan.processId, item.id, feedback?.id ?? "", input);
    },
    onSuccess: saved,
  });
  const busy = disabled || update.isPending;
  return <form className="grid min-w-0 gap-2" onSubmit={event => { event.preventDefault(); if (valid && !busy) update.mutate(); }}>
    {action === "record" && <label className="grid gap-1">{t($ => $.feedback.kind)}
      <select className="rounded-md border bg-background p-2" value={kind} disabled={busy}
        onChange={event => { const kind = trainingFeedbackKinds.find(value => value === event.target.value); if (kind) setKind(kind); }}>
        {trainingFeedbackKinds.map(value => <option key={value} value={value}>{t($ => $.feedback.kinds[value])}</option>)}
      </select>
    </label>}
    <label className="grid gap-1">{t($ => $.feedback[action === "record" ? "summary" : action])}
      <Textarea required maxLength={4000} disabled={busy} value={summary}
        onChange={event => { setSummary(event.target.value); setConfirmed(false); }} />
    </label>
    {action === "record" && <p className="text-caption">{t($ => $.feedback.private_help)}</p>}
    {recordSample && <>
      <label className="grid gap-1">{t($ => $.feedback.material)}
        <Input required value={materialId} disabled={busy} onChange={event => setMaterialId(event.target.value)} />
      </label>
      <label className="grid gap-1">{t($ => $.feedback.material_revision)}
        <Input type="number" min={1} required value={materialRevision} disabled={busy} onChange={event => setMaterialRevision(event.target.value)} />
      </label>
    </>}
    {recordSignal && <label className="grid gap-1">{t($ => $.feedback.signal)}
      <Input required value={signal} disabled={busy} onChange={event => setSignal(event.target.value)} />
    </label>}
    {needsCandidate && <>
      <p className="text-caption">{t($ => $.feedback.candidate_help)}</p>
      <label className="grid gap-1">{t($ => $.feedback.candidate)}<Input required disabled={busy} value={version} onChange={event => setVersion(event.target.value)} /></label>
      <label className="grid gap-1">{t($ => $.feedback.manifest)}<Input required disabled={busy} value={manifest} onChange={event => setManifest(event.target.value)} /></label>
    </>}
    {action === "review" && <label className="flex items-start gap-2">
      <input type="checkbox" checked={confirmed} disabled={busy} onChange={event => setConfirmed(event.target.checked)} />
      {t($ => $.feedback.confirm)}
    </label>}
    <Button type="submit" size="sm" className="w-fit" disabled={busy || !valid} aria-busy={update.isPending}>{t($ => $.feedback.save)}</Button>
    {update.isError && <p role="alert">{t($ => $.feedback.error)}</p>}
  </form>;
}

function FeedbackIterationForm({ item, feedback, busy, saved }: {
  item: TrainingDeployment; feedback: TrainingFeedback; busy: boolean; saved: () => Promise<void>;
}) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const [name, setName] = useState("");
  const [rationale, setRationale] = useState("");
  const [areas, setAreas] = useState<TrainingIterationArea[]>(feedback.candidate ? ["data"] : []);
  const create = useMutation({
    mutationFn: () => {
      const input = { name: name.trim(), rationale: rationale.trim(), areas, expectedDigest: feedback.digest };
      return api.proposeTrainingFeedbackIteration(item.plan.workspaceId, item.plan.processId, item.id, feedback.id, { ...input, clientToken: token(input) });
    },
    onSuccess: saved,
  });
  const valid = !!name.trim() && !!rationale.trim() && areas.length > 0;
  return <form className="grid min-w-0 gap-2" onSubmit={event => { event.preventDefault(); if (valid && !busy && !create.isPending) create.mutate(); }}>
    <label className="grid gap-1">{t($ => $.training.name)}<Input required maxLength={160} value={name} onChange={event => setName(event.target.value)} /></label>
    <label className="grid gap-1">{t($ => $.iteration.rationale)}<Textarea required maxLength={4000} value={rationale} onChange={event => setRationale(event.target.value)} /></label>
    <fieldset className="grid gap-1" disabled={busy || create.isPending}>
      <legend>{t($ => $.feedback.direction)}</legend>
      {trainingIterationAreas.filter(area => area !== "objective").map(area => <label className="flex gap-2" key={area}>
        <input type="checkbox" checked={areas.includes(area)} disabled={!!feedback.candidate && area === "data"}
          onChange={event => setAreas(previous => event.target.checked ? [...previous, area] : previous.filter(value => value !== area))} />
        {t($ => $.iteration.areas[area])}
      </label>)}
    </fieldset>
    <p className="text-caption">{t($ => $.feedback.iteration_help)}</p>
    <Button type="submit" size="sm" className="w-fit" aria-busy={create.isPending} disabled={busy || create.isPending || !valid}>{t($ => $.feedback.propose)}</Button>
    {create.isError && <p role="alert">{t($ => $.feedback.error)}</p>}
  </form>;
}
