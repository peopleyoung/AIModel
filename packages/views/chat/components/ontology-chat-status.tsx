"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "@multica/core/api";
import { ontologyExtractionOptions, ontologyKeys } from "@multica/core/ontology";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";

export function OntologyChatStatus({
  wsId, extractionId, canReply, busy, onContinue,
}: {
  wsId: string;
  extractionId?: string | null;
  canReply: boolean;
  busy: boolean;
  onContinue: () => Promise<boolean>;
}) {
  const { t } = useT("ontology");
  const paths = useWorkspacePaths();
  const client = useQueryClient();
  const query = useQuery(ontologyExtractionOptions(wsId, extractionId ?? "", true));
  const extraction = query.data;
  const card = extraction?.cards[0];
  const proposal = extraction?.state === "waiting_for_answer" && card?.kind === "human_review" &&
    extraction.reviewProposal?.decision.cardId === card.id &&
    extraction.reviewProposal.decision.revision === card.revision ? extraction.reviewProposal : null;
  const confirm = useMutation({
    mutationFn: async ({ id, proposalId }: { id: string; proposalId: string }) => {
      const result = await api.confirmOntologyChatReview(wsId, id, proposalId);
      if (!result) throw new Error("Invalid ontology review response");
      return result;
    },
    onSettled: () => client.invalidateQueries({ queryKey: ontologyKeys.all(wsId) }),
  });
  const advance = useMutation({ mutationFn: onContinue });
  const inProgress = extraction && ["queued", "running", "cancel_requested"].includes(extraction.state);
  const blocked = extraction && ["blocked", "failed", "unknown"].includes(extraction.state);

  return (
    <section aria-label={t($ => $.chat.title)} className="mx-4 mb-2 grid shrink-0 gap-2 rounded-lg border px-3 py-2 text-caption md:mx-6">
      {!extractionId ? (
        <p className="text-muted-foreground">{t($ => $.chat.upload_help)}</p>
      ) : query.isError ? (
        <p role="alert" className="text-destructive">{t($ => $.extraction_unavailable_error)}</p>
      ) : !extraction || inProgress ? (
        <p role="status">{t($ => $.chat.processing)}</p>
      ) : extraction.state === "candidate_ready" ? (
        <AppLink className="w-fit font-medium underline" href={`${paths.ontology()}?candidate=${encodeURIComponent(extraction.id)}`}>
          {t($ => $.chat.review_candidate)}
        </AppLink>
      ) : proposal ? (
        <>
          <p className="max-h-24 overflow-auto whitespace-pre-wrap break-words">{proposal.decision.reason}</p>
          <div className="flex flex-wrap items-center gap-2">
            {canReply && <Button
              type="button" size="sm" disabled={busy || confirm.isPending} aria-busy={confirm.isPending}
              onClick={() => confirm.mutate({ id: extraction.id, proposalId: proposal.id })}
            >{t($ => $.chat.confirm_review)}</Button>}
            <details className="min-w-0">
              <summary className="cursor-pointer">{t($ => $.chat.review_details)}</summary>
              <pre className="max-h-36 max-w-full overflow-auto whitespace-pre-wrap break-all">{JSON.stringify(proposal.decision.answer, null, 2)}</pre>
            </details>
          </div>
        </>
      ) : (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p role="status">{blocked
            ? extraction.errorCode === "embedding_not_configured" ? t($ => $.extraction_embedding_help) : t($ => $.chat.blocked)
            : extraction.state === "cancelled" ? t($ => $.extraction_states.cancelled) : t($ => $.chat.waiting)}</p>
          {canReply && !blocked && extraction.state !== "cancelled" && (
            <Button type="button" variant="outline" size="sm" disabled={busy || advance.isPending}
              aria-busy={advance.isPending} onClick={() => advance.mutate()}>
              {t($ => $.chat.continue)}
            </Button>
          )}
          {blocked && <AppLink className="underline" href={`${paths.ontology()}?extraction=${encodeURIComponent(extraction.id)}`}>{t($ => $.extraction_diagnostics)}</AppLink>}
        </div>
      )}
      {confirm.isError && <p role="alert" className="text-destructive">{confirm.error instanceof ApiError && confirm.error.status === 409
        ? t($ => $.extraction_conflict_error)
        : t($ => $.extraction_error)}</p>}
    </section>
  );
}
