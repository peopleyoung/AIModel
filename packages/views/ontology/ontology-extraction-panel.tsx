"use client";

import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { Loader2, Play, RotateCcw, Square } from "lucide-react";
import type { OntologyExtraction, OntologySourceMaterial, OntologyExtractionAnswer, OntologyExtractionSourceInput } from "@multica/core/ontology";
import { ontologyExtractionsOptions, ontologyKeys } from "@multica/core/ontology";
import { useWorkspacePaths } from "@multica/core/paths";
import { api, ApiError } from "@multica/core/api";
import { createSafeId } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { OntologyCandidateReview } from "./ontology-candidate-review";

const stateKeys = ["queued", "running", "waiting_for_answer", "answered", "candidate_ready", "blocked", "failed", "cancel_requested", "cancelled", "unknown", "pending", "completed", "skipped"] as const;
function stateLabel(state: string, t: TFunction<"ontology">) {
  const key = stateKeys.find(key => key === state) ?? "unknown";
  return t($ => $.extraction_states[key]);
}

type Props = { wsId: string; materials: OntologySourceMaterial[]; canMaintain: boolean; initialId?: string };
type Command = { id: string; action: "answer" | "build" | "cancel" | "resume"; input?: OntologyExtractionAnswer };

class ExtractionTokenError extends Error {}

function extractionErrorMessage(error: unknown, t: TFunction<"ontology">) {
  if (error instanceof ExtractionTokenError) return t($ => $.extraction_token_error);
  if (error instanceof ApiError) {
    switch (error.status) {
      case 403: return t($ => $.extraction_permission_error);
      case 400: return t($ => $.extraction_invalid_error);
      case 404: return t($ => $.extraction_unavailable_error);
      case 409: return t($ => $.extraction_conflict_error);
    }
  }
  return t($ => $.extraction_error);
}

export function OntologyExtractionPanel(props: Props) {
  return <WorkspaceExtraction key={props.wsId} {...props} />;
}

