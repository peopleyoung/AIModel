"use client";

import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { api, ApiError } from "@multica/core/api";
import { ontologyCandidateOptions, ontologyCandidateHistoryOptions, ontologySourceMaterialRevisionOptions, ontologyCandidateFiles, ontologyKeys, type OntologyCandidate, type OntologyCandidateIssue, type OntologyCandidateReview as CandidateReview, type OntologyCandidateRevisionInput } from "@multica/core/ontology";
import { createSafeId } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";

import { OntologyPublicationPanel } from "./ontology-publication-panel";

const fileKeys = { "m1-object-model.yaml": "objects", "m2-behavior-model.yaml": "behaviors", "m3-rule-model.yaml": "rules", "me-event-model.yaml": "events", "m4-scene-model.yaml": "scenes", "m6-flow-model.yaml": "flows", "io-model.yaml": "io", "cases.yaml": "cases", "manifest.json": "manifest" } as const;
const findingCodes = ["invalid_name", "duplicate_name", "invalid_schema", "invalid_reference", "missing_reference", "invalid_file", "missing_file", "object_required", "invalid_manifest", "authority_claim", "review_required", "review_stale", "reason_required", "evidence_missing", "invalid_evidence", "unknown_element", "unresolved_issue", "validation_limit"] as const;
const controls = ["source_access", "revision_match", "validation_gate"] as const;
function findingLabel(code: string, t: TFunction<"ontology">) { const key = findingCodes.find(key => key === code) ?? "unknown"; return t($ => $.candidate.findings[key]); }

export function OntologyCandidateReview({ wsId, extractionId }: { wsId: string; extractionId: string }) {
  return <CandidateReviewSession key={`${wsId}:${extractionId}`} wsId={wsId} extractionId={extractionId} />;
}

function CandidateReviewSession({ wsId, extractionId }: { wsId: string; extractionId: string }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const [revision, setRevision] = useState<number>();
  const [reloadVersion, setReloadVersion] = useState(0);
  const [hasDraft, setHasDraft] = useState(false);
  const [historyCursors, setHistoryCursors] = useState<number[]>([0]);
  const query = useQuery({ ...ontologyCandidateOptions(wsId, extractionId, revision), refetchOnWindowFocus: false, staleTime: Infinity });
  const history = useQuery(ontologyCandidateHistoryOptions(wsId, extractionId, historyCursors.at(-1)));
  const receive = (candidate: OntologyCandidate) => {
    setHasDraft(false);
    setRevision(undefined);
    client.setQueryData(ontologyKeys.candidate(wsId, extractionId), { candidate });
    void client.invalidateQueries({ queryKey: ["ontology", wsId, "candidate-history", extractionId] });
  };
  const start = useMutation({ mutationFn: async () => {
    const result = await api.createOntologyCandidate(wsId, extractionId);
    if (!result) throw new Error("Invalid candidate response");
    return result;
  }, onSuccess: receive });
  const reload = async () => { const result = await query.refetch(); if (!result.isError) { setHasDraft(false); setReloadVersion(v => v + 1); } };

  return <section aria-label={t($ => $.candidate.title)} className="grid min-w-0 gap-3 rounded-md border p-3">
    <h3 className="text-heading-sm">{t($ => $.candidate.title)}</h3>
    {query.isPending ? <p role="status">{t($ => $.loading)}</p> : query.isError || !query.data ? <p role="alert">{t($ => $.candidate.error)}</p> : query.data.candidate ? <CandidateEditor key={`${query.data.candidate.revision}:${revision ?? "latest"}:${reloadVersion}`} candidate={query.data.candidate} historical={revision !== undefined} hasDraft={hasDraft} onDirty={() => setHasDraft(true)} onSaved={receive} onReload={reload} /> : <Button className="justify-self-start" type="button" size="sm" disabled={start.isPending} aria-busy={start.isPending} onClick={() => start.mutate()}>{t($ => $.candidate.start)}</Button>}
    {start.isError && <p role="alert" className="text-caption text-destructive">{t($ => $.candidate.error)}</p>}
    {query.isError && <Button type="button" variant="outline" size="sm" className="justify-self-start" onClick={reload}>{t($ => $.candidate.reload)}</Button>}
    {query.data?.candidate && <OntologyPublicationPanel key={extractionId} wsId={wsId} extractionId={extractionId} candidate={query.data.candidate} disabled={hasDraft || revision !== undefined} />}
    {query.data?.candidate && <section aria-label={t($ => $.candidate.history)} className="grid min-w-0 gap-2 text-caption">
      <h4 className="font-medium">{t($ => $.candidate.history)}</h4>
      {hasDraft && <p className="text-muted-foreground">{t($ => $.candidate.history_draft)}</p>}
      <Button type="button" variant="outline" size="sm" className="justify-self-start" disabled={hasDraft || revision === undefined} onClick={() => { void client.invalidateQueries({ queryKey: ontologyKeys.candidate(wsId, extractionId), exact: true }); setRevision(undefined); }}>{t($ => $.candidate.latest)}</Button>
      {history.isError && <p role="alert">{t($ => $.candidate.error)}</p>}
      <ol className="grid min-w-0 gap-2">{history.data?.items.map(item => <li key={item.revision} className="min-w-0 break-words"><Button type="button" variant="ghost" size="sm" disabled={hasDraft} aria-current={revision === item.revision ? "true" : undefined} onClick={() => setRevision(item.revision)}>{t($ => $.candidate.revision)} {item.revision}</Button><span>{item.createdBy} · {item.createdAt}</span><p className="whitespace-pre-wrap">{item.reason}</p><p className="break-all text-muted-foreground">{item.digest}</p></li>)}</ol>
      <div className="flex gap-2"><Button type="button" variant="outline" size="sm" disabled={hasDraft || historyCursors.length === 1} onClick={() => setHistoryCursors(v => v.slice(0, -1))}>{t($ => $.candidate.newer)}</Button><Button type="button" variant="outline" size="sm" disabled={hasDraft || !history.data?.nextBefore} onClick={() => { if (history.data?.nextBefore) setHistoryCursors(v => [...v, history.data.nextBefore]); }}>{t($ => $.candidate.older)}</Button></div>
    </section>}
  </section>;
}

