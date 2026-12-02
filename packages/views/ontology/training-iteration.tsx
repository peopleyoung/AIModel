"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { trainingIterationAreas, trainingIterationHistoryOptions, trainingProcessKeys, type TrainingIteration,
  type TrainingIterationArea, type TrainingIterationInput, type TrainingRunAcceptance } from "@multica/core/ontology";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { useOperationToken } from "./use-operation-token";

const objectiveFields = ["goal", "scope", "successCriteria", "evaluationProtocol"] as const;

export function TrainingIterationProposal({ data, disabled }: { data: TrainingRunAcceptance; disabled: boolean }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const history = useQuery({ ...trainingIterationHistoryOptions(data.workspaceId, data.processId), enabled: data.canProposeIteration });
  const [drafting, setDrafting] = useState(false);
  const review = data.reviews[0];
  const event = review?.events.at(-1);
  if (!data.canProposeIteration || !history.isSuccess || history.data.confirmed || !review || event?.state !== "returned") return null;
  return <div className="grid gap-2">
    <Button type="button" size="sm" className="w-fit" variant="outline" aria-expanded={drafting}
      disabled={disabled || history.isFetching} onClick={() => setDrafting(value => !value)}>{t($ => $.iteration.propose)}</Button>
    {drafting && <IterationForm key={review.id} wsId={data.workspaceId} processId={data.processId} runId={data.runId} review={review}
      disabled={disabled || history.isFetching} onSaved={() => {
        setDrafting(false);
        void client.invalidateQueries({ queryKey: trainingProcessKeys.all(data.workspaceId) });
      }} />}
  </div>;
}