function WorkspaceExtraction({ wsId, materials, canMaintain, initialId = "" }: Props) {
  const { t } = useT("ontology");
  const paths = useWorkspacePaths();
  const queryClient = useQueryClient();
  const extractions = useQuery(ontologyExtractionsOptions(wsId));
  const [selectedId, setSelectedId] = useState(initialId);
  const selected = extractions.data?.find(item => item.id === selectedId) ?? extractions.data?.[0];
  const available = materials.filter(item => item.accessScope === "workspace" || canMaintain && item.accessScope === "maintainers");
  const [sourceIds, setSourceIds] = useState<string[] | null>(null);
  const chosen = sourceIds ?? available.slice(0, 1).map(item => item.id);
  const sources = available.filter(item => chosen.includes(item.id)).map(item => ({ materialId: item.id, revision: item.latestRevision }));
  const submission = useRef<{ key: string; token: string } | null>(null);
  const refresh = () => queryClient.invalidateQueries({ queryKey: ontologyKeys.all(wsId) });
  const start = useMutation({
    mutationFn: async (sources: OntologyExtractionSourceInput[]) => {
      const key = JSON.stringify(sources);
      if (submission.current?.key !== key) {
        try {
          submission.current = { key, token: createSafeId() };
        } catch (cause) {
          throw new ExtractionTokenError("Could not generate an extraction submission ID", { cause });
        }
      }
      const result = await api.createOntologyExtraction(wsId, submission.current.token, sources);
      if (!result) throw new Error("Invalid extraction response");
      return result;
    },
    onSuccess: result => { submission.current = null; setSelectedId(result.id); },
    onSettled: refresh,
  });
  const command = useMutation({
    mutationFn: async ({ id, action, input }: Command) => {
      const result = await api.commandOntologyExtraction(wsId, id, action, input);
      if (!result) throw new Error("Invalid extraction response");
      return result;
    },
    onSettled: refresh,
  });
  const pending = start.isPending || command.isPending;
  const canCancel = selected && ["queued", "running", "waiting_for_answer", "answered", "blocked", "unknown", "failed"].includes(selected.state);

  return <section aria-labelledby="ontology-extraction-title" className="mt-4 min-w-0 rounded-lg border p-4">
    <h2 id="ontology-extraction-title" className="text-heading-sm">{t($ => $.extraction_title)}</h2>
    <div className="mt-3 grid gap-3">
      <label className="grid gap-1 text-caption">{t($ => $.extraction_sources)}
        <select multiple className="max-h-32 w-full rounded-md border bg-background p-2 text-body" disabled={pending} value={chosen} onChange={event => setSourceIds(Array.from(event.target.selectedOptions, option => option.value))}>
          {available.map(item => <option key={item.id} value={item.id}>{item.name} · {item.latestRevision}</option>)}
        </select>
      </label>
      <p className="text-caption text-muted-foreground">{t($ => $.extraction_egress)}</p>
      <Button type="button" size="sm" className="justify-self-start" disabled={!sources.length || sources.length > 16 || pending} onClick={() => start.mutate(sources)} aria-busy={start.isPending}>
        {start.isPending ? <Loader2 className="size-3.5 animate-spin" /> : <Play className="size-3.5" />}{t($ => $.start_extraction)}
      </Button>
    </div>
    {start.isError && <p role="alert" className="mt-3 text-caption text-destructive">{extractionErrorMessage(start.error, t)}</p>}
    {extractions.isPending ? <p role="status" className="mt-3 text-caption text-muted-foreground">{t($ => $.loading)}</p> : extractions.isError ? <p role="alert" className="mt-3 text-caption text-destructive">{extractionErrorMessage(extractions.error, t)}</p> : selected ? <div className="mt-4 grid min-w-0 gap-3">
      <label className="grid gap-1 text-caption">{t($ => $.extraction_run)}<select className="h-9 w-full min-w-0 rounded-md border bg-background px-2 text-body" disabled={pending} value={selected.id} onChange={event => { setSelectedId(event.target.value); command.reset(); }}>{extractions.data?.map(item => <option key={item.id} value={item.id}>{item.id.slice(0, 8)} · {stateLabel(item.state, t)}</option>)}</select></label>
      <div className="flex flex-wrap gap-2 text-caption" role="status"><span>{t($ => $.extraction_state)}: {stateLabel(selected.state, t)}</span><span>{t($ => $.extraction_digest)}: {selected.inputDigest.slice(0, 12)}…</span></div>
      {selected.embedding && <p className="min-w-0 break-all text-caption">{t($ => $.extraction_embedding_job)}: {selected.embedding.model} · {selected.embedding.revision} · {stateLabel(selected.embedding.state === "succeeded" ? "completed" : selected.embedding.state, t)} · {selected.embedding.id}</p>}
      {selected.stages.length > 0 && <ol aria-label={t($ => $.extraction_stages)} className="flex flex-wrap gap-1 text-caption">{selected.stages.map(stage => <li key={stage.code} className="rounded bg-muted/50 px-1.5 py-0.5">{stage.code}: {stateLabel(stage.state, t)}</li>)}</ol>}
      {selected.errorCode === "managed_component_not_configured" && <p className="text-caption text-muted-foreground">{t($ => $.extraction_runtime_help)}</p>}
      {(selected.errorCode === "embedding_not_configured" || selected.gaps.includes("embedding_not_configured")) && <p className="text-caption text-muted-foreground">{t($ => $.extraction_embedding_help)}</p>}
      {selected.embedding && selected.errorCode === "embedding_configuration_changed" && <p className="text-caption text-muted-foreground">{t($ => $.extraction_embedding_recovery)}</p>}
      {(selected.errorCode || selected.gaps.length > 0) && <details className="min-w-0 text-caption"><summary className="cursor-pointer">{t($ => $.extraction_diagnostics)}</summary><pre className="mt-1 overflow-auto whitespace-pre-wrap break-all">{[selected.errorCode, ...selected.gaps].filter(Boolean).join("\n")}</pre></details>}
      {selected.state === "waiting_for_answer" && <AppLink className="w-fit font-medium underline" href={`${paths.chat()}?ontology=${encodeURIComponent(selected.id)}`}>{t($ => $.chat.continue)}</AppLink>}
      {selected.cards[0] && selected.cards[0].kind !== "unknown" && selected.state === "waiting_for_answer" && <AnswerForm key={`${selected.id}:${selected.cards[0].id}:${selected.cards[0].revision}:${selected.cards[0].inputDigest}`} extraction={selected} pending={pending} onSubmit={input => command.mutate({ id: selected.id, action: "answer", input })} />}
      {selected.artifacts.length > 0 && <section aria-label={t($ => $.extraction_artifacts)} className="grid min-w-0 gap-2 text-caption"><p className="text-muted-foreground">{t($ => $.extraction_candidate_help)}</p>{selected.artifacts.map(artifact => <details key={artifact.name} className="min-w-0"><summary className="cursor-pointer break-all">{artifact.name}</summary><p className="break-all text-muted-foreground">{t($ => $.sha256)}: {artifact.sha256}</p><pre className="max-h-96 overflow-auto whitespace-pre-wrap break-all">{artifact.content}</pre></details>)}</section>}
      {selected.state === "candidate_ready" && <OntologyCandidateReview wsId={wsId} extractionId={selected.id} />}
      <div className="flex flex-wrap gap-2">
        {selected.state === "answered" && <Button type="button" variant="outline" size="sm" disabled={pending} aria-busy={command.isPending} onClick={() => command.mutate({ id: selected.id, action: "build" })}>{t($ => $.build_candidate)}</Button>}
        {canCancel && <Button type="button" variant="outline" size="sm" disabled={pending} aria-busy={command.isPending} onClick={() => command.mutate({ id: selected.id, action: "cancel" })}><Square className="size-3.5" />{t($ => $.cancel_extraction)}</Button>}
        {(selected.state === "unknown" || selected.state === "blocked" || selected.state === "failed") && <Button type="button" variant="outline" size="sm" disabled={pending} aria-busy={command.isPending} onClick={() => command.mutate({ id: selected.id, action: "resume" })}><RotateCcw className="size-3.5" />{t($ => $.resume_extraction)}</Button>}
      </div>
      {command.isError && <p role="alert" className="text-caption text-destructive">{extractionErrorMessage(command.error, t)}</p>}
      {selected.decisions.length > 0 && <details className="min-w-0 text-caption"><summary className="cursor-pointer">{t($ => $.extraction_decisions)} ({selected.decisions.length})</summary><ol className="mt-2 grid gap-3">{selected.decisions.map(decision => <li key={`${decision.cardId}:${decision.revision}`} className="min-w-0 break-words"><p>{decision.reason}</p><p className="text-muted-foreground">{decision.actorId} · {decision.createdAt}</p><pre className="mt-1 overflow-auto whitespace-pre-wrap break-all">{JSON.stringify({ answer: decision.answer, evidence: decision.evidence }, null, 2)}</pre></li>)}</ol></details>}
    </div> : <p className="mt-3 text-caption text-muted-foreground">{t($ => $.no_extractions)}</p>}
  </section>;
}

