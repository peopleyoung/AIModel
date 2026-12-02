"use client";

import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { agentListOptions, squadListOptions } from "@multica/core/workspace/queries";
import {
  ontologyKeys, ontologyAssetSearchConnector, ontologyPreannotationDeliveryConnector, ontologyTrainingSubmissionConnector, ontologyDeploymentStatusConnector, ontologyRoleBindingsOptions, ontologyPublicationLibraryOptions, ontologyPublicationOptions,
  type OntologyRoleBinding, type OntologyRoleBindingInput, type OntologyRoleConsumer, type OntologyBehaviorMapping,
} from "@multica/core/ontology";
import { createSafeId } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";
import { OntologyBehaviorScope } from "./ontology-behavior-scope";

export function OntologyRoleBindings({ wsId }: { wsId: string }) {
  const { t } = useT("ontology");
  const bindings = useQuery(ontologyRoleBindingsOptions(wsId));
  const squads = useQuery(squadListOptions(wsId));
  const agents = useQuery(agentListOptions(wsId));
  const [editing, setEditing] = useState<OntologyRoleBinding | "new" | null>(null);
  const client = useQueryClient();
  const revokeOperations = useRef(new Map<string, string>());
  const revoke = useMutation({
    mutationFn: async (binding: OntologyRoleBinding) => {
      const clientToken = revokeOperations.current.get(binding.id) ?? createSafeId();
      revokeOperations.current.set(binding.id, clientToken);
      const result = await api.saveOntologyRoleBinding(wsId, { ...binding.input, state: "revoked", expectedRevision: binding.revision, clientToken });
      if (!result) throw new Error("Invalid revoked binding response");
    },
    onSuccess: async (_result, binding) => {
      await client.invalidateQueries({ queryKey: ontologyKeys.all(wsId) });
      revokeOperations.current.delete(binding.id);
    },
  });
  const canManage = bindings.data?.canManage === true && !bindings.isError;
  return <section aria-label={t($ => $.binding.title)} className="grid min-w-0 gap-3 border-t p-4 md:p-6">
    <div className="flex flex-wrap items-center justify-between gap-2"><h3 className="text-heading-sm">{t($ => $.binding.title)}</h3>
      <div className="flex gap-2"><Button type="button" size="sm" variant="outline" onClick={() => { void bindings.refetch(); }}>{t($ => $.binding.refresh)}</Button>
        {canManage && <Button type="button" size="sm" onClick={() => setEditing("new")}>{t($ => $.binding.configure)}</Button>}</div>
    </div>
    {bindings.isPending ? <p role="status">{t($ => $.loading)}</p> : bindings.isError ? <p role="alert">{t($ => $.binding.error)}</p> : <>
      {!canManage && <p className="text-caption text-muted-foreground">{t($ => $.binding.readonly)}</p>}
      {bindings.data.items.length === 0 ? <p>{t($ => $.binding.empty)}</p> : <ul className="grid gap-3">
        {bindings.data.items.map(binding => <li key={binding.id} className="grid min-w-0 gap-2 rounded-md border p-3">
          <p className="break-words font-medium">{squads.data?.find(s => s.id === binding.squadId)?.name ?? binding.squadId} · {agents.data?.find(a => a.id === binding.agentId)?.name ?? binding.agentId} · {binding.consumer.role}</p>
          <p className="text-caption">{t($ => $.publication.version)} {binding.consumer.version} · {t($ => $.revision)} {binding.revision} · {binding.usable ? t($ => $.binding.active) : t($ => $.binding.blocked)}</p>
          <details><summary className="cursor-pointer">{t($ => $.binding.preview)}</summary><RoleConsumer consumer={binding.consumer} digest={binding.consumerDigest} mappedIds={binding.execution?.behaviors.filter(b => b.executable).map(b => b.behaviorId)} /></details>
          <OntologyBehaviorScope execution={binding.execution} available={binding.usable} elements={binding.consumer.elements} />
          {canManage && <div className="flex flex-wrap gap-2"><Button type="button" size="sm" variant="outline" onClick={() => setEditing(binding)}>{t($ => $.binding.edit)}</Button>
            {binding.state === "active" && <details><summary className="cursor-pointer text-caption">{t($ => $.binding.revoke)}</summary><p className="my-2 text-caption">{t($ => $.binding.revoke_help)}</p><Button type="button" size="sm" variant="destructive" disabled={revoke.isPending} aria-busy={revoke.isPending} onClick={() => revoke.mutate(binding)}>{t($ => $.binding.confirm_revoke)}</Button></details>}</div>}
        </li>)}
      </ul>}
    </>}
    {revoke.isError && <p role="alert">{t($ => $.binding.error)}</p>}
    {canManage && editing && <RoleBindingForm key={editing === "new" ? "new" : editing.id} wsId={wsId} initial={editing === "new" ? undefined : editing} bindings={bindings.data?.items ?? []} onClose={() => setEditing(null)} />}
  </section>;
}