function IterationForm({ wsId, processId, runId, review, disabled, onSaved }: {
  wsId: string; processId: string; runId: string; review: TrainingRunAcceptance["reviews"][number]; disabled: boolean; onSaved: () => void;
}) {
  const { t } = useT("ontology");
  const token = useOperationToken();
  const [name, setName] = useState("");
  const [rationale, setRationale] = useState("");
  const [areas, setAreas] = useState<TrainingIterationArea[]>([]);
  const [objective, setObjective] = useState(review.evidence.objective);
  const [replaceTest, setReplaceTest] = useState(false);
  const [testRevision, setTestRevision] = useState<NonNullable<TrainingIterationInput["testRevision"]>>({
    dataset: { versionId: "", manifestDigest: "" }, split: "test", source: "",
  });
  const changesObjective = areas.includes("objective");
  const changesTest = areas.includes("data") && replaceTest;
  const valid = !!name.trim() && !!rationale.trim() && areas.length > 0 &&
    (!changesObjective || Object.values(objective).every(value => value.trim())) &&
    (!changesTest || (!!testRevision.source.trim() && !!testRevision.dataset.versionId.trim() && /^[a-f0-9]{64}$/.test(testRevision.dataset.manifestDigest)));
  const proposal = useMutation({
    mutationFn: () => {
      const event = review.events.at(-1);
      if (!event || event.state !== "returned" || event.origin !== "human") throw new Error("Missing G4 return");
      const input = { name, rationale, areas, evidenceDigest: review.contentDigest, returnEvent: event.sequence,
        objective: changesObjective ? {
          ...objective, evaluationProtocol: changesTest ? objective.evaluationProtocol : review.evidence.objective.evaluationProtocol,
        } : undefined, testRevision: changesTest ? testRevision : undefined };
      return api.proposeTrainingIteration(wsId, processId, runId, review.id, { ...input, clientToken: token(input) });
    },
    onSuccess: onSaved,
  });
  return <form onSubmit={event => { event.preventDefault(); if (valid && !disabled) proposal.mutate(); }} className="grid gap-2 rounded-md border p-3">
    <fieldset disabled={disabled || proposal.isPending} className="grid min-w-0 gap-2">
      <label className="grid gap-1">{t($ => $.training.name)}<Input required maxLength={160} value={name} onChange={event => setName(event.target.value)} /></label>
      <fieldset className="grid gap-1">
        <legend>{t($ => $.iteration.areas_label)}</legend>
        {trainingIterationAreas.map(area => <label key={area} className="flex gap-2">
          <input type="checkbox" checked={areas.includes(area)} onChange={event => setAreas(previous =>
            event.target.checked ? [...previous, area] : previous.filter(value => value !== area))} />
          {t($ => $.iteration.areas[area])}
        </label>)}
      </fieldset>
      <label className="grid gap-1">{t($ => $.iteration.rationale)}<Textarea required maxLength={4000} value={rationale} onChange={event => setRationale(event.target.value)} /></label>
      {areas.includes("data") && <label className="flex gap-2"><input type="checkbox" checked={replaceTest}
        onChange={event => setReplaceTest(event.target.checked)} />{t($ => $.iteration.replace_test)}</label>}
      {changesTest && <fieldset className="grid gap-1">
        <p>{t($ => $.iteration.test_not_comparable)}</p>
        <label className="grid gap-1">{t($ => $.iteration.test_version)}<Input required value={testRevision.dataset.versionId}
          onChange={event => setTestRevision({ ...testRevision, dataset: { ...testRevision.dataset, versionId: event.target.value } })} /></label>
        <label className="grid gap-1">{t($ => $.iteration.test_manifest)}<Input required maxLength={64} value={testRevision.dataset.manifestDigest}
          onChange={event => setTestRevision({ ...testRevision, dataset: { ...testRevision.dataset, manifestDigest: event.target.value } })} /></label>
        <label className="grid gap-1">{t($ => $.iteration.test_split)}<select className="w-fit rounded-md border bg-background p-2"
          value={testRevision.split} onChange={event => setTestRevision({ ...testRevision, split: event.target.value === "validation" ? "validation" : "test" })}>
          <option value="test">{t($ => $.iteration.test)}</option><option value="validation">{t($ => $.iteration.validation)}</option>
        </select></label>
        <label className="grid gap-1">{t($ => $.iteration.test_source)}<Textarea required maxLength={2000} value={testRevision.source}
          onChange={event => setTestRevision({ ...testRevision, source: event.target.value })} /></label>
      </fieldset>}
      {changesObjective && objectiveFields.filter(field => field !== "evaluationProtocol" || changesTest).map(field => <label key={field} className="grid gap-1">
        {t($ => $.training.fields[field])}<Textarea required maxLength={field === "evaluationProtocol" ? 2000 : 8000}
          value={objective[field]} onChange={event => setObjective({ ...objective, [field]: event.target.value })} />
      </label>)}
      {areas.includes("ontology") && <p>{t($ => $.iteration.ontology_g0)}</p>}
      <Button type="submit" size="sm" className="w-fit" disabled={!valid || proposal.isPending} aria-busy={proposal.isPending}>
        {t($ => $.iteration.submit)}
      </Button>
    </fieldset>
    {proposal.isError && <p role="alert">{t($ => $.iteration.error)}</p>}
  </form>;
}

export function TrainingIterationHistoryPanel({ wsId, processId, openProcess }: { wsId: string; processId: string; openProcess: (id: string) => void }) {
  const { t } = useT("ontology");
  const [cursors, setCursors] = useState([""]);
  const query = useQuery(trainingIterationHistoryOptions(wsId, processId, cursors.at(-1)));
  const page = query.data;
  if (!page?.incoming && !page?.confirmed && !page?.items.length) return null;
  const items = page.confirmed && !page.items.some(item => item.id === page.confirmed?.id) ? [page.confirmed, ...page.items] : page.items;
  return <section aria-label={t($ => $.iteration.history)} className="grid min-w-0 gap-3 rounded-md border p-3">
    <h4 className="font-medium">{t($ => $.iteration.history)}</h4>
    {page.incoming && <IterationCard item={page.incoming} wsId={wsId} canConfirm={false} relatedId={page.incoming.processId} openProcess={openProcess} />}
    {items.map(item => <IterationCard key={item.id} item={item} wsId={wsId} canConfirm={page.canConfirm && !query.isFetching}
      relatedId={item.successorId ?? undefined} openProcess={openProcess} />)}
    {(cursors.length > 1 || page.nextBefore) && <div className="flex flex-wrap gap-2">
      <Button type="button" size="sm" variant="outline" disabled={cursors.length === 1} onClick={() => setCursors(value => value.slice(0, -1))}>{t($ => $.previous_page)}</Button>
      <Button type="button" size="sm" variant="outline" disabled={!page.nextBefore} onClick={() => setCursors(value => [...value, page.nextBefore])}>{t($ => $.next_page)}</Button>
    </div>}
  </section>;
}