function AnswerForm({ extraction, pending, onSubmit }: { extraction: OntologyExtraction; pending: boolean; onSubmit: (input: OntologyExtractionAnswer) => void }) {
  const { t } = useT("ontology");
  const card = extraction.cards[0]!;
  const [reason, setReason] = useState("");
  const humanReview = card.kind === "human_review";
  const template = card.expect.default;
  const [answer, setAnswer] = useState(() => humanReview && template && typeof template === "object" && !Array.isArray(template) ? JSON.stringify(template, null, 2) : "{}");
  const [confirmed, setConfirmed] = useState(false);
  const [evidence, setEvidence] = useState<string[]>([]);
  const [invalid, setInvalid] = useState(false);
  return <form className="grid min-w-0 grid-cols-1 gap-2 rounded-md border p-3" onSubmit={event => {
    event.preventDefault();
    if (humanReview && !confirmed) return;
    try {
      const parsed: unknown = JSON.parse(answer);
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) { setInvalid(true); return; }
      setInvalid(false);
      onSubmit({ cardId: card.id, revision: card.revision, inputDigest: card.inputDigest, answer: Object.fromEntries(Object.entries(parsed)), reason, evidence });
    } catch { setInvalid(true); }
  }}>
    {humanReview && <p className="text-caption text-muted-foreground">{t($ => $.extraction_human_review_help)}</p>}
    <p className="whitespace-pre-wrap break-words text-body">{card.prompt}</p>
    <details className="min-w-0 text-caption"><summary className="cursor-pointer">{t($ => $.extraction_answer_format)}</summary><pre className="mt-1 overflow-auto whitespace-pre-wrap break-all">{JSON.stringify(card.expect, null, 2)}</pre></details>
    <label className="grid gap-1 text-caption">{t($ => $.structured_answer)}<textarea className="min-h-24 w-full rounded-md border bg-background p-2 font-mono text-caption" value={answer} disabled={pending} onChange={event => { setAnswer(event.target.value); setConfirmed(false); }} /></label>
    <label className="grid gap-1 text-caption">{t($ => $.answer_reason)}<Input value={reason} maxLength={4000} disabled={pending} onChange={event => setReason(event.target.value)} /></label>
    <fieldset className="grid min-w-0 gap-2" disabled={pending}><legend className="mb-2 text-caption">{t($ => $.extraction_evidence)}</legend>{extraction.sources.filter(source => /^[a-f0-9]{64}$/.test(source.sha256)).map(source => {
      const ref = `${source.materialId}@${source.revision}#${source.sha256}`;
      return <label key={ref} className="flex min-w-0 items-start gap-2 text-caption"><Checkbox checked={evidence.includes(ref)} onCheckedChange={checked => setEvidence(old => checked ? [...old, ref] : old.filter(item => item !== ref))} /><span className="min-w-0 break-all">{ref}</span></label>;
    })}</fieldset>
    {humanReview && <label className="flex min-w-0 items-start gap-2 text-caption"><Checkbox checked={confirmed} disabled={pending} onCheckedChange={value => setConfirmed(value === true)} /><span>{t($ => $.extraction_confirm_content)}</span></label>}
    {invalid && <p role="alert" className="text-caption text-destructive">{t($ => $.answer_json_error)}</p>}
    <Button type="submit" size="sm" className="justify-self-start" disabled={!reason.trim() || !evidence.length || humanReview && !confirmed || pending || card.inputDigest !== extraction.inputDigest} aria-busy={pending}>{pending && <Loader2 className="size-3.5 animate-spin" />}{humanReview ? t($ => $.extraction_confirm_step) : t($ => $.submit_answer)}</Button>
  </form>;
}
