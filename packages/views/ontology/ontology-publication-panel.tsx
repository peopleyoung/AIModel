"use client";
import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "@multica/core/api";
import { ontologyKeys, trainingProcessKeys, ontologyPublicationReviewsOptions, ontologyPublicationsOptions, ontologyPublicationOptions, type OntologyCandidate, type OntologyPublicationReview, type OntologyPublication, type StageReviewDecision } from "@multica/core/ontology";
import { createSafeId } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";

type Changes = OntologyPublicationReview["changes"];
export function OntologyChanges({ changes }: { changes: Changes }) {
 const { t } = useT("ontology");
 return <div className="grid min-w-0 gap-2"><h4 className="font-medium">{t($ => $.publication.differences)}</h4>{!changes.length && <p>{t($ => $.publication.no_differences)}</p>}{changes.map((change, index) => <details key={`${change.file}:${change.name}:${index}`} className="min-w-0 rounded-md border p-2"><summary className="cursor-pointer break-words">{t($ => $.publication.change_kinds[change.kind])} · {change.name} · {change.file}</summary><div className="grid min-w-0 gap-3 sm:grid-cols-2">{(["before", "after"] as const).map(side => <section key={side} className="min-w-0"><h5>{t($ => $.publication[side])}</h5><pre className="max-h-72 overflow-auto whitespace-pre-wrap break-words text-caption">{change[side] ? JSON.stringify(change[side].data, null, 2) : "—"}</pre>{change[side] && <p>{t($ => $.candidate.capabilities[change[side]?.capability ?? "unknown"])}</p>}</section>)}</div></details>)}</div>;
}
export function OntologyPublicationPanel({ wsId, extractionId, candidate, disabled }: { wsId: string; extractionId: string; candidate: OntologyCandidate; disabled: boolean }) {
 const { t } = useT("ontology");
 const client = useQueryClient();
 const [cursors, setCursors] = useState([""]);
 const reviews = useQuery(ontologyPublicationReviewsOptions(wsId, extractionId, cursors.at(-1)));
 const versions = useQuery(ontologyPublicationsOptions(wsId, extractionId));
 const [fresh, setFresh] = useState<OntologyPublicationReview>();
 const operation = useRef<{ key: string; token: string } | null>(null);
 const refresh = () => {
  void client.invalidateQueries({ queryKey: ontologyKeys.all(wsId) });
  void client.invalidateQueries({ queryKey: trainingProcessKeys.all(wsId) });
 };
 const request = useMutation({ mutationFn: async () => {
  if (!versions.data || !reviews.data) throw new Error("Publication basis unavailable");
  const body = { expectedRevision: candidate.revision, candidateDigest: candidate.digest, baseVersion: versions.data.items[0]?.version ?? 0 };
  const key = JSON.stringify(body); if (operation.current?.key !== key) operation.current = { key, token: createSafeId() };
  const result = await api.requestOntologyPublication(wsId, extractionId, { ...body, clientToken: operation.current.token });
  if (!result) throw new Error("Invalid G0 response"); return result;
 }, onSuccess: result => { setFresh(result); operation.current = null; setCursors([""]); refresh(); } });
 const saved = reviews.data?.items.find(item => item.id === fresh?.id);
 const preferFresh = fresh && (!saved || (fresh.events.at(-1)?.sequence ?? 0) > (saved.events.at(-1)?.sequence ?? 0));
 const items = preferFresh && cursors.length === 1 ? [fresh, ...(reviews.data?.items ?? []).filter(item => item.id !== fresh.id)] : reviews.data?.items ?? [];
 return <section aria-label={t($ => $.publication.title)} className="grid min-w-0 gap-3 rounded-md border p-3 text-body">
  <h3 className="text-heading-sm">{t($ => $.publication.title)}</h3>
  <p className="text-caption text-muted-foreground">{t($ => $.publication.impact)}</p>
  <p className="text-caption text-muted-foreground">{t($ => $.publication.expiry_help)}</p>
  <Button type="button" className="justify-self-start" size="sm" disabled={disabled || !candidate.eligibleForG0 || request.isPending || !reviews.data || reviews.isError || !versions.data || versions.isError || candidate.revision !== candidate.latestRevision} aria-busy={request.isPending} onClick={() => request.mutate()}>{t($ => $.publication.request)}</Button>
  {(reviews.isError || versions.isError || request.isError) && <p role="alert">{t($ => $.publication.error)}</p>}
  <Button type="button" variant="outline" size="sm" className="justify-self-start" onClick={() => { setFresh(undefined); refresh(); }}>{t($ => $.candidate.reload)}</Button>
  {items.map(item => <ReviewDecision key={`${item.id}:${item.events.at(-1)?.sequence}:${item.canDecide}`} wsId={wsId} extractionId={extractionId} review={item} candidate={candidate} disabled={disabled || reviews.isFetching || reviews.isError || request.isPending} onSaved={result => { setFresh(result); refresh(); }} />)}
  {(cursors.length > 1 || !!reviews.data?.nextBefore) && <div className="flex gap-2"><Button type="button" variant="outline" size="sm" disabled={cursors.length === 1} onClick={() => { setFresh(undefined); setCursors(v => v.slice(0, -1)); }}>{t($ => $.candidate.newer)}</Button><Button type="button" variant="outline" size="sm" disabled={!reviews.data?.nextBefore} onClick={() => { if (reviews.data?.nextBefore) { setFresh(undefined); setCursors(v => [...v, reviews.data.nextBefore]); } }}>{t($ => $.candidate.older)}</Button></div>}
  <OntologyVersionHistory wsId={wsId} extractionId={extractionId} />
 </section>;
}
function ReviewDecision({ wsId, extractionId, review, candidate, disabled, onSaved }: { wsId: string; extractionId: string; review: OntologyPublicationReview; candidate: OntologyCandidate; disabled: boolean; onSaved: (result: OntologyPublicationReview) => void }) {
 const { t } = useT("ontology");
 const [reason, setReason] = useState(""); const [confirmedBasis, setConfirmedBasis] = useState("");
 const operation = useRef<{ key: string; token: string } | null>(null);
 const basis = `${review.contentDigest}:${review.policyRevision}:${review.events.at(-1)?.sequence}:${candidate.digest}:${disabled}`;
 const confirmed = confirmedBasis === basis;
 const decision = useMutation({ mutationFn: async (action: StageReviewDecision["action"]) => {
  const body = { action, contentDigest: review.contentDigest, expectedEvent: review.events.at(-1)?.sequence ?? 0, reason, confirmed };
  const key = JSON.stringify(body); if (operation.current?.key !== key) operation.current = { key, token: createSafeId() };
  const result = await api.decideOntologyPublication(wsId, extractionId, review.id, { ...body, clientToken: operation.current.token });
  if (!result) throw new Error("Invalid decision response"); return result;
 }, onSuccess: onSaved });
 const mayAct = review.canDecide && (review.state === "pending" || review.state === "approved");
 const current = candidate.digest === review.candidateDigest && candidate.revision === review.candidateRevision && candidate.eligibleForG0;
 const blocked = disabled || decision.isPending || !reason.trim() || !confirmed || !mayAct;
 return <article className="grid min-w-0 gap-2 rounded-md border p-3">
  <p className="font-medium">{review.checkpoint} · {t($ => $.publication.states[review.state])} · {t($ => $.candidate.revision)} {review.candidateRevision}</p>
  <p className="break-all text-caption">{review.contentDigest}</p>
  <p className="text-caption">{t($ => $.publication.base)} {review.baseVersion} · {t($ => $.publication.expires)} {review.expiresAt}</p>
  {review.waitingForReviewer && <p role="status">{t($ => $.publication.waiting)}</p>}
  <OntologyChanges changes={review.changes} />
  <details><summary className="cursor-pointer">{t($ => $.publication.audit)}</summary><ol className="grid gap-2 text-caption">{review.events.map(event => <li key={event.sequence} className="break-words">{t($ => $.publication.states[event.state])} · {event.actorId} · {event.createdAt}<p className="whitespace-pre-wrap">{event.reason}</p><p className="break-all">{event.operationId}</p></li>)}</ol></details>
  {mayAct && review.state === "approved" && <p>{t($ => $.migration.revoke_impact)}</p>}
  {mayAct && <><label className="grid gap-1">{t($ => $.publication.reason)}<Input value={reason} disabled={disabled || decision.isPending} onChange={event => { setReason(event.target.value); setConfirmedBasis(""); }} /></label><label className="flex items-start gap-2"><input type="checkbox" checked={confirmed} disabled={disabled || decision.isPending || !reason.trim() || review.state === "pending" && !current} onChange={event => setConfirmedBasis(event.target.checked ? basis : "")} /><span>{t($ => $.publication.confirm)}</span></label><div className="flex flex-wrap gap-2">{(review.state === "approved" ? ["revoke"] as const : ["approve", "return", "reject"] as const).map(action => <Button key={action} type="button" size="sm" variant={action === "approve" ? "default" : action === "revoke" ? "destructive" : "outline"} disabled={blocked || action === "approve" && !current} aria-busy={decision.isPending && decision.variables === action} onClick={() => decision.mutate(action)}>{t($ => $.publication.actions[action])}</Button>)}</div></>}
  {decision.isError && <p role="alert">{decision.error instanceof ApiError && decision.error.status === 409 ? t($ => $.publication.conflict) : t($ => $.publication.error)}</p>}
 </article>;
}
export function OntologyVersionHistory({ wsId, extractionId }: { wsId: string; extractionId: string }) {
 const { t } = useT("ontology");
 const [cursors, setCursors] = useState([0]); const [version, setVersion] = useState(0);
 const versions = useQuery(ontologyPublicationsOptions(wsId, extractionId, cursors.at(-1)));
 const selected = useQuery({ ...ontologyPublicationOptions(wsId, extractionId, version), refetchOnMount: "always" });
 return <section aria-label={t($ => $.publication.versions)} className="grid min-w-0 gap-2"><h4 className="font-medium">{t($ => $.publication.versions)}</h4>
  {versions.isError && <p role="alert">{t($ => $.publication.error)}</p>}
  {!versions.isPending && versions.data?.items.length === 0 && <p>{t($ => $.publication.empty)}</p>}
  <ul className="grid gap-2">{versions.data?.items.map(item => <li key={item.version} className="min-w-0 break-words"><Button type="button" variant="outline" size="sm" aria-pressed={version === item.version} onClick={() => setVersion(item.version)}>{t($ => $.publication.version)} {item.version}</Button> · {t($ => $.publication.states[item.reviewState])} · {item.publishedAt}</li>)}</ul>
  {(cursors.length > 1 || !!versions.data?.nextBefore) && <div className="flex gap-2"><Button type="button" variant="outline" size="sm" disabled={cursors.length === 1} onClick={() => setCursors(v => v.slice(0, -1))}>{t($ => $.candidate.newer)}</Button><Button type="button" variant="outline" size="sm" disabled={!versions.data?.nextBefore} onClick={() => { if (versions.data?.nextBefore) setCursors(v => [...v, versions.data.nextBefore]); }}>{t($ => $.candidate.older)}</Button></div>}
  {version > 0 && (selected.isPending || selected.isFetching ? <p role="status">{t($ => $.loading)}</p> : selected.isError || !selected.data ? <p role="alert">{t($ => $.publication.error)}</p> : <OntologyPublishedVersion publication={selected.data} />)}
 </section>;
}
export function OntologyPublishedVersion({ publication: item }: { publication: OntologyPublication }) {
 const { t } = useT("ontology");
 return <article className="grid min-w-0 gap-2 text-caption"><h4 className="font-medium">{t($ => $.publication.version)} {item.version} · {t($ => $.publication.states[item.reviewState])}</h4><p>{t($ => $.publication.impact)}</p><dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">{[[t($ => $.publication.digest), item.candidateDigest], [t($ => $.publication.engine), item.engineVersion], [t($ => $.publication.metamodel), item.metamodel], [t($ => $.publication.contract), `${item.consumerContract} · ${item.consumerContractDigest}`], [t($ => $.publication.publisher), `${item.publishedBy} · ${item.publishedAt}`]].map(([label, value]) => <div key={label} className="contents"><dt>{label}</dt><dd className="break-all">{value}</dd></div>)}</dl><OntologyChanges changes={item.changes} /><details><summary className="cursor-pointer">{t($ => $.publication.sources)}</summary><ul>{item.sources.map(source => <li key={`${source.materialId}:${source.revision}`} className="break-all">{source.materialId}@{source.revision}#{source.sha256}</li>)}</ul><p>{t($ => $.publication.source_access)}</p></details><details><summary className="cursor-pointer">{t($ => $.publication.files)}</summary>{item.artifacts.map(file => <details key={file.name}><summary className="cursor-pointer">{file.name}</summary><pre className="max-h-80 overflow-auto whitespace-pre-wrap break-words">{file.content}</pre></details>)}</details></article>;
}
