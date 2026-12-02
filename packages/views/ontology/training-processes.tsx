"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { ontologyRoleBindingsOptions, processTrainingRunsOptions, trainingProcessKeys, trainingProcessesOptions, trainingProcessOptions, trainingProcessHistoryOptions, trainingProcessReviewsOptions, type TrainingProcess, type TrainingProcessInput, type TrainingProcessReview, type TrainingProcessRevision, type StageReviewDecision } from "@multica/core/ontology";
import { memberListOptions, squadListOptions } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useLocale, useT } from "../i18n";
import { TrainingRunCard } from "../assets/asset-training";

import { useOperationToken } from "./use-operation-token";
import { TrainingAcceptancePanel } from "./training-acceptance";
import { TrainingAuthorizationPanel } from "./training-authorization";
import { TrainingMigrationAudit, TrainingMigrationPanel } from "./training-migration";
import { TrainingIterationHistoryPanel } from "./training-iteration";
import { TrainingHandoffPanel } from "./training-handoff";
import { TrainingPlanPanel } from "./training-plan";
import { TrainingDatasetPanel } from "./training-dataset";

export function TrainingProcesses({ wsId }: { wsId: string }) {
  const { t } = useT("ontology");
  const [cursors, setCursors] = useState([""]);
  const [selected, setSelected] = useState("");
  const [creating, setCreating] = useState(false);
  const list = useQuery(trainingProcessesOptions(wsId, cursors.at(-1)));
  return <section id="training-processes" aria-label={t($ => $.training.title)} className="grid min-w-0 gap-4 border-t p-4 md:p-6">
    <div className="flex flex-wrap items-center justify-between gap-2"><h2 className="text-heading-sm">{t($ => $.training.title)}</h2><Button type="button" size="sm" disabled={list.isError || list.isPending} onClick={() => setCreating(value => !value)}>{t($ => $.training.create)}</Button></div>
    {creating && <TrainingProcessForm key={wsId} wsId={wsId} onSaved={item => { setCreating(false); setCursors([""]); setSelected(item.id); }} onCancel={() => setCreating(false)} />}
    {list.isPending ? <p role="status">{t($ => $.loading)}</p> : list.isError ? <p role="alert">{t($ => $.training.error)}</p> : list.data.items.length === 0 ? <p>{t($ => $.training.empty)}</p> : <ul className="grid gap-2">{list.data.items.map(item => <li key={item.id}><button type="button" aria-expanded={selected === item.id} className="w-full rounded-md border p-3 text-left text-body hover:bg-surface-hover aria-expanded:bg-accent aria-expanded:text-accent-foreground" onClick={() => setSelected(item.id)}><span className="break-words font-medium">{item.name}</span><span className="ml-2 text-caption">{t($ => $.training.stages[item.stage])} · {t($ => $.revision)} {item.revision}</span></button></li>)}</ul>}
    <div className="flex flex-wrap gap-2"><Button type="button" size="sm" variant="outline" onClick={() => { void list.refetch(); }}>{t($ => $.training.refresh)}</Button>{(cursors.length > 1 || list.data?.nextBefore) && <><Button type="button" size="sm" variant="outline" disabled={cursors.length === 1} onClick={() => setCursors(value => value.slice(0, -1))}>{t($ => $.previous_page)}</Button><Button type="button" size="sm" variant="outline" disabled={!list.data?.nextBefore} onClick={() => { if (list.data?.nextBefore) setCursors(value => [...value, list.data.nextBefore]); }}>{t($ => $.next_page)}</Button></>}</div>
    {selected && <TrainingProcessDetail key={`${wsId}:${selected}`} wsId={wsId} id={selected} openProcess={setSelected} />}
  </section>;
}