function RoleBindingForm({ wsId, initial, bindings, onClose }: { wsId: string; initial?: OntologyRoleBinding; bindings: OntologyRoleBinding[]; onClose: () => void }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const squads = useQuery(squadListOptions(wsId));
  const agents = useQuery(agentListOptions(wsId));
  const [cursors, setCursors] = useState([""]);
  const library = useQuery(ontologyPublicationLibraryOptions(wsId, cursors.at(-1)));
  const [squadId, setSquadId] = useState(initial?.squadId ?? "");
  const [agentId, setAgentId] = useState(initial?.agentId ?? "");
  const [extractionId, setExtractionId] = useState(initial?.consumer.extractionId ?? "");
  const [version, setVersion] = useState(initial?.consumer.version ?? 1);
  const [role, setRole] = useState(initial?.consumer.role ?? "");
  const [elementIds, setElementIds] = useState(initial?.input.elementIds ?? []);
  const [modules, setModules] = useState(initial?.input.modules ?? []);
  const [behaviorMappings, setBehaviorMappings] = useState<OntologyBehaviorMapping[]>(initial?.input.behaviorMappings ?? []);
  const [operation, setOperation] = useState(() => createSafeId());
  const [selection, setSelection] = useState(0);
  const publication = useQuery(ontologyPublicationOptions(wsId, extractionId, version));
  const members = useQuery({ queryKey: ["workspaces", wsId, "squads", squadId, "binding-members"], queryFn: () => api.listSquadMembers(squadId), enabled: !!squadId });
  const current = bindings.find(b => b.squadId === squadId && b.agentId === agentId);
  const squad = squads.data?.find(s => s.id === squadId);
  const eligible = agents.data?.filter(a => !a.archived_at && (a.id === squad?.leader_id || members.data?.some(m => m.member_type === "agent" && m.member_id === a.id))) ?? [];
  const input: OntologyRoleBindingInput = { squadId, agentId, extractionId, version, contentDigest: publication.data?.contentDigest ?? "", role, behaviorMappings: behaviorMappings.filter(m => elementIds.includes(m.behaviorId) || modules.some(mod => mod.elementIds.includes(m.behaviorId))), elementIds: [...new Set([...elementIds, ...(publication.data?.elements.filter(e => e.section === "rules" || ["aggregates", "masters", "entities"].includes(e.section)).map(e => e.id) ?? [])])], modules, state: "active", expectedRevision: initial?.revision ?? current?.revision ?? 0, clientToken: operation };
  const preview = useMutation({ mutationFn: async (value: { input: OntologyRoleBindingInput; selection: number }) => {
    const result = await api.previewOntologyRoleBinding(wsId, value.input);
    if (!result || !result.compatible) throw new Error("Invalid role preview");
    return { ...result, selection: value.selection };
  } });
  const changed = () => { setOperation(createSafeId()); setSelection(v => v + 1); preview.reset(); save.reset(); };
  const save = useMutation({ mutationFn: async () => {
    const result = await api.saveOntologyRoleBinding(wsId, input);
    if (!result) throw new Error("Invalid saved binding");
    return result;
  }, onSuccess: async () => { await client.invalidateQueries({ queryKey: ontologyKeys.all(wsId) }); onClose(); } });
  const pending = save.isPending || preview.isPending;
  const ready = !!squad && eligible.some(a => a.id === agentId) && !!role.trim() && input.elementIds.length > 0 && publication.data?.valid === true && !publication.isFetching;
  const exactPreview = preview.data?.selection === selection && preview.data?.compatible === true;
  return <form className="grid min-w-0 gap-3 rounded-md border p-3" onSubmit={event => { event.preventDefault(); if (ready && exactPreview) save.mutate(); }}>
    <p className="text-caption text-muted-foreground">{t($ => $.binding.scope_help)}</p>
    <fieldset disabled={pending} className="grid min-w-0 gap-3 sm:grid-cols-2">
      <label className="grid min-w-0 gap-1 text-body">{t($ => $.binding.squad)}<select aria-label={t($ => $.binding.squad)} className="min-w-0 rounded-md border bg-background p-2" value={squadId} disabled={!!initial} onChange={e => { setSquadId(e.target.value); setAgentId(""); changed(); }}><option value="">{t($ => $.binding.choose)}</option>{squads.data?.map(s => <option key={s.id} value={s.id}>{s.name}</option>)}</select></label>
      <label className="grid min-w-0 gap-1 text-body">{t($ => $.binding.agent)}<select aria-label={t($ => $.binding.agent)} className="min-w-0 rounded-md border bg-background p-2" value={agentId} disabled={!!initial || members.isFetching} onChange={e => { setAgentId(e.target.value); changed(); }}><option value="">{t($ => $.binding.choose)}</option>{eligible.map(a => <option key={a.id} value={a.id}>{a.name}</option>)}</select></label>
      <label className="grid min-w-0 gap-1 text-body">{t($ => $.binding.ontology)}<select aria-label={t($ => $.binding.ontology)} className="min-w-0 rounded-md border bg-background p-2" value={extractionId} onChange={e => { const id = e.target.value; setExtractionId(id); setVersion(library.data?.items.find(p => p.extractionId === id)?.version ?? 1); setElementIds([]); setModules([]); setBehaviorMappings([]); changed(); }}><option value="">{t($ => $.binding.choose)}</option>{extractionId && !library.data?.items.some(p => p.extractionId === extractionId) && <option value={extractionId}>{extractionId}</option>}{library.data?.items.map(p => <option key={p.extractionId} value={p.extractionId}>{p.name || p.extractionId}</option>)}</select></label>
      <label className="grid min-w-0 gap-1 text-body">{t($ => $.publication.version)}<Input type="number" min={1} value={version} onChange={e => { const v = Number(e.target.value); if (Number.isSafeInteger(v) && v > 0) { setVersion(v); setElementIds([]); setModules([]); setBehaviorMappings([]); changed(); } }} /></label>
      <label className="grid min-w-0 gap-1 text-body sm:col-span-2">{t($ => $.binding.role)}<Input maxLength={80} value={role} onChange={e => { setRole(e.target.value); changed(); }} /></label>
    </fieldset>
    {(library.data?.nextBefore || cursors.length > 1) && <div className="flex gap-2"><Button type="button" size="sm" variant="outline" disabled={pending || cursors.length === 1} onClick={() => setCursors(v => v.slice(0, -1))}>{t($ => $.previous_page)}</Button><Button type="button" size="sm" variant="outline" disabled={pending || !library.data?.nextBefore} onClick={() => { if (library.data?.nextBefore) setCursors(v => [...v, library.data.nextBefore]); }}>{t($ => $.next_page)}</Button></div>}
    {(squads.isError || agents.isError || members.isError || library.isError || publication.isError) && <p role="alert">{t($ => $.binding.error)}</p>}
    {publication.data && <fieldset disabled={pending || !publication.data.valid || publication.isFetching} className="grid min-w-0 gap-2"><legend className="mb-2 font-medium">{t($ => $.binding.definitions)}</legend>
      <p className="text-caption text-muted-foreground">{t($ => $.binding.common_help)}</p>
      <div className="grid max-h-72 min-w-0 gap-2 overflow-auto sm:grid-cols-2">{publication.data.elements.map(e => {
        const common = e.section === "rules" || ["aggregates", "masters", "entities"].includes(e.section);
        return <label key={e.id} className="flex min-w-0 items-start gap-2 text-body"><input type="checkbox" checked={common || elementIds.includes(e.id)} disabled={common} onChange={event => { setElementIds(ids => event.target.checked ? [...ids, e.id] : ids.filter(id => id !== e.id)); changed(); }} /><span className="min-w-0 break-words">{e.label || e.name}<span className="block break-all text-caption text-muted-foreground">{e.file}</span></span></label>;
      })}</div>
      <fieldset className="grid min-w-0 gap-2"><legend className="mb-2 font-medium">{t($ => $.behavior.configure)}</legend>
        <p className="text-caption">{t($ => $.behavior.write_gap)}</p>
        {publication.data.elements.filter(e => e.section === "behaviors" && input.elementIds.includes(e.id)).map(e => {
          const query = ["query", "查询"].includes(String(e.data.type).toLowerCase()) && (e.data.writes == null || Array.isArray(e.data.writes) && e.data.writes.length === 0);
          return <label key={e.id} className="grid min-w-0 gap-1 text-caption">{t($ => $.behavior.mapping, { name: e.label || e.name })}
          <select aria-label={t($ => $.behavior.mapping, { name: e.label || e.name })} className="min-w-0 rounded-md border bg-background p-2" value={behaviorMappings.find(m => m.behaviorId === e.id)?.connectorVersion ?? ""} onChange={event => { setBehaviorMappings(v => [...v.filter(m => m.behaviorId !== e.id), ...(event.target.value ? [{ behaviorId: e.id, connectorVersion: event.target.value }] : [])]); changed(); }}>
            <option value="">{t($ => $.behavior.unmapped)}</option>{query
              ? <><option value={ontologyAssetSearchConnector}>{t($ => $.behavior.asset_search)}</option><option value={ontologyDeploymentStatusConnector}>{t($ => $.deployment.observe)}</option></>
              : <><option value={ontologyPreannotationDeliveryConnector}>{t($ => $.preannotation.propose)}</option><option value={ontologyTrainingSubmissionConnector}>{t($ => $.plan.submit_connector)}</option></>}
          </select>
        </label>;
        })}
      </fieldset>
      <Button type="button" size="sm" variant="outline" className="justify-self-start" disabled={!input.elementIds.length || modules.length >= 32} onClick={() => { setModules(v => [...v, { name: "", elementIds: [...input.elementIds] }]); changed(); }}>{t($ => $.binding.add_module)}</Button>
      {modules.map((module, index) => <div key={index} className="grid min-w-0 gap-2 rounded border p-2"><label className="grid gap-1 text-caption">{t($ => $.binding.module_name)}<Input value={module.name} maxLength={80} onChange={e => { setModules(v => v.map((m, i) => i === index ? { ...m, name: e.target.value } : m)); changed(); }} /></label><p className="break-all text-caption">{module.elementIds.map(id => publication.data?.elements.find(e => e.id === id)?.name ?? id).join(", ")}</p><Button type="button" size="sm" variant="outline" className="justify-self-start" onClick={() => { setModules(v => v.filter((_, i) => i !== index)); changed(); }}>{t($ => $.binding.remove_module)}</Button></div>)}
    </fieldset>}
    {current && !initial && <p className="text-caption">{t($ => $.binding.replace_help, { revision: current.revision })}</p>}
    {preview.isError || save.isError ? <p role="alert">{t($ => $.binding.error)}</p> : null}
    {exactPreview && preview.data && <><RoleConsumer consumer={preview.data.consumer} digest={preview.data.consumerDigest} mappedIds={preview.data.execution?.behaviors.filter(b => b.executable).map(b => b.behaviorId)} /><OntologyBehaviorScope execution={preview.data.execution} available={true} elements={preview.data.consumer.elements} /></>}
    <div className="flex flex-wrap gap-2"><Button type="button" variant="outline" disabled={pending || !ready || modules.some(m => !m.name.trim())} aria-busy={preview.isPending} onClick={() => preview.mutate({ input, selection })}>{t($ => $.binding.preview)}</Button><Button type="submit" disabled={pending || !ready || !exactPreview} aria-busy={save.isPending}>{t($ => $.binding.save)}</Button><Button type="button" variant="outline" disabled={save.isPending} onClick={onClose}>{t($ => $.binding.cancel)}</Button></div>
  </form>;
}

function RoleConsumer({ consumer, digest, mappedIds = [] }: { consumer: OntologyRoleConsumer; digest: string; mappedIds?: string[] }) {
  const { t } = useT("ontology");
  return <div className="grid min-w-0 gap-2 rounded-md border p-3 text-caption">
    <p>{t($ => $.binding.permissions_help)}</p>
    <p className="break-all">{consumer.role} · {consumer.contract} · {t($ => $.publication.version)} {consumer.version}<br />{digest}</p>
    <ul className="grid min-w-0 gap-2">{consumer.elements.map(e => <li key={e.id} className="min-w-0 break-words"><details><summary className="cursor-pointer">{e.label || e.name} · {mappedIds.includes(e.id) ? t($ => $.behavior.readonly) : t($ => $.candidate.capabilities[e.capability])}</summary><pre className="max-h-56 overflow-auto whitespace-pre-wrap break-words">{JSON.stringify(e.data, null, 2)}</pre></details>{e.capabilityGap && !mappedIds.includes(e.id) && <p className="text-muted-foreground">{t($ => $.binding.gap)}</p>}</li>)}</ul>
  </div>;
}