type EditorProps = { candidate: OntologyCandidate; historical: boolean; hasDraft: boolean; onDirty: () => void; onSaved: (candidate: OntologyCandidate) => void; onReload: () => void };
function CandidateEditor({ candidate, historical, hasDraft, onDirty, onSaved, onReload }: EditorProps) {
  const { t } = useT("ontology");
  const [selectedId, setSelectedId] = useState(candidate.elements[0]?.id ?? "");
  const [reviews, setReviews] = useState(candidate.reviews);
  const [issues, setIssues] = useState(candidate.issues);
  const [files, setFiles] = useState(() => ontologyCandidateFiles.map(name => ({ name, content: candidate.artifacts.find(file => file.name === name)?.content ?? "" })));
  const [reason, setReason] = useState("");
  const [sourceIndex, setSourceIndex] = useState<number>();
  const [sourceOpen, setSourceOpen] = useState(0);
  const submission = useRef<{ key: string; token: string } | null>(null);
  const save = useMutation({ mutationFn: async () => {
    const body = { expectedRevision: candidate.revision, reason, artifacts: files, reviews, issues };
    const key = JSON.stringify(body);
    if (submission.current?.key !== key) submission.current = { key, token: createSafeId() };
    const input: OntologyCandidateRevisionInput = { ...body, clientToken: submission.current.token };
    const result = await api.reviseOntologyCandidate(candidate.workspaceId, candidate.extractionId, input);
    if (!result) throw new Error("Invalid candidate response");
    return result;
  }, onSuccess: onSaved });
  const canEdit = !historical && candidate.revision === candidate.latestRevision && candidate.validationState !== "unknown" && !candidate.published && !candidate.g0Approved && !candidate.executionEnabled;
  const disabled = !canEdit || save.isPending;
  const element = candidate.elements.find(element => element.id === selectedId);
  const review: CandidateReview | undefined = element ? reviews.find(review => review.elementId === element.id) ?? { elementId: element.id, elementDigest: element.digest, reviewed: false, evidence: [], decisionIds: [], reason: "" } : undefined;
  const updateReview = (patch: Partial<CandidateReview>) => {
    if (!element || !review) return;
    const updated = { ...review, reviewed: false, ...patch, elementDigest: element.digest };
    setReviews(previous => [...previous.filter(item => item.elementId !== element.id), updated]); onDirty();
  };
  const updateIssue = (id: string, patch: Partial<OntologyCandidateIssue>) => { setIssues(previous => previous.map(issue => issue.id === id ? { ...issue, ...patch } : issue)); onDirty(); };
  const fileChanged = element && files.find(file => file.name === element.file)?.content !== candidate.artifacts.find(file => file.name === element.file)?.content;
  const selectedSource = sourceIndex === undefined ? undefined : candidate.sources[sourceIndex];
  const conflict = save.error instanceof ApiError && save.error.status === 409;

  return <div className="grid min-w-0 gap-3 text-body">
    <div className="flex flex-wrap gap-2 text-caption"><span>{t($ => $.candidate.revision)} {candidate.revision}</span><span>{candidate.createdBy} · {candidate.createdAt}</span><span className="break-all">{candidate.digest}</span></div>
    <p role="status" className="text-caption">{hasDraft ? t($ => $.candidate.dirty) : candidate.eligibleForG0 && candidate.validationState === "valid" && candidate.revision === candidate.latestRevision ? t($ => $.candidate.ready) : t($ => $.candidate.states[candidate.validationState])}</p>
    <p className="text-caption text-muted-foreground">{t($ => $.candidate.g0_required)}</p>
    {historical && <p className="text-caption text-muted-foreground">{t($ => $.candidate.historical)}</p>}
    <details className="min-w-0 text-caption"><summary className="cursor-pointer">{t($ => $.candidate.enforced_title)}</summary><ul className="mt-2 grid gap-1">{candidate.enforcedConstraints.map(code => <li key={code}>{t($ => $.candidate.controls[controls.find(key => key === code) ?? "unknown"])}</li>)}</ul></details>
    {candidate.findings.length > 0 && <details open className="min-w-0 text-caption"><summary className="cursor-pointer">{t($ => $.candidate.validation)} ({candidate.findings.length})</summary><ul className="mt-2 grid max-h-60 gap-1 overflow-auto">{candidate.findings.map((finding, index) => <li key={index} className="min-w-0 break-words"><span>{findingLabel(finding.code, t)} · {finding.file} {finding.path} {finding.reference}</span>{finding.elementId && <Button type="button" variant="link" size="sm" onClick={() => setSelectedId(finding.elementId)}>{t($ => $.candidate.open_definition)}</Button>}</li>)}</ul></details>}
    <div className="grid min-w-0 gap-3 md:grid-cols-[minmax(10rem,1fr)_minmax(0,3fr)]">
      <nav aria-label={t($ => $.candidate.definitions)} className="grid min-w-0 content-start gap-2">{ontologyCandidateFiles.filter(name => name !== "manifest.json").map(file => <section key={file} className="min-w-0"><h4 className="text-caption font-medium">{t($ => $.candidate.models[fileKeys[file]])}</h4>{candidate.elements.filter(item => item.file === file).map(item => <button key={item.id} type="button" aria-current={item.id === selectedId ? "true" : undefined} className="block w-full break-words rounded-md px-2 py-1 text-left text-caption hover:bg-surface-hover focus-visible:outline-ring aria-[current=true]:bg-accent aria-[current=true]:text-accent-foreground" onClick={() => setSelectedId(item.id)}>{item.label || item.name}</button>)}</section>)}</nav>
      {element && review ? <section aria-label={t($ => $.candidate.definition)} className="grid min-w-0 content-start gap-2">
        <h4 className="break-words text-heading-sm">{element.name}</h4>
        <p className="text-caption">{t($ => $.candidate.capabilities[element.capability])}</p>
        {element.capabilityGap && <p className="text-caption text-muted-foreground">{t($ => $.candidate.no_connector)}</p>}
        <dl className="grid min-w-0 gap-2 text-caption">{Object.entries(element.data).map(([key, value]) => <div key={key} className="min-w-0"><dt className="font-medium">{key}</dt><dd className="whitespace-pre-wrap break-words">{typeof value === "string" ? value : <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-all">{JSON.stringify(value, null, 2)}</pre>}</dd></div>)}</dl>
        {element.relations.length > 0 && <section aria-label={t($ => $.candidate.relations)} className="min-w-0"><h5 className="text-caption font-medium">{t($ => $.candidate.relations)}</h5>{element.relations.map((relation, index) => <Button key={index} type="button" variant="link" size="sm" className="h-auto max-w-full whitespace-normal break-all" onClick={() => setSelectedId(relation.target)}>{relation.path}: {candidate.elements.find(item => item.id === relation.target)?.name ?? relation.target}</Button>)}</section>}
        <fieldset className="grid min-w-0 gap-2">
          <legend className="text-caption font-medium">{t($ => $.candidate.evidence)}</legend>
          <p className="text-caption text-muted-foreground">{t($ => $.candidate.snapshot_note)}</p>
          {candidate.sources.map((source, index) => { const ref = `${source.materialId}@${source.revision}#${source.sha256}`; return <div key={ref} className="min-w-0 text-caption"><label className="flex items-start gap-2 break-all"><input type="checkbox" disabled={disabled} checked={review.evidence.includes(ref)} onChange={event => updateReview({ evidence: event.target.checked ? [...review.evidence, ref] : review.evidence.filter(value => value !== ref) })} />{ref}</label><Button type="button" variant="link" size="sm" onClick={() => { setSourceIndex(index); setSourceOpen(value => value + 1); }}>{t($ => $.candidate.open_source)}</Button></div>; })}
          {candidate.decisions.length > 0 && <fieldset className="grid gap-1"><legend className="text-caption">{t($ => $.candidate.clarifications)}</legend>{candidate.decisions.map(decision => { const id = `${decision.cardId}@${decision.revision}`; return <label key={id} className="flex items-start gap-2 break-words text-caption"><input type="checkbox" disabled={disabled} checked={review.decisionIds.includes(id)} onChange={event => updateReview({ decisionIds: event.target.checked ? [...review.decisionIds, id] : review.decisionIds.filter(value => value !== id) })} /><span>{decision.reason}<span className="block text-muted-foreground">{decision.actorId} · {decision.createdAt} · {id}</span></span></label>; })}</fieldset>}
          <label className="grid gap-1 text-caption">{t($ => $.candidate.review_reason)}<textarea disabled={disabled} value={review.reason} maxLength={4000} className="min-h-20 w-full rounded-md border bg-background p-2 text-body" onChange={event => updateReview({ reason: event.target.value })} /></label>
          <label className="flex items-start gap-2 text-caption"><input type="checkbox" disabled={disabled || !!fileChanged || !review.reason.trim() || !(review.evidence.length + review.decisionIds.length)} checked={review.reviewed && review.elementDigest === element.digest} onChange={event => updateReview({ reviewed: event.target.checked })} />{t($ => $.candidate.confirm)}</label>
        </fieldset>
      </section> : <p className="text-caption text-muted-foreground">{t($ => $.candidate.no_definitions)}</p>}
    </div>
    {selectedSource && <CandidateSource key={sourceOpen} wsId={candidate.workspaceId} source={selectedSource} />}
    <section aria-label={t($ => $.candidate.issues)} className="grid min-w-0 gap-2">
      <h4 className="text-caption font-medium">{t($ => $.candidate.issues)}</h4>
      {issues.map((issue, index) => <fieldset key={issue.id} disabled={disabled} className="grid min-w-0 gap-2 rounded-md border p-2"><legend className="text-caption">{t($ => $.candidate.issue)} {index + 1}</legend>
        <label className="grid gap-1 text-caption">{t($ => $.candidate.issue_kind)}<select value={issue.kind} className="rounded-md border bg-background p-2" onChange={event => { const kind = event.target.value; if (kind === "conflict" || kind === "gap") updateIssue(issue.id, { kind }); }}><option value="conflict">{t($ => $.candidate.kinds.conflict)}</option><option value="gap">{t($ => $.candidate.kinds.gap)}</option>{issue.kind === "unknown" && <option value="unknown">{t($ => $.candidate.states.unknown)}</option>}</select></label>
        <label className="grid gap-1 text-caption">{t($ => $.candidate.issue_element)}<select value={issue.elementId} className="min-w-0 rounded-md border bg-background p-2" onChange={event => updateIssue(issue.id, { elementId: event.target.value })}><option value="">{t($ => $.candidate.whole_candidate)}</option>{candidate.elements.map(item => <option key={item.id} value={item.id}>{item.label || item.name}</option>)}</select></label>
        <label className="grid gap-1 text-caption">{t($ => $.candidate.issue_description)}<textarea required maxLength={4000} value={issue.description} className="w-full rounded-md border bg-background p-2" onChange={event => updateIssue(issue.id, { description: event.target.value })} /></label>
        <label className="grid gap-1 text-caption">{t($ => $.candidate.issue_status)}<select value={issue.state} className="rounded-md border bg-background p-2" onChange={event => { const state = event.target.value; if (state === "open" || state === "resolved") updateIssue(issue.id, { state }); }}><option value="open">{t($ => $.candidate.issue_states.open)}</option><option value="resolved">{t($ => $.candidate.issue_states.resolved)}</option>{issue.state === "unknown" && <option value="unknown">{t($ => $.candidate.states.unknown)}</option>}</select></label>
        <label className="grid gap-1 text-caption">{t($ => $.candidate.issue_resolution)}<textarea required={issue.state === "resolved"} maxLength={4000} value={issue.resolution} className="w-full rounded-md border bg-background p-2" onChange={event => updateIssue(issue.id, { resolution: event.target.value })} /></label>
      </fieldset>)}
      <Button type="button" variant="outline" size="sm" className="justify-self-start" disabled={disabled} onClick={() => { setIssues(previous => [...previous, { id: createSafeId(), elementId: element?.id ?? "", kind: "gap", state: "open", description: "", resolution: "" }]); onDirty(); }}>{t($ => $.candidate.add_issue)}</Button>
    </section>
    <details className="min-w-0"><summary className="cursor-pointer text-caption">{t($ => $.candidate.files)}</summary><p className="mt-2 text-caption text-muted-foreground">{t($ => $.candidate.file_edit_help)}</p>{files.map(file => <details key={file.name} className="mt-2 min-w-0"><summary className="cursor-pointer text-caption">{t($ => $.candidate.models[fileKeys[file.name]])} · {file.name}</summary><label className="grid min-w-0 gap-1 text-caption"><span className="sr-only">{file.name}</span><textarea readOnly={!canEdit} disabled={save.isPending} value={file.content} className="mt-2 min-h-48 w-full rounded-md border bg-background p-2 font-mono text-caption" onChange={event => { const content = event.target.value; setFiles(previous => previous.map(item => item.name === file.name ? { ...item, content } : item)); setReviews(previous => previous.map(item => candidate.elements.some(element => element.id === item.elementId && element.file === file.name) ? { ...item, reviewed: false } : item)); onDirty(); }} /></label></details>)}</details>
    {canEdit && <form className="grid min-w-0 gap-2" onSubmit={event => { event.preventDefault(); if (reason.trim() && hasDraft && !save.isPending) save.mutate(); }}>
      <label className="grid gap-1 text-caption">{t($ => $.candidate.revision_reason)}<Input required maxLength={4000} value={reason} disabled={save.isPending} onChange={event => { setReason(event.target.value); onDirty(); }} /></label>
      <Button type="submit" size="sm" className="justify-self-start" disabled={!reason.trim() || !hasDraft || save.isPending || issues.some(issue => !issue.description.trim() || issue.state === "resolved" && !issue.resolution.trim())} aria-busy={save.isPending}>{t($ => $.candidate.save)}</Button>
    </form>}
    {save.isError && <p role="alert" className="text-caption text-destructive">{conflict ? t($ => $.candidate.conflict) : t($ => $.candidate.error)}</p>}
    <Button type="button" variant="outline" size="sm" className="justify-self-start" disabled={save.isPending} onClick={onReload}>{hasDraft ? t($ => $.candidate.discard_reload) : t($ => $.candidate.reload)}</Button>
  </div>;
}

function CandidateSource({ wsId, source }: { wsId: string; source: OntologyCandidate["sources"][number] }) {
  const { t } = useT("ontology");
  const query = useQuery({ ...ontologySourceMaterialRevisionOptions(wsId, source.materialId, source.revision), refetchOnMount: "always" });
  return <section aria-label={t($ => $.candidate.source_title)} className="min-w-0 rounded-md border p-3 text-caption">
    {query.isFetching || query.isPending ? <p role="status">{t($ => $.loading)}</p> : query.isError || !query.data || query.data.sha256 !== source.sha256 ? <p role="alert" className="text-destructive">{t($ => $.candidate.source_error)}</p> : <><h4 className="font-medium">{query.data.name}</h4><p className="break-words">{query.data.originalSource} · {query.data.sourceVersion}</p><p className="break-all">{source.materialId}@{source.revision}#{source.sha256}</p><pre className="mt-2 max-h-96 overflow-auto whitespace-pre-wrap break-all">{query.data.content}</pre></>}
  </section>;
}