function TrainingProcessForm({ wsId, initial, onSaved, onCancel }: { wsId: string; initial?: TrainingProcess; onSaved: (item: TrainingProcess) => void; onCancel: () => void }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const token = useOperationToken();
  const bindings = useQuery(ontologyRoleBindingsOptions(wsId));
  const members = useQuery(memberListOptions(wsId));
  const squads = useQuery(squadListOptions(wsId));
  const [name, setName] = useState(initial?.name ?? "");
  const [ownerId, setOwnerId] = useState(initial?.ownerId ?? "");
  const [squadId, setSquadId] = useState(initial?.squadId ?? "");
  const [bindingIds, setBindingIds] = useState(initial?.roles.map(role => role.bindingId) ?? []);
  const [objective, setObjective] = useState(initial?.objective ?? { goal: "", scope: "", successCriteria: "", evaluationProtocol: "" });
  const [reason, setReason] = useState("");
  const save = useMutation({ mutationFn: async () => {
    const body = { name, ownerId, squadId, bindingIds, objective, expectedRevision: initial?.revision ?? 0, reason };
    const input: TrainingProcessInput = { ...body, clientToken: token(body) };
    const result = await api.saveTrainingProcess(wsId, initial?.id ?? null, input);
    if (!result) throw new Error("Invalid training process response");
    return result;
  }, onSuccess: result => { client.setQueryData(trainingProcessKeys.detail(wsId, result.id), result); void client.invalidateQueries({ queryKey: trainingProcessKeys.all(wsId) }); onSaved(result); } });
  const unavailable = bindings.isError || members.isError || squads.isError || !bindings.data || !members.data || !squads.data;
  const valid = !unavailable && name.trim() && ownerId && squadId && bindingIds.length > 0 && reason.trim() && Object.values(objective).every(value => value.trim());
  return <form className="grid min-w-0 gap-3 rounded-md border p-3 text-body" onSubmit={event => { event.preventDefault(); if (valid) save.mutate(); }}>
    <fieldset disabled={save.isPending} className="grid min-w-0 gap-3">
      <label className="grid gap-1">{t($ => $.training.name)}<Input required maxLength={160} value={name} onChange={event => setName(event.target.value)} /></label>
      <label className="grid gap-1">{t($ => $.training.owner)}<select required value={ownerId} onChange={event => setOwnerId(event.target.value)} className="min-w-0 rounded-md border bg-background p-2"><option value="">—</option>{members.data?.map(member => <option key={member.user_id} value={member.user_id}>{member.name} · {member.email}</option>)}</select></label>
      <label className="grid gap-1">{t($ => $.binding.squad)}<select required disabled={!!initial} value={squadId} onChange={event => { setSquadId(event.target.value); setBindingIds([]); }} className="min-w-0 rounded-md border bg-background p-2"><option value="">—</option>{squads.data?.map(squad => <option key={squad.id} value={squad.id}>{squad.name}</option>)}</select></label>
      <fieldset className="grid min-w-0 gap-2"><legend>{t($ => $.training.roles)}</legend>{initial ? initial.roles.map(role => <p key={role.bindingId} className="break-words">{role.role} · {t($ => $.revision)} {role.revision}</p>) : bindings.data?.items.filter(binding => binding.squadId === squadId && binding.usable && binding.state === "active").map(binding => <label key={binding.id} className="flex min-w-0 items-start gap-2"><input type="checkbox" checked={bindingIds.includes(binding.id)} onChange={event => setBindingIds(value => event.target.checked ? [...value, binding.id] : value.filter(id => id !== binding.id))} /><span className="break-words">{binding.consumer.role} · {binding.agentId} · {t($ => $.publication.version)} {binding.consumer.version}</span></label>)}</fieldset>
      {(["goal", "scope", "successCriteria", "evaluationProtocol"] as const).map(field => <label key={field} className="grid gap-1">{t($ => $.training.fields[field])}<textarea required maxLength={8000} rows={field === "evaluationProtocol" ? 3 : 2} className="min-w-0 rounded-md border bg-background p-2" value={objective[field]} onChange={event => setObjective(value => ({ ...value, [field]: event.target.value }))} /></label>)}
      <label className="grid gap-1">{t($ => $.training.reason)}<Input required maxLength={8000} value={reason} onChange={event => setReason(event.target.value)} /></label>
      {initial && <p className="text-caption text-muted-foreground">{t($ => $.training.revision_impact)}</p>}
      <div className="flex flex-wrap gap-2"><Button type="submit" size="sm" disabled={!valid || save.isPending} aria-busy={save.isPending}>{t($ => $.training.save)}</Button><Button type="button" size="sm" variant="outline" onClick={onCancel}>{t($ => $.cancel)}</Button></div>
    </fieldset>
    {(unavailable || save.isError) && <p role="alert">{t($ => $.training.error)}</p>}
  </form>;
}

