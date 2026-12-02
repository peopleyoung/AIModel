"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { assetListOptions, assetVersionsOptions } from "@multica/core/assets";
import { trainingDatasetOptions, trainingDatasetHistoryOptions, trainingDatasetReviewsOptions, trainingProcessKeys, type PreannotationReview, type TrainingProcess, type TrainingDataset, type TrainingDatasetInput, type TrainingDatasetReview, type TrainingDatasetRevision, type StageReviewDecision } from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useLocale, useT } from "../i18n";
import { TrainingPreannotation } from "./training-preannotation";
import { useOperationToken } from "./use-operation-token";

type Reference = TrainingDatasetInput["dataset"];
type Inventory = TrainingDataset["inputs"][number];

export function TrainingDatasetPanel({ wsId, processId, process }: { wsId: string; processId: string; process?: TrainingProcess }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const query = useQuery(trainingDatasetOptions(wsId, processId));
  const [editing, setEditing] = useState(false);
  const [synced, setSynced] = useState<PreannotationReview>();
  const token = useOperationToken();
  const refresh = () => { void client.invalidateQueries({ queryKey: trainingProcessKeys.all(wsId) }); };
  const request = useMutation({ mutationFn: async () => {
    if (!query.data?.current) throw new Error("Missing G2 evidence");
    const body = { expectedRevision: query.data.current.revision, contentDigest: query.data.current.contentDigest };
    const result = await api.requestTrainingDatasetReview(wsId, processId, { ...body, clientToken: token(body) });
    if (!result) throw new Error("Invalid G2 review"); return result;
  }, onSuccess: refresh });
  if (query.isPending) return <p role="status">{t($ => $.loading)}</p>;
  if (query.isError) return <section role="alert"><p>{t($ => $.dataset.error)}</p><Button type="button" size="sm" variant="outline" onClick={() => { void query.refetch(); }}>{t($ => $.retry)}</Button></section>;
  const data = query.data;
  const busy = query.isFetching || request.isPending;
  return <section aria-label={t($ => $.dataset.title)} className="grid min-w-0 gap-3 rounded-md border p-3">
    <h4 className="text-heading-sm">{t($ => $.dataset.title)} · {t($ => $.dataset.states[data.state])}</h4>
    <Button type="button" size="sm" variant="outline" className="justify-self-start" disabled={busy} onClick={refresh}>{t($ => $.dataset.refresh)}</Button>
    {data.blockedReason && <p role="status">{datasetIssueLabel(data.blockedReason, t)}</p>}
    <ul className="grid min-w-0 gap-1">{data.checks.map((issue, index) => <li key={`${issue.code}:${issue.role}:${issue.path}:${index}`} className="break-words text-caption">{datasetIssueLabel(issue.code, t)} · {roleLabel(issue.role, t)} {issue.path}</li>)}</ul>
    {process && <TrainingPreannotation process={process} onSync={review => { setSynced(review); setEditing(true); }} />}
    {data.current && <DatasetEvidence evidence={data.current} inputs={data.inputs} />}
    {data.canEdit && <div className="flex flex-wrap gap-2"><Button type="button" size="sm" variant="outline" disabled={busy} onClick={() => setEditing(value => !value)}>{t($ => $.dataset.edit)}</Button><Button type="button" size="sm" disabled={busy || !data.canRequest} aria-busy={request.isPending} onClick={() => request.mutate()}>{t($ => $.dataset.request)}</Button></div>}
    {editing && data.canEdit && <DatasetForm key={`${data.current?.revision ?? 0}:${synced?.snapshotDigest ?? ""}`} wsId={wsId} processId={processId} initial={data} synced={synced} disabled={busy} onSaved={() => { setEditing(false); setSynced(undefined); refresh(); }} onCancel={() => setEditing(false)} />}
    {request.isError && <p role="alert">{t($ => $.dataset.error)}</p>}
    {data.reviews.map(review => <DatasetReview key={`${review.id}:${review.events.at(-1)?.sequence}`} wsId={wsId} processId={processId} data={data} review={review} disabled={busy} onSaved={refresh} />)}
    <DatasetOlderReviews wsId={wsId} processId={processId} data={data} disabled={busy} onSaved={refresh} />
    <DatasetHistory wsId={wsId} processId={processId} />
  </section>;
}

