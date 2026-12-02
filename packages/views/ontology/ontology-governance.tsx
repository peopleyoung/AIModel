"use client";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { memberListOptions } from "@multica/core/workspace/queries";
import { ontologyKeys, ontologyPublicationLibraryOptions, stageReviewPoliciesOptions, stageCheckpoints, type StageReviewPolicy } from "@multica/core/ontology";
import type { MemberWithUser } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import { OntologyVersionHistory } from "./ontology-publication-panel";

export function OntologyGovernance({ wsId }: { wsId: string }) {
 const { t } = useT("ontology");
 const [cursors, setCursors] = useState([""]); const [selected, setSelected] = useState("");
 const library = useQuery(ontologyPublicationLibraryOptions(wsId, cursors.at(-1)));
 const policies = useQuery(stageReviewPoliciesOptions(wsId));
 const members = useQuery(memberListOptions(wsId));
 return <div className="grid min-w-0 gap-4 border-t p-4 md:p-6">
  <details className="min-w-0 rounded-md border p-3"><summary className="cursor-pointer text-heading-sm">{t($ => $.publication.responsibilities)}</summary><p className="my-2 text-caption text-muted-foreground">{t($ => $.publication.responsibilities_help)}</p>
   {(policies.isError || members.isError) && <p role="alert">{t($ => $.publication.error)}</p>}
   {policies.data && !policies.data.canManage && <p>{t($ => $.publication.readonly)}</p>}
   <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">{stageCheckpoints.map(checkpoint => {
    const policy = policies.data?.items.find(item => item.checkpoint === checkpoint);
    return policy && members.data ? <ReviewerAssignment key={`${checkpoint}:${policy.revision}`} wsId={wsId} policy={policy} members={members.data} canManage={policies.data?.canManage === true && !policies.isError && !members.isError} /> : <p key={checkpoint}>{checkpoint} · {t($ => $.publication.waiting)}</p>;
   })}</div>
  </details>
  <section aria-label={t($ => $.publication.library)} className="grid min-w-0 gap-3"><h3 className="text-heading-sm">{t($ => $.publication.library)}</h3>
   {library.isPending ? <p role="status">{t($ => $.loading)}</p> : library.isError ? <p role="alert">{t($ => $.publication.error)}</p> : library.data.items.length === 0 ? <p>{t($ => $.publication.empty)}</p> : <ul className="grid gap-2">{library.data.items.map(item => <li key={item.extractionId} className="min-w-0 break-words"><Button type="button" variant="outline" size="sm" className="h-auto max-w-full whitespace-normal text-left" aria-pressed={selected === item.extractionId} onClick={() => setSelected(item.extractionId)}>{item.name || item.extractionId} · {t($ => $.publication.version)} {item.version}</Button> · {t($ => $.publication.states[item.reviewState])}</li>)}</ul>}
   <div className="flex flex-wrap gap-2"><Button type="button" variant="outline" size="sm" onClick={() => { void library.refetch(); }}>{t($ => $.publication.refresh_library)}</Button>{(cursors.length > 1 || !!library.data?.nextBefore) && <><Button type="button" variant="outline" size="sm" disabled={cursors.length === 1} onClick={() => { setSelected(""); setCursors(v => v.slice(0, -1)); }}>{t($ => $.previous_page)}</Button><Button type="button" variant="outline" size="sm" disabled={!library.data?.nextBefore} onClick={() => { if (library.data?.nextBefore) { setSelected(""); setCursors(v => [...v, library.data.nextBefore]); } }}>{t($ => $.next_page)}</Button></>}</div>
   {selected && <OntologyVersionHistory key={selected} wsId={wsId} extractionId={selected} />}
  </section>
 </div>;
}
function ReviewerAssignment({ wsId, policy, members, canManage }: { wsId: string; policy: StageReviewPolicy; members: MemberWithUser[]; canManage: boolean }) {
 const { t } = useT("ontology"); const client = useQueryClient(); const [ids, setIds] = useState(policy.reviewerIds);
 const save = useMutation({ mutationFn: async () => { const result = await api.setStageReviewPolicy(wsId, policy.checkpoint, policy.revision, ids); if (!result) throw new Error("Invalid reviewer response"); return result; }, onSuccess: () => { void client.invalidateQueries({ queryKey: ontologyKeys.all(wsId) }); } });
 return <fieldset className="grid content-start gap-2 rounded-md border p-3" disabled={!canManage || save.isPending}><legend className="px-1 font-medium">{policy.checkpoint}</legend>
  {!policy.eligibleIds.length && <p className="text-caption">{t($ => $.publication.no_reviewers)}</p>}
  {members.map(member => <label key={member.user_id} className="flex min-w-0 items-start gap-2 text-body"><input type="checkbox" checked={ids.includes(member.user_id)} onChange={event => setIds(previous => event.target.checked ? [...previous, member.user_id] : previous.filter(id => id !== member.user_id))} /><span className="break-words">{member.name} · {member.email}</span></label>)}
  {policy.reviewerIds.filter(id => !members.some(member => member.user_id === id)).map(id => <p key={id} className="break-all text-caption">{id} · {t($ => $.publication.no_reviewers)}</p>)}
  {canManage && <Button type="button" size="sm" variant="outline" className="justify-self-start" disabled={save.isPending || JSON.stringify(ids) === JSON.stringify(policy.reviewerIds)} aria-busy={save.isPending} onClick={() => save.mutate()}>{t($ => $.publication.save_reviewers)}</Button>}
  {save.isError && <p role="alert">{t($ => $.publication.error)}</p>}
 </fieldset>;
}