function TrainingEvidence({ evidence }: { evidence: TrainingProcessRevision }) {
  const { t } = useT("ontology");
  return <dl className="grid min-w-0 gap-2 text-caption">
    {(["goal", "scope", "successCriteria", "evaluationProtocol"] as const).map(field => <div key={field}><dt className="text-muted-foreground">{t($ => $.training.fields[field])}</dt><dd className="whitespace-pre-wrap break-words">{evidence.objective[field]}</dd></div>)}
    <div><dt className="text-muted-foreground">{t($ => $.training.fixed_ontology)}</dt><dd className="break-all">{evidence.extractionId} · {t($ => $.publication.version)} {evidence.version} · {evidence.ontologyDigest}</dd></div>
    <div><dt className="text-muted-foreground">{t($ => $.training.roles)}</dt>{evidence.roles.map(role => <dd key={role.bindingId} className="break-all">{role.role} · {role.agentId} · {t($ => $.revision)} {role.revision} · {role.consumerDigest}</dd>)}</div>
    <div><dt className="text-muted-foreground">{t($ => $.training.digest)}</dt><dd className="break-all">{evidence.contentDigest}</dd></div>
  </dl>;
}

function TrainingProcessDetail({ wsId, id, openProcess }: { wsId: string; id: string; openProcess: (id: string) => void }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const token = useOperationToken();
  const [editing, setEditing] = useState(false);
  const process = useQuery(trainingProcessOptions(wsId, id));
  const members = useQuery(memberListOptions(wsId));
  const userId = useAuthStore(s => s.user?.id);
  const refresh = () => { void client.invalidateQueries({ queryKey: trainingProcessKeys.all(wsId) }); };
  const request = useMutation({ mutationFn: async () => {
    if (!process.data) throw new Error("Missing training process");
    const body = { expectedRevision: process.data.revision, contentDigest: process.data.contentDigest };
    const result = await api.requestTrainingProcessReview(wsId, id, { ...body, clientToken: token(body) });
    if (!result) throw new Error("Invalid G1 review"); return result;
  }, onSuccess: refresh });
  if (process.isPending) return <p role="status">{t($ => $.loading)}</p>;
  if (process.isError) return <div role="alert"><p>{t($ => $.training.error)}</p><Button variant="outline" size="sm" onClick={() => { void process.refetch(); }}>{t($ => $.retry)}</Button></div>;
  const item = process.data;
  const role = members.data?.find(member => member.user_id === userId)?.role;
  const currentReview = item.reviews.find(review => review.contentDigest === item.contentDigest);
  const blocked = process.isFetching || process.isError || request.isPending;
  return <article className="grid min-w-0 gap-3 rounded-md border p-3 text-body" aria-label={item.name}>
    <h3 className="break-words text-heading-sm">{item.name}</h3>
    <p>{t($ => $.training.stages[item.stage])} · {t($ => $.training.owner)}: {members.data?.find(member => member.user_id === item.ownerId)?.name ?? item.ownerId}</p>
    {item.blockedReason && <p role="status">{t($ => $.training.waiting)}: {trainingBlockedLabel(item.blockedReason, t)}</p>}
    <p className="break-all text-caption">{t($ => $.training.identity)}: {item.id}</p>
    <TrainingEvidence evidence={item} />
    {item.compatible && item.stage !== "unknown" && <TrainingMigrationPanel process={item} disabled={blocked} />}
    {item.canEdit && <div className="flex flex-wrap gap-2"><Button type="button" size="sm" variant="outline" disabled={blocked} onClick={() => setEditing(value => !value)}>{t($ => $.training.edit)}</Button><Button type="button" size="sm" disabled={blocked || !item.compatible || (!!currentReview && ["pending", "approved"].includes(currentReview.state)) || ["binding_or_publication_unavailable", "owner_unavailable"].includes(item.blockedReason)} aria-busy={request.isPending} onClick={() => request.mutate()}>{t($ => $.training.request)}</Button></div>}
    {editing && item.canEdit && <TrainingProcessForm key={item.revision} wsId={wsId} initial={item} onSaved={() => setEditing(false)} onCancel={() => setEditing(false)} />}
    {request.isError && <p role="alert">{t($ => $.training.error)}</p>}
    <TrainingReviewHistory wsId={wsId} process={item} disabled={blocked} onSaved={refresh} />
    <TrainingTaskLinks wsId={wsId} process={item} disabled={blocked} onSaved={refresh} />
    {item.compatible && item.stage !== "unknown" && <TrainingHandoffPanel process={item} />}
    {item.compatible && item.stage !== "unknown" && <TrainingDatasetPanel wsId={wsId} processId={id} process={item} />}
    {item.compatible && item.stage !== "unknown" && <TrainingAuthorizationPanel wsId={wsId} processId={id} />}
    {item.compatible && item.stage === "data_preparation" && <TrainingPlanPanel wsId={wsId} processId={id} />}
    {item.compatible && item.stage !== "unknown" && <ProcessTrainingRuns wsId={wsId} processId={id} userId={userId} admin={role === "owner" || role === "admin"} />}
    {item.compatible && <TrainingIterationHistoryPanel wsId={wsId} processId={id} openProcess={openProcess} />}
    <TrainingHistory wsId={wsId} id={id} />
  </article>;
}