function DatasetForm({ wsId, processId, initial, synced, disabled, onSaved, onCancel }: { wsId: string; processId: string; initial: TrainingDataset; synced?: PreannotationReview; disabled: boolean; onSaved: () => void; onCancel: () => void }) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const current = initial.current;
  const [dataset, setDataset] = useState<Reference | undefined>(current?.input.dataset);
  const [baseModel, setBaseModel] = useState(current?.input.baseModel);
  const [evaluation, setEvaluation] = useState(current?.input.evaluation);
  const review = synced ?? current?.input.delivery.preannotation;
  const [revision, setRevision] = useState(review?.sourceRevision ?? current?.input.delivery.revision ?? "");
  const [evidence, setEvidence] = useState(current?.input.delivery.evidence ?? "");
  const [latestConfirmed, setLatestConfirmed] = useState(false);
  const [pendingChanges, setPendingChanges] = useState(current?.input.delivery.pendingChanges ?? false);
  const [reason, setReason] = useState("");
  const save = useMutation({ mutationFn: async () => {
    if (!dataset) throw new Error("Missing fixed dataset");
    const body = { dataset, baseModel, evaluation, delivery: { revision, evidence, latestConfirmed, pendingChanges, ...(review ? { preannotation: review } : {}) }, expectedRevision: current?.revision ?? 0, reason };
    const result = await api.saveTrainingDataset(wsId, processId, { ...body, clientToken: token(body) });
    if (!result) throw new Error("Invalid G2 response"); return result;
  }, onSuccess: onSaved });
  return <form className="grid min-w-0 gap-3 rounded-md border p-3" onSubmit={event => { event.preventDefault(); if (dataset && reason.trim()) save.mutate(); }}>
    <fieldset className="grid min-w-0 gap-3" disabled={disabled || save.isPending}>
      {(["dataset", "base_model", "evaluation"] as const).map(role => <AssetReferencePicker key={role} wsId={wsId} role={role} initialAssetId={initial.inputs.find(item => item.role === role)?.assetId ?? ""} value={role === "dataset" ? dataset : role === "base_model" ? baseModel : evaluation} onChange={value => { (role === "dataset" ? setDataset : role === "base_model" ? setBaseModel : setEvaluation)(value); setLatestConfirmed(false); }} />)}
      <p className="text-caption text-muted-foreground">{t($ => $.dataset.manifest_help)}</p>
      {review && <div role="status" className="grid gap-1">
        <p>{t($ => $.preannotation.synced, { count: review.sampleCount, unmarked: review.unmarkedCount })}</p>
        <p className="break-all text-caption">{review.snapshotDigest}</p>
      </div>}
      <label className="grid gap-1">{t($ => $.dataset.delivery_revision)}<Input readOnly={!!review} maxLength={500} value={revision} onChange={event => { setRevision(event.target.value); setLatestConfirmed(false); }} /></label>
      <label className="grid gap-1">{t($ => $.dataset.delivery_evidence)}<textarea rows={3} maxLength={8000} value={evidence} className="min-w-0 rounded-md border bg-background p-2" onChange={event => { setEvidence(event.target.value); setLatestConfirmed(false); }} /></label>
      <label className="flex items-start gap-2"><input type="checkbox" checked={pendingChanges} onChange={event => { setPendingChanges(event.target.checked); setLatestConfirmed(false); }} /><span>{t($ => $.dataset.pending_changes)}</span></label>
      <label className="flex items-start gap-2"><input type="checkbox" checked={latestConfirmed} onChange={event => setLatestConfirmed(event.target.checked)} /><span>{t($ => $.dataset.latest_confirm)}</span></label>
      <label className="grid gap-1">{t($ => $.training.reason)}<Input required maxLength={4000} value={reason} onChange={event => setReason(event.target.value)} /></label>
      <div className="flex flex-wrap gap-2"><Button type="submit" size="sm" disabled={!dataset || !reason.trim()} aria-busy={save.isPending}>{t($ => $.dataset.save)}</Button><Button type="button" size="sm" variant="outline" onClick={onCancel}>{t($ => $.cancel)}</Button></div>
    </fieldset>
    {save.isError && <p role="alert">{t($ => $.dataset.error)}</p>}
  </form>;
}

