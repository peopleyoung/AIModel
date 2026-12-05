"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { parseWithFallback } from "@multica/core/api/schema";
import { ontologyEvidenceSchema, ontologyTaskCardsSchema, type OntologyExtraction, type OntologyTaskCards } from "@multica/core/api/ontology-schema";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import { agentOntologyKey } from "./agent-ontology";
import { ChatAnnotation } from "./chat-annotation";

const materialTypes = ["table", "contract", "sample", "process"] as const;
const manualActions = ["confirm_words", "confirm_elements", "correct_element", "human_answer"] as const;

export function ChatOntology({ workspaceId, sessionId, agentId, projectId, running }: {
  workspaceId: string; sessionId: string; agentId: string; projectId?: string | null; running: boolean;
}) {
  const { t } = useT("chat");
  const configuration = useQuery({
    queryKey: agentOntologyKey(workspaceId, agentId),
    queryFn: () => api.getAgentOntology(agentId),
    enabled: Boolean(workspaceId && agentId),
  });
  const enabled = configuration.data?.extraction_enabled === true;
  const annotation = !!projectId && configuration.data?.binding.project_id === projectId;
  const [expanded, setExpanded] = useState(false);
  const key = ["ontology", workspaceId, "chat", sessionId];
  const extraction = useQuery({
    queryKey: key,
    queryFn: () => api.getChatOntology(sessionId),
    enabled,
    refetchInterval: running ? 2500 : false,
  });
  const stage = extraction.data?.stage;
  if (!enabled && !annotation) return null;
  return (
    <section className="min-w-0 border-t px-3 py-2" aria-label={t(($) => $.ontology.title)}>
      <Button type="button" variant="ghost" aria-expanded={expanded} onClick={() => {
        setExpanded(!expanded);
        if (!expanded && enabled) void extraction.refetch();
      }}>
        {enabled ? t(($) => $.ontology.title) : t(($) => $.ontology.annotation)}
        {stage && <> · {t(($) => $.ontology.stages[stage])}</>}
      </Button>
      {expanded && (
        <div className="max-h-[42vh] space-y-4 overflow-y-auto pt-2">
          {enabled && !extraction.data && !extraction.isError && <p className="text-caption text-muted-foreground">{t(($) => $.ontology.start)}</p>}
          {extraction.isError && <p role="alert" className="text-caption text-destructive">{extraction.error.message}</p>}
          {extraction.data && (
            <ExtractionReview
              key={extraction.data.id}
              row={extraction.data}
              sessionId={sessionId}
              workspaceId={workspaceId}
            />
          )}
          {annotation && <ChatAnnotation workspaceId={workspaceId} sessionId={sessionId} />}
        </div>
      )}
    </section>
  );
}