function ProcessTrainingRuns({ wsId, processId, userId, admin }: { wsId: string; processId: string; userId?: string; admin: boolean }) {
  const { t } = useT("assets");
  const { t: tOntology } = useT("ontology");
  const [cursors, setCursors] = useState([""]);
  const runs = useQuery(processTrainingRunsOptions(wsId, processId, cursors.at(-1)));
  const next = runs.data?.nextCursor;
  return <section className="grid min-w-0 gap-2">
    <h4 className="font-medium">{t($ => $.training.process_runs)}</h4>
    {runs.isPending && <p role="status">{t($ => $.loading)}</p>}
    {runs.isError && <p role="alert">{t($ => $.error)} <Button type="button" size="sm" variant="outline" onClick={() => { void runs.refetch(); }}>{t($ => $.retry)}</Button></p>}
    {runs.isSuccess && runs.data.items.length === 0 && <p className="text-caption text-muted-foreground">{t($ => $.training.no_process_runs)}</p>}
    {runs.data?.items.map(run => <TrainingRunCard key={run.id} run={run} canCancel={!runs.isError && (admin || run.actorId === userId)} />)}
    {runs.isSuccess && <TrainingAcceptancePanel wsId={wsId} processId={processId}
      runs={runs.data.items.filter(run => run.state === "succeeded" && !!run.outputVersionId)} />}
    {(cursors.length > 1 || next) && <div className="flex gap-2">
      <Button type="button" size="sm" variant="outline" disabled={cursors.length === 1} onClick={() => setCursors(value => value.slice(0, -1))}>{tOntology($ => $.previous_page)}</Button>
      <Button type="button" size="sm" variant="outline" disabled={!next} onClick={() => { if (next) setCursors(value => [...value, next]); }}>{tOntology($ => $.next_page)}</Button>
    </div>}
  </section>;
}

function trainingBlockedLabel(reason: string, t: ReturnType<typeof useT<"ontology">>["t"]) {
  switch (reason) {
    case "g1_not_requested": return t($ => $.training.blocked.not_requested);
    case "g1_pending": return t($ => $.training.blocked.pending);
    case "g1_approved": return t($ => $.publication.states.approved);
    case "g1_returned": return t($ => $.publication.states.returned);
    case "g1_rejected": return t($ => $.publication.states.rejected);
    case "g1_revoked": return t($ => $.publication.states.revoked);
    case "g1_expired": return t($ => $.publication.states.expired);
    case "g1_invalidated": return t($ => $.publication.states.invalidated);
    case "binding_or_publication_unavailable": return t($ => $.training.blocked.binding);
    case "owner_unavailable": return t($ => $.training.blocked.owner);
    default: return t($ => $.unknown);
  }
}