function AssetReferencePicker({ wsId, role, initialAssetId, value, onChange }: { wsId: string; role: "dataset" | "base_model" | "evaluation"; initialAssetId: string; value: Reference | undefined; onChange: (value: Reference | undefined) => void }) {
  const { t } = useT("ontology");
  const [assetId, setAssetId] = useState(initialAssetId);
  const [cursors, setCursors] = useState([""]);
  const [versionCursors, setVersionCursors] = useState([""]);
  const [search, setSearch] = useState("");
  const assets = useQuery(assetListOptions(wsId, { kind: role === "base_model" ? "model" : "dataset", search }, cursors.at(-1)));
  const versions = useQuery(assetVersionsOptions(wsId, assetId, versionCursors.at(-1)));
  return <fieldset className="grid min-w-0 gap-2 rounded-md border p-2"><legend>{roleLabel(role, t)}</legend>
    <label className="grid gap-1">{t($ => $.dataset.search)}<Input value={search} onChange={event => { setSearch(event.target.value); setCursors([""]); }} /></label>
    <label className="grid gap-1">{t($ => $.dataset.asset)}<select className="min-w-0 rounded-md border bg-background p-2" value={assetId} disabled={assets.isPending || assets.isError} onChange={event => { setAssetId(event.target.value); setVersionCursors([""]); onChange(undefined); }}><option value="">—</option>{assetId && !assets.data?.items.some(item => item.asset.id === assetId) && <option value={assetId}>{assetId}</option>}{assets.data?.items.map(item => <option key={item.asset.id} value={item.asset.id}>{item.asset.name}</option>)}</select></label>
    <PageButtons cursors={cursors} next={assets.data?.nextCursor} disabled={assets.isFetching} onChange={setCursors} />
    {assetId && <><label className="grid gap-1">{t($ => $.dataset.version)}<select className="min-w-0 rounded-md border bg-background p-2" disabled={versions.isPending || versions.isError} value={value?.versionId ?? ""} onChange={event => { const version = versions.data?.items.find(item => item.id === event.target.value); onChange(version ? { versionId: version.id, manifestDigest: version.manifestDigest ?? "" } : undefined); }}><option value="">—</option>{value && !versions.data?.items.some(item => item.id === value.versionId) && <option value={value.versionId}>{value.versionId}</option>}{versions.data?.items.map(version => <option key={version.id} value={version.id}>{version.label} · {version.id}</option>)}</select></label><PageButtons cursors={versionCursors} next={versions.data?.nextCursor} disabled={versions.isFetching} onChange={setVersionCursors} /></>}
    {value && <p className="break-all text-caption">{value.versionId} · {value.manifestDigest || t($ => $.unknown)}</p>}
    {(assets.isError || versions.isError) && <p role="alert">{t($ => $.dataset.error)}</p>}
  </fieldset>;
}

function PageButtons({ cursors, next, disabled, onChange }: { cursors: string[]; next?: string; disabled: boolean; onChange: (value: string[]) => void }) {
  const { t } = useT("ontology");
  if (cursors.length === 1 && !next) return null;
  return <div className="flex gap-2"><Button type="button" size="sm" variant="outline" disabled={disabled || cursors.length === 1} onClick={() => onChange(cursors.slice(0, -1))}>{t($ => $.previous_page)}</Button><Button type="button" size="sm" variant="outline" disabled={disabled || !next} onClick={() => { if (next) onChange([...cursors, next]); }}>{t($ => $.next_page)}</Button></div>;
}

function DatasetEvidence({ evidence, inputs = evidence.inputs }: { evidence: TrainingDatasetRevision; inputs?: Inventory[] }) {
  const { t } = useT("ontology");
  const locale = useLocale();
  return <div className="grid min-w-0 gap-2 text-caption">
    <p className="break-all">{t($ => $.dataset.digest)}: {evidence.contentDigest}</p>
    <p className="break-all">{t($ => $.dataset.delivery_revision)}: {evidence.input.delivery.revision} · {evidence.deliveredBy} · {new Date(evidence.deliveredAt).toLocaleString(locale)}</p>
    <p className="whitespace-pre-wrap break-words">{evidence.input.delivery.evidence}</p>
    {inputs.map(item => <details key={item.role} className="min-w-0"><summary className="cursor-pointer break-all">{roleLabel(item.role, t)} · {item.versionId}</summary>
      <dl className="grid min-w-0 gap-1"><div><dt>{t($ => $.dataset.manifest)}</dt><dd className="break-all">{item.manifestDigest || t($ => $.unknown)}</dd></div><div><dt>{t($ => $.dataset.publication)}</dt><dd>{evidenceStatusLabel(item.publicationStatus, t)}</dd></div><div><dt>{t($ => $.dataset.verification)}</dt><dd>{evidenceStatusLabel(item.verificationStatus, t)}</dd></div><div><dt>{t($ => $.dataset.catalog_review)}</dt><dd>{evidenceStatusLabel(item.reviewStatus, t)}</dd></div><div><dt>{t($ => $.dataset.import_receipt)}</dt><dd>{t($ => $.dataset.not_supplied)}</dd></div><div><dt>{t($ => $.dataset.authorization)}</dt><dd>{item.trainingAuthorized ? t($ => $.dataset.authorized) : t($ => $.dataset.not_authorized)}</dd></div><div><dt>{t($ => $.dataset.labels)}</dt><dd className="break-words">{item.metadata.classes.join(", ")}</dd></div></dl>
      {item.lineage.length > 0 && <p className="break-all">{t($ => $.dataset.lineage)}: {item.lineage.map(relation => `${relation.kind} · ${relation.sourceVersionId}`).join("; ")}</p>}
      <ul className="mt-2 grid max-h-64 min-w-0 gap-1 overflow-auto">{item.files.map(file => <li key={file.id} className="break-all">{file.relativePath} · {file.role} · {t($ => $.dataset.file_bytes, { value: file.sizeBytes ?? "?" })} · {file.sha256}</li>)}</ul>
      {item.reviewManifest && <ul className="mt-2 grid max-h-64 min-w-0 gap-1 overflow-auto">{item.reviewManifest.samples.map((sample, index) => <li key={`${sample.path}:${index}`} className="break-words">{sample.path} · {sample.split} · {sampleStateLabel(sample.state, t)} · {sample.annotations?.map(annotation => `${annotation.class} ${annotation.box?.join(", ") ?? annotation.polygon?.map(point => point.join(",")).join("; ") ?? ""}`).join("; ")}</li>)}</ul>}
    </details>)}
  </div>;
}