function ExtractionReview({ row, sessionId, workspaceId }: { row: OntologyExtraction; sessionId: string; workspaceId: string }) {
  const { t } = useT("chat");
  const client = useQueryClient();
  const [gaps, setGaps] = useState<string[]>([]);
  const [operation, setOperation] = useState<(typeof manualActions)[number]>("confirm_elements");
  const [source, setSource] = useState("");
  const [invalid, setInvalid] = useState(false);
  const [file, setFile] = useState("");
  const [segment, setSegment] = useState("");
  const [selectedTask, setSelectedTask] = useState("");
  const [reason, setReason] = useState("");
  const reviewing = row.stage === "building" || row.stage === "candidate";
  const cards = useQuery({
    queryKey: ["ontology", workspaceId, "chat", sessionId, row.revision, "cards"],
    enabled: reviewing,
    queryFn: async () => {
      const { result } = await api.updateChatOntology(sessionId, {
        action: "tasks", revision: row.revision, arguments: { include_manual: true },
      });
      const parsed = parseWithFallback<OntologyTaskCards | null>(result, ontologyTaskCardsSchema, null, {
        endpoint: "/api/chat/sessions/:sessionId/ontology (tasks)",
      });
      if (!parsed || result?.ok === false) throw new Error(t(($) => $.ontology.cards_load_failed));
      return parsed;
    },
  });
  const evidence = useQuery({
    queryKey: ["ontology", workspaceId, "chat", sessionId, row.revision, "evidence", segment],
    enabled: Boolean(segment),
    queryFn: async () => ontologyEvidenceSchema.parse((await api.updateChatOntology(sessionId, {
      action: "evidence", revision: row.revision, arguments: { segment_id: segment },
    })).result),
    retry: false,
  });
  const change = useMutation({
    mutationFn: (input: { action: string; arguments?: Record<string, unknown> }) =>
      api.updateChatOntology(sessionId, { ...input, revision: row.revision }),
    onSuccess: ({ extraction }) => {
      client.setQueryData(["ontology", workspaceId, "chat", sessionId], extraction);
    },
  });
  const engineError = typeof row.result.error === "string" ? row.result.error : undefined;
  const validationErrors = Array.isArray(row.result.validation_errors)
    ? row.result.validation_errors.filter((item): item is string => typeof item === "string")
    : [];
  const files = Object.keys(row.candidate ?? {});
  const selected = files.includes(file) ? file : files[0];
  const citations = [...new Set(row.candidate?.[selected ?? ""]?.match(/MAT-[\p{L}\p{N}_-]+#P[0-9]+/gu) ?? [])];
  const humanCard = cards.data?.asks_human.find((card) => card.task_id === selectedTask);
  return (
    <div className="space-y-3">
      <ul className="text-caption text-muted-foreground">
        {row.materials.map((material, index) => (
          <li key={`${material.attachment_id}-${index}`} className="break-words">
            {material.filename}
            {material.start_line && <> · {t(($) => $.ontology.lines, { start: material.start_line, end: material.end_line })}</>}
          </li>
        ))}
      </ul>
      {engineError && <p role="alert" className="break-words text-caption text-destructive">{engineError}</p>}
      {validationErrors.length > 0 && (
        <ul className="list-disc space-y-1 break-words pl-5 text-caption text-destructive">
          {validationErrors.map((message, index) => <li key={index}>{message}</li>)}
        </ul>
      )}
      {change.error && <p role="alert" className="text-caption text-destructive">{change.error.message}</p>}
      {cards.error && <p role="alert" className="text-caption text-destructive">{cards.error.message}</p>}
      {cards.data?.manual_cards && <ManualCardReview cards={cards.data.manual_cards} />}
      {row.stage !== "published" && row.stage !== "unknown" && (
        <details className="space-y-2">
          <summary className="cursor-pointer text-label">{t(($) => $.ontology.restart_embedding)}</summary>
          <p className="text-caption">{t(($) => $.ontology.restart_embedding_help)}</p>
          <Button type="button" variant="outline" disabled={change.isPending} onClick={() => change.mutate({ action: "restart_embedding" })}>
            {t(($) => $.ontology.restart_embedding)}
          </Button>
        </details>
      )}
      {row.stage === "preparing" && (
        <Button type="button" variant="outline" disabled={change.isPending} onClick={() => change.mutate({ action: "prepare" })}>
          {t(($) => $.ontology.prepare)}
        </Button>
      )}
      {row.stage === "materials_review" && (
        <fieldset className="space-y-2" disabled={change.isPending}>
          <legend className="text-label">{t(($) => $.ontology.missing_material)}</legend>
          <div className="flex flex-wrap gap-3">
            {materialTypes.map((type) => (
              <label key={type} className="flex gap-2 text-caption">
                <input type="checkbox" checked={gaps.includes(type)} onChange={(event) =>
                  setGaps(event.target.checked ? [...gaps, type] : gaps.filter((item) => item !== type))
                } />
                {t(($) => $.ontology.material_types[type])}
              </label>
            ))}
          </div>
          <Button type="button" onClick={() => change.mutate({ action: "confirm_materials", arguments: { gaps } })}>
            {t(($) => $.ontology.confirm_materials)}
          </Button>
        </fieldset>
      )}
      {reviewing && (
        <details className="space-y-2">
          <summary className="cursor-pointer text-label">{t(($) => $.ontology.decisions)}</summary>
          {cards.data?.manual_cards === undefined && cards.data?.pending?.high_signal.map((card) => (
            <p key={card.card_id} className="text-caption">{card.question}</p>
          ))}
          <label className="block space-y-1 text-label">
            {t(($) => $.ontology.decision)}
            <select className="ml-2 rounded-md border bg-background p-1" value={operation} onChange={(event) => {
              const found = manualActions.find((item) => item === event.target.value);
              if (found) {
                setOperation(found);
                setSource("");
              }
            }}>
              {manualActions.map((action) => <option key={action} value={action}>{t(($) => $.ontology.actions[action])}</option>)}
            </select>
          </label>
          {operation === "human_answer" && (
            <>
              <label className="block text-label">
                {t(($) => $.ontology.human_card)}
                <select className="ml-2 rounded-md border bg-background p-1" value={selectedTask} onChange={(event) => {
                  setSelectedTask(event.target.value);
                  setSource("");
                  setReason("");
                }}>
                  <option value="">{t(($) => $.ontology.choose_card)}</option>
                  {cards.data?.asks_human.map((card) => (
                    <option key={card.task_id} value={card.task_id}>{card.why || card.task_id}</option>
                  ))}
                </select>
              </label>
              {humanCard && (
                <>
                  <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-words rounded-md border p-2 text-caption">{humanCard.prompt}</pre>
                  <label className="block text-label">
                    {t(($) => $.ontology.reason)}
                    <input className="ml-2 rounded-md border bg-background p-1" value={reason} onChange={(event) => setReason(event.target.value)} />
                  </label>
                </>
              )}
            </>
          )}
          <textarea
            aria-label={t(($) => $.ontology.decision_data)}
            className="w-full rounded-md border bg-background p-2 font-mono text-caption"
            placeholder={humanCard?.expect || decisionExamples[operation]}
            value={source}
            onChange={(event) => { setSource(event.target.value); setInvalid(false); }}
          />
          {invalid && <p role="alert" className="text-caption text-destructive">{t(($) => $.ontology.invalid_json)}</p>}
          <Button type="button" variant="outline" disabled={!source.trim() || change.isPending ||
            (operation === "human_answer" && (!humanCard || !reason.trim()))} onClick={() => {
            let value: unknown;
            try {
              value = JSON.parse(source);
              if (!value || typeof value !== "object" || (operation !== "human_answer" && Array.isArray(value))) throw new Error();
            } catch {
              setInvalid(true);
              return;
            }
            const args = operation === "human_answer"
              ? { task_id: humanCard?.task_id, result: value, reason }
              : value as Record<string, unknown>;
            change.mutate({ action: operation, arguments: args });
          }}>{t(($) => $.ontology.record_decision)}</Button>
        </details>
      )}
      {selected && (
        <div className="space-y-2">
          <label className="block text-label">
            {t(($) => $.ontology.candidate)}
            <select className="ml-2 max-w-full rounded-md border bg-background p-1" value={selected} onChange={(event) => {
              setFile(event.target.value);
              setSegment("");
            }}>
              {files.map((name) => <option key={name}>{name}</option>)}
            </select>
          </label>
          <pre className="max-h-48 overflow-auto rounded-md border p-2 text-caption">{row.candidate?.[selected]}</pre>
          {citations.length > 0 && <label className="block text-label">
            {t(($) => $.ontology.source_excerpt)}
            <select className="ml-2 max-w-full rounded-md border bg-background p-1" value={segment} onChange={(event) => setSegment(event.target.value)}>
              <option value="">{t(($) => $.ontology.choose_excerpt)}</option>
              {citations.map((id) => <option key={id}>{id}</option>)}
            </select>
          </label>}
          {evidence.data && <blockquote className="border-l-2 pl-2 text-caption">
            {evidence.data.filename} {evidence.data.start_line && t(($) => $.ontology.lines, {
              start: evidence.data.start_line, end: evidence.data.end_line ?? evidence.data.start_line,
            })}
            <p className="whitespace-pre-wrap">{evidence.data.text}</p>
          </blockquote>}
          {evidence.error && <p role="alert" className="text-caption text-destructive">{evidence.error.message}</p>}
          {row.stage === "candidate" && (
            <Button type="button" disabled={change.isPending} onClick={() => change.mutate({ action: "publish" })}>{t(($) => $.ontology.publish)}</Button>
          )}
        </div>
      )}
    </div>
  );
}

function ManualCardReview({ cards }: { cards: NonNullable<OntologyTaskCards["manual_cards"]> }) {
  const { t } = useT("chat");
  const [selectedId, setSelectedId] = useState("");
  const selected = cards.find((card) => card.card_id === selectedId) ?? cards[0];
  if (!selected) return null;

  return (
    <div className="space-y-2 rounded-md border p-2">
      <label className="block space-y-1 text-label">
        <span>{t(($) => $.ontology.manual_review, { count: cards.length })}</span>
        <select
          className="w-full min-w-0 rounded-md border bg-background p-1"
          value={selected.card_id}
          onChange={(event) => setSelectedId(event.target.value)}
        >
          {cards.map((card) => (
            <option key={card.card_id} value={card.card_id}>
              {card.target ? `${card.target} · ${card.question}` : card.question}
            </option>
          ))}
        </select>
      </label>
      <p className="whitespace-pre-wrap break-words text-body">{selected.question}</p>
      <dl className="space-y-1 break-words text-caption">
        {selected.proposed_parent && <div>
          <dt className="font-medium">{t(($) => $.ontology.proposed_parent)}</dt>
          <dd>{selected.proposed_parent}</dd>
        </div>}
        {selected.reason && <div>
          <dt className="font-medium">{t(($) => $.ontology.reason)}</dt>
          <dd className="whitespace-pre-wrap">{selected.reason}</dd>
        </div>}
        {selected.source && <div>
          <dt className="font-medium">{t(($) => $.ontology.decision_source)}</dt>
          <dd>{selected.source}</dd>
        </div>}
        {selected.options.length > 0 && <div>
          <dt className="font-medium">{t(($) => $.ontology.decision_options)}</dt>
          <dd><ul className="list-disc pl-4">{selected.options.map((option, index) => <li key={`${index}-${option}`}>{option}</li>)}</ul></dd>
        </div>}
        {selected.recommended_default && <div>
          <dt className="font-medium">{t(($) => $.ontology.decision_recommendation)}</dt>
          <dd>{selected.recommended_default}</dd>
        </div>}
      </dl>
    </div>
  );
}

const decisionExamples = {
  confirm_words: '{"words":["..."],"approve":true}',
  confirm_elements: '{"kind":"object","names":["..."],"approve":true}',
  correct_element: '{"kind":"object","name":"...","fields":{"en_name":"..."}}',
  human_answer: '{"task_id":"...","result":{},"reason":"..."}',
};