function TrainingReview({ wsId, process, review, disabled, onSaved }: { wsId: string; process: TrainingProcess; review: TrainingProcessReview; disabled: boolean; onSaved: () => void }) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const token = useOperationToken();
  const [reason, setReason] = useState("");
  const [confirmedBasis, setConfirmedBasis] = useState("");
  const basis = JSON.stringify([process.id, process.contentDigest, review.id, review.contentDigest, review.events.at(-1)?.sequence, reason]);
  const confirmed = confirmedBasis === basis;
  const decision = useMutation({ mutationFn: async (action: StageReviewDecision["action"]) => {
    const body = { action, contentDigest: review.contentDigest, expectedEvent: review.events.at(-1)?.sequence ?? 0, reason, confirmed };
    const result = await api.decideTrainingProcessReview(wsId, process.id, review.id, { ...body, clientToken: token(body) });
    if (!result) throw new Error("Invalid G1 decision"); return result;
  }, onSuccess: onSaved });
  const current = review.contentDigest === process.contentDigest && process.reviews.find(item => item.contentDigest === process.contentDigest)?.id === review.id;
  const mayAct = process.compatible && process.stage !== "unknown" && review.canDecide && review.evidence.compatible && current && (review.state === "pending" || review.state === "approved");
  const unavailable = disabled || decision.isPending || !reason.trim() || !confirmed;
  return <section className="grid min-w-0 gap-2 rounded-md border p-3 text-caption" aria-label={`${t($ => $.training.review_heading)} · ${t($ => $.revision)} ${review.revision}`}>
    <h4 className="font-medium">{t($ => $.training.review_heading)} · {t($ => $.publication.states[review.state])} · {t($ => $.revision)} {review.revision}</h4>
    <p>{t($ => $.training.expires)}: {new Date(review.expiresAt).toLocaleString(locale)}</p>
    {review.waitingForReviewer && <p>{t($ => $.publication.no_reviewers)}</p>}
    <details><summary className="cursor-pointer">{t($ => $.training.review_evidence)}</summary><TrainingEvidence evidence={review.evidence} /></details>
    <ol className="grid min-w-0 gap-1">{review.events.map(event => <li key={event.sequence} className="break-words">{t($ => $.publication.states[event.state])} · {event.actorId} · {new Date(event.createdAt).toLocaleString(locale)} · {event.reason}</li>)}</ol>
    {mayAct && <><label className="grid gap-1">{t($ => $.training.decision_reason)}<Input maxLength={4000} value={reason} disabled={disabled || decision.isPending} onChange={event => { setReason(event.target.value); setConfirmedBasis(""); }} /></label><p>{t($ => $.training.approval_impact)}</p><TrainingEvidence evidence={review.evidence} /><label className="flex items-start gap-2"><input type="checkbox" disabled={disabled || decision.isPending || !reason.trim()} checked={confirmed} onChange={event => setConfirmedBasis(event.target.checked ? basis : "")} /><span>{t($ => $.training.confirm)}</span></label><div className="flex flex-wrap gap-2">{(review.state === "approved" ? ["revoke"] as const : ["approve", "return", "reject"] as const).map(action => <Button key={action} type="button" size="sm" variant={action === "approve" ? "default" : action === "revoke" ? "destructive" : "outline"} disabled={unavailable} aria-busy={decision.isPending && decision.variables === action} onClick={() => decision.mutate(action)}>{action === "approve" ? t($ => $.training.approve) : t($ => $.publication.actions[action])}</Button>)}</div></>}
    {decision.isError && <p role="alert">{t($ => $.training.error)}</p>}
  </section>;
}