function DatasetReview({ wsId, processId, data, review, disabled, onSaved }: { wsId: string; processId: string; data: TrainingDataset; review: TrainingDatasetReview; disabled: boolean; onSaved: () => void }) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const token = useOperationToken();
  const [reason, setReason] = useState("");
  const [confirmedBasis, setConfirmedBasis] = useState("");
  const basis = JSON.stringify([data.current?.contentDigest, data.state, data.checks, review.id, review.events.at(-1)?.sequence, reason]);
  const confirmed = confirmedBasis === basis;
  const decision = useMutation({ mutationFn: async (action: StageReviewDecision["action"]) => {
    const body = { action, contentDigest: review.contentDigest, expectedEvent: review.events.at(-1)?.sequence ?? 0, reason, confirmed };
    const result = await api.decideTrainingDatasetReview(wsId, processId, review.id, { ...body, clientToken: token(body) });
    if (!result) throw new Error("Invalid G2 decision"); return result;
  }, onSuccess: onSaved });
  const canAct = review.canDecide && data.state !== "unknown" && !data.blockedReason && data.checks.length === 0 && review.contentDigest === data.current?.contentDigest;
  return <section aria-label={`${t($ => $.dataset.review_heading)} · ${t($ => $.revision)} ${review.evidence.revision}`} className="grid min-w-0 gap-2 rounded-md border p-3 text-caption">
    <h5 className="font-medium">{t($ => $.dataset.review_heading)} · {t($ => $.publication.states[review.state])}</h5>
    <p>{t($ => $.training.expires)}: {new Date(review.expiresAt).toLocaleString(locale)}</p>
    {review.waitingForReviewer && <p>{t($ => $.publication.no_reviewers)}</p>}
    <details><summary className="cursor-pointer">{t($ => $.training.review_evidence)}</summary><DatasetEvidence evidence={review.evidence} /></details>
    <ol className="grid min-w-0 gap-1">{review.events.map(event => <li key={event.sequence} className="break-words">{t($ => $.publication.states[event.state])} · {event.actorId} · {new Date(event.createdAt).toLocaleString(locale)} · {event.reason}</li>)}</ol>
    {canAct && <><label className="grid gap-1">{t($ => $.dataset.decision_reason)}<Input maxLength={4000} value={reason} disabled={disabled || decision.isPending} onChange={event => { setReason(event.target.value); setConfirmedBasis(""); }} /></label><p>{t($ => $.dataset.approval_impact)}</p><DatasetEvidence evidence={review.evidence} /><label className="flex items-start gap-2"><input type="checkbox" checked={confirmed} disabled={disabled || decision.isPending || !reason.trim()} onChange={event => setConfirmedBasis(event.target.checked ? basis : "")} /><span>{t($ => $.dataset.confirm)}</span></label><div className="flex flex-wrap gap-2">{(review.state === "approved" ? ["revoke"] as const : ["approve", "return", "reject"] as const).map(action => <Button key={action} type="button" size="sm" variant={action === "approve" ? "default" : action === "revoke" ? "destructive" : "outline"} disabled={disabled || decision.isPending || !reason.trim() || !confirmed} aria-busy={decision.isPending && decision.variables === action} onClick={() => decision.mutate(action)}>{action === "approve" ? t($ => $.dataset.approve) : t($ => $.publication.actions[action])}</Button>)}</div></>}
    {decision.isError && <p role="alert">{t($ => $.dataset.error)}</p>}
  </section>;
}