function IterationCard({ wsId, item, canConfirm, relatedId, openProcess }: {
  wsId: string; item: TrainingIteration; canConfirm: boolean; relatedId?: string; openProcess: (id: string) => void;
}) {
  const { t } = useT("ontology");
  const paths = useWorkspacePaths();
  const client = useQueryClient();
  const token = useOperationToken();
  const [acknowledged, setAcknowledged] = useState(false);
  const confirm = useMutation({
    mutationFn: () => {
      const input = { proposalDigest: item.proposalDigest };
      return api.confirmTrainingIteration(wsId, item.processId, item.id, { ...input, clientToken: token(input) });
    },
    onSuccess: () => client.invalidateQueries({ queryKey: trainingProcessKeys.all(wsId) }),
  });
  const evidence = item.evidence;
  return <article className="grid min-w-0 gap-2 rounded-md bg-muted/30 p-2">
    <h5 className="break-words font-medium">{item.name}</h5>
    <p className="text-caption">{item.areas.map(area => t($ => $.iteration.areas[area])).join(" · ")}</p>
    <dl className="grid min-w-0 gap-1 text-caption">
      <div><dt>{t($ => $.iteration.rationale)}</dt><dd className="whitespace-pre-wrap break-words">{item.rationale}</dd></div>
      {item.feedback ? <div><dt>{t($ => $.feedback.title)}</dt><dd className="break-all">{item.feedback.id} · {item.feedback.deploymentId}</dd></div>
        : <div><dt>{t($ => $.iteration.return_reason)}</dt><dd className="whitespace-pre-wrap break-words">{item.returnEvent.reason}</dd></div>}
      <div><dt>{t($ => $.acceptance.candidate)}</dt><dd><AppLink className="break-all underline"
        href={paths.assetDetail(evidence.assetId, evidence.modelVersionId)}>{evidence.modelVersionId}</AppLink></dd></div>
      <div><dt>{t($ => $.acceptance.fixed_test)}</dt><dd><AppLink className="break-all underline"
        href={paths.assetDetail(item.testBasis.assetId, item.testBasis.dataset.versionId)}>{item.testBasis.dataset.versionId}</AppLink> · {item.testBasis.split}</dd></div>
      {item.testRevised && <div><dt>{t($ => $.iteration.test_source)}</dt><dd className="break-words">{item.testSource} · {t($ => $.iteration.test_not_comparable)}</dd>
        <dd><AppLink className="break-all underline" href={paths.assetDetail(item.originalTest.assetId, item.originalTest.dataset.versionId)}>
          {t($ => $.iteration.original_test)} · {item.originalTest.dataset.versionId}</AppLink></dd></div>}
      {objectiveFields.map(field => <div key={field}><dt>{t($ => $.training.fields[field])}</dt>
        <dd className="whitespace-pre-wrap break-words">{item.objective[field]}</dd></div>)}
    </dl>
    {relatedId && <Button type="button" size="sm" className="w-fit" variant="outline" onClick={() => openProcess(relatedId)}>
      {relatedId === item.processId ? t($ => $.iteration.open_prior) : t($ => $.iteration.open_successor)}
    </Button>}
    {canConfirm && !item.successorId && !item.areas.includes("unknown") && <div className="grid gap-2">
      <label className="flex items-start gap-2"><input type="checkbox" checked={acknowledged} onChange={event => setAcknowledged(event.target.checked)} />
        {t($ => $.iteration.impact)}
      </label>
      <Button type="button" size="sm" className="w-fit" disabled={!acknowledged || confirm.isPending}
        aria-busy={confirm.isPending} onClick={() => confirm.mutate()}>{t($ => $.iteration.confirm)}</Button>
    </div>}
    {confirm.isError && <p role="alert">{t($ => $.iteration.error)}</p>}
  </article>;
}