function TrainingTaskLinks({ wsId, process, disabled, onSaved }: { wsId: string; process: TrainingProcess; disabled: boolean; onSaved: () => void }) {
  const { t } = useT("ontology");
  const { t: tIssues } = useT("issues");
  const runLabel = (status: string) => {
    const known = (["queued", "deferred", "dispatched", "running", "waiting_local_directory", "completed", "failed", "cancelled"] as const).find(value => value === status);
    return known ? tIssues($ => $.wakeups.run_states[known]) : t($ => $.unknown);
  };
  const [taskId, setTaskId] = useState("");
  const token = useOperationToken();
  const link = useMutation({ mutationFn: async () => {
    const body = { taskId: taskId.trim(), expectedRevision: process.revision };
    const result = await api.linkTrainingProcessTask(wsId, process.id, { ...body, clientToken: token(body) });
    if (!result) throw new Error("Invalid linked run"); return result;
  }, onSuccess: () => { setTaskId(""); onSaved(); } });
  return <section className="grid min-w-0 gap-2"><h4 className="font-medium">{t($ => $.training.related_runs)}</h4><ul>{process.tasks.map(task => <li key={task.taskId} className="break-all text-caption">{task.taskId} · {runLabel(task.status)} · {task.issueId || "—"}</li>)}</ul>
    {process.canEdit && <form className="grid gap-2" onSubmit={event => { event.preventDefault(); if (taskId.trim()) link.mutate(); }}><label className="grid gap-1">{t($ => $.training.run_id)}<Input value={taskId} disabled={disabled || link.isPending} onChange={event => setTaskId(event.target.value)} /></label><p className="text-caption text-muted-foreground">{t($ => $.training.link_help)}</p><Button type="submit" size="sm" variant="outline" className="justify-self-start" disabled={disabled || link.isPending || !taskId.trim()} aria-busy={link.isPending}>{t($ => $.training.link)}</Button></form>}
    {link.isError && <p role="alert">{t($ => $.training.error)}</p>}
  </section>;
}

function TrainingHistory({ wsId, id }: { wsId: string; id: string }) {
  const { t } = useT("ontology");
  const locale = useLocale();
  const [cursors, setCursors] = useState([2147483647]);
  const history = useQuery(trainingProcessHistoryOptions(wsId, id, cursors.at(-1)));
  return <details className="min-w-0"><summary className="cursor-pointer">{t($ => $.training.history)}</summary>{history.isError && <p role="alert">{t($ => $.training.error)}</p>}{history.data?.items.map(item => <details key={item.revision} className="my-2 min-w-0 rounded-md border p-2"><summary className="cursor-pointer break-words">{t($ => $.revision)} {item.revision} · {item.reason}</summary><p className="break-all text-caption">{item.changedBy} · {new Date(item.createdAt).toLocaleString(locale)}</p><TrainingEvidence evidence={item} />{item.migration && <TrainingMigrationAudit migration={item.migration} />}</details>)}{(cursors.length > 1 || !!history.data?.nextBefore) && <div className="flex gap-2"><Button size="sm" variant="outline" disabled={cursors.length === 1} onClick={() => setCursors(value => value.slice(0, -1))}>{t($ => $.previous_page)}</Button><Button size="sm" variant="outline" disabled={!history.data?.nextBefore} onClick={() => { if (history.data?.nextBefore) setCursors(value => [...value, history.data.nextBefore]); }}>{t($ => $.next_page)}</Button></div>}</details>;
}

function TrainingReviewHistory({wsId,process,disabled,onSaved}:{wsId:string;process:TrainingProcess;disabled:boolean;onSaved:()=>void}) {
 const {t}=useT("ontology");const [cursors,setCursors]=useState([""]);
 const reviews=useQuery(trainingProcessReviewsOptions(wsId,process.id,cursors.at(-1)));
 return <div className="grid min-w-0 gap-3">{reviews.isError && <p role="alert">{t($=>$.training.error)}</p>}{reviews.data?.items.map(review=><TrainingReview key={`${review.id}:${review.events.at(-1)?.sequence}:${review.canDecide}`} wsId={wsId} process={process} review={review} disabled={disabled || reviews.isError || reviews.isFetching} onSaved={()=>{setCursors([""]);onSaved();}} />)}{(cursors.length>1 || !!reviews.data?.nextBefore) && <div className="flex gap-2"><Button size="sm" variant="outline" disabled={cursors.length===1} onClick={()=>setCursors(value=>value.slice(0,-1))}>{t($=>$.previous_page)}</Button><Button size="sm" variant="outline" disabled={!reviews.data?.nextBefore} onClick={()=>{if(reviews.data?.nextBefore)setCursors(value=>[...value,reviews.data.nextBefore]);}}>{t($=>$.next_page)}</Button></div>}</div>;
}