function DatasetOlderReviews({ wsId, processId, data, disabled, onSaved }: { wsId: string; processId: string; data: TrainingDataset; disabled: boolean; onSaved: () => void }) {
  const { t } = useT("ontology");
  const [cursors, setCursors] = useState<string[]>([]);
  const last = data.reviews.at(-1);
  const firstCursor = last ? `${last.createdAt}|${last.id}` : "";
  const query = useQuery(trainingDatasetReviewsOptions(wsId, processId, cursors.at(-1) ?? ""));
  if (data.reviews.length < 26 && cursors.length === 0) return null;
  return <details className="min-w-0"><summary className="cursor-pointer">{t($ => $.dataset.older_reviews)}</summary>
    {query.isError && <p role="alert">{t($ => $.dataset.error)}</p>}
    {query.data?.items.map(review => <DatasetReview key={`${review.id}:${review.events.at(-1)?.sequence}`} wsId={wsId} processId={processId} data={data} review={review} disabled={disabled || query.isFetching || query.isError} onSaved={onSaved} />)}
    <div className="flex gap-2"><Button type="button" size="sm" variant="outline" disabled={query.isFetching || cursors.length < 2} onClick={() => setCursors(value => value.slice(0, -1))}>{t($ => $.previous_page)}</Button><Button type="button" size="sm" variant="outline" disabled={query.isFetching || (cursors.length > 0 && !query.data?.nextBefore)} onClick={() => { const next = cursors.length === 0 ? firstCursor : query.data?.nextBefore; if (next) setCursors(value => [...value, next]); }}>{t($ => $.next_page)}</Button></div>
  </details>;
}

function DatasetHistory({ wsId, processId }: { wsId: string; processId: string }) {
  const { t } = useT("ontology");
  const [cursors, setCursors] = useState([2147483647]);
  const history = useQuery(trainingDatasetHistoryOptions(wsId, processId, cursors.at(-1)));
  return <details className="min-w-0"><summary className="cursor-pointer">{t($ => $.dataset.history)}</summary>{history.isError && <p role="alert">{t($ => $.dataset.error)}</p>}{history.data?.items.map(item => <details key={item.revision} className="my-2 min-w-0 rounded-md border p-2"><summary className="cursor-pointer">{t($ => $.revision)} {item.revision} · {item.input.reason}</summary><DatasetEvidence evidence={item} /></details>)}{(cursors.length > 1 || !!history.data?.nextBefore) && <div className="flex gap-2"><Button type="button" size="sm" variant="outline" disabled={cursors.length === 1} onClick={() => setCursors(value => value.slice(0, -1))}>{t($ => $.previous_page)}</Button><Button type="button" size="sm" variant="outline" disabled={!history.data?.nextBefore} onClick={() => { if (history.data?.nextBefore) setCursors(value => [...value, history.data.nextBefore]); }}>{t($ => $.next_page)}</Button></div>}</details>;
}

type Translator = ReturnType<typeof useT<"ontology">>["t"];
function roleLabel(role: string, t: Translator) { switch (role) { case "dataset": return t($ => $.dataset.roles.dataset); case "base_model": return t($ => $.dataset.roles.base_model); case "evaluation": return t($ => $.dataset.roles.evaluation); default: return t($ => $.unknown); } }
function evidenceStatusLabel(state: string, t: Translator) { switch (state) { case "published": return t($ => $.dataset.evidence_states.published); case "draft": return t($ => $.dataset.evidence_states.draft); case "verified": return t($ => $.dataset.evidence_states.verified); case "pending": return t($ => $.dataset.evidence_states.pending); case "reviewed": return t($ => $.dataset.evidence_states.reviewed); default: return t($ => $.unknown); } }
function sampleStateLabel(state: string, t: Translator) { switch (state) { case "negative": return t($ => $.dataset.sample_states.negative); case "reviewed": return t($ => $.dataset.sample_states.reviewed); default: return t($ => $.dataset.sample_states.unprocessed); } }
function datasetIssueLabel(code: string, t: Translator) { const known = (["dataset_required", "g1_required", "objective_changed", "data_checks_failed", "input_not_fixed", "unread_file", "invalid_review_manifest", "review_manifest_required", "too_many_files", "too_many_samples", "label_mapping", "coverage", "split", "leakage", "unprocessed_sample", "annotation_state", "geometry", "unsupported_task", "latest_review_required", "feedback_review_required", "feedback_in_fixed_test"] as const).find(value => value === code); return known ? t($ => $.dataset.checks[known]) : t($ => $.unknown); }
