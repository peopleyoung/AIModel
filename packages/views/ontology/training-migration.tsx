"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  ontologyKeys, ontologyPublicationsOptions, trainingProcessKeys,
  type TrainingMigrationPreview, type TrainingMigrationReceipt, type TrainingProcess,
} from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../i18n";
import { OntologyChanges } from "./ontology-publication-panel";
import { useOperationToken } from "./use-operation-token";

export function TrainingMigrationPanel({ process, disabled }: { process: TrainingProcess; disabled: boolean }) {
  const { t } = useT("ontology");
  const [open, setOpen] = useState(false);
  return <section className="grid min-w-0 gap-2" aria-label={t($ => $.migration.title)}>
    <Button type="button" size="sm" variant="outline" className="w-fit" aria-expanded={open}
      onClick={() => setOpen(value => !value)}>{t($ => $.migration.title)}</Button>
    {open && <TrainingMigrationForm key={process.revision} process={process} disabled={disabled} onSaved={() => setOpen(false)} />}
  </section>;
}

function TrainingMigrationForm({ process, disabled, onSaved }: { process: TrainingProcess; disabled: boolean; onSaved: () => void }) {
  const { t } = useT("ontology");
  const client = useQueryClient();
  const token = useOperationToken();
  const [cursors, setCursors] = useState([0]);
  const [target, setTarget] = useState("");
  const [reason, setReason] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const versions = useQuery(ontologyPublicationsOptions(process.workspaceId, process.extractionId, cursors.at(-1)));
  const choices = versions.data?.items.filter(item => item.version > process.version) ?? [];
  const selected = choices.find(item => item.version.toString() === target);
  const preview = useMutation({
    mutationFn: () => {
      if (!selected) throw new Error("Missing target version");
      return api.previewTrainingMigration(process.workspaceId, process.id, {
        expectedRevision: process.revision, targetVersion: selected.version, targetDigest: selected.contentDigest,
      });
    },
  });
  const basis = preview.data;
  const apply = useMutation({
    mutationFn: () => {
      if (!basis?.canConfirm || !confirmed) throw new Error("Missing migration confirmation");
      const input = {
        expectedRevision: basis.revision, targetVersion: basis.target.version, targetDigest: basis.target.contentDigest,
        previewDigest: basis.digest, reason,
      };
      return api.confirmTrainingMigration(process.workspaceId, process.id, { ...input, clientToken: token(input) });
    },
    onSuccess: async ({ process: updated }) => {
      client.setQueryData(trainingProcessKeys.detail(updated.workspaceId, updated.id), updated);
      onSaved();
      await Promise.all([
        client.invalidateQueries({ queryKey: trainingProcessKeys.all(updated.workspaceId) }),
        client.invalidateQueries({ queryKey: ontologyKeys.all(updated.workspaceId) }),
      ]);
    },
  });
  function resetPreview() {
    preview.reset();
    apply.reset();
    setConfirmed(false);
  }
  const busy = disabled || versions.isFetching || preview.isPending || apply.isPending;
  return <div className="grid min-w-0 gap-3 rounded-md border p-3">
    <label className="grid gap-1">
      {t($ => $.migration.target)}
      <select className="min-w-0 rounded-md border bg-background p-2" value={target} disabled={busy} onChange={event => {
        setTarget(event.target.value);
        resetPreview();
      }}>
        <option value="">{t($ => $.migration.choose)}</option>
        {choices.map(item => <option value={item.version} key={item.version}>
          {t($ => $.publication.version)} {item.version} · {t($ => $.publication.states[item.reviewState])}
        </option>)}
      </select>
    </label>
    {(cursors.length > 1 || !!versions.data?.nextBefore && choices.length > 0) && <div className="flex flex-wrap gap-2">
      <Button type="button" size="sm" variant="outline" disabled={busy || cursors.length === 1} onClick={() => {
        resetPreview();
        setTarget("");
        setCursors(value => value.slice(0, -1));
      }}>{t($ => $.candidate.newer)}</Button>
      <Button type="button" size="sm" variant="outline" disabled={busy || !versions.data?.nextBefore || !choices.length} onClick={() => {
        const next = versions.data?.nextBefore;
        if (!next) return;
        resetPreview();
        setTarget("");
        setCursors(value => [...value, next]);
      }}>{t($ => $.candidate.older)}</Button>
    </div>}
    {versions.isSuccess && !choices.length && <p role="status">{t($ => $.migration.empty)}</p>}
    <Button type="button" size="sm" variant="outline" className="w-fit" disabled={busy || !selected || versions.isError}
      aria-busy={preview.isPending} onClick={() => { setConfirmed(false); preview.mutate(); }}>{t($ => $.migration.preview)}</Button>
    {basis && <MigrationComparison basis={basis} />}
    {basis?.canConfirm && <form className="grid min-w-0 gap-2" onSubmit={event => {
      event.preventDefault();
      if (!busy && confirmed && reason.trim()) apply.mutate();
    }}>
      <label className="grid gap-1">
        {t($ => $.migration.reason)}
        <Textarea required maxLength={4000} value={reason} disabled={busy} onChange={event => { setReason(event.target.value); setConfirmed(false); }} />
      </label>
      <label className="flex items-start gap-2">
        <input type="checkbox" checked={confirmed} disabled={busy || !reason.trim()} onChange={event => setConfirmed(event.target.checked)} />
        {t($ => $.migration.confirm)}
      </label>
      <Button type="submit" size="sm" className="w-fit" disabled={busy || !confirmed || !reason.trim()} aria-busy={apply.isPending}>
        {t($ => $.migration.apply)}
      </Button>
    </form>}
    {(versions.isError || preview.isError || apply.isError) && <p role="alert">{t($ => $.migration.error)}</p>}
  </div>;
}

function MigrationComparison({ basis }: { basis: TrainingMigrationPreview }) {
  const { t } = useT("ontology");
  return <div className="grid min-w-0 gap-2">
    <p role="status">{basis.compatible ? t($ => $.migration.compatible) : t($ => $.migration.blocked)}</p>
    <ul className="text-caption">{basis.blockers.map(code => {
      const label = ({
        target_unavailable: t($ => $.migration.target_unavailable), contract_changed: t($ => $.migration.contract_changed),
        role_incompatible: t($ => $.migration.role_incompatible), role_unavailable: t($ => $.migration.role_unavailable),
        role_revoked: t($ => $.migration.role_revoked),
      } as Record<string, string>)[code];
      return <li key={code}>{label ?? t($ => $.migration.blocked)}</li>;
    })}</ul>
    <dl className="grid gap-1 text-caption">{[basis.source, basis.target].map(item =>
      <div key={item.version}><dt>{t($ => $.publication.version)} {item.version}</dt>
        <dd className="break-all">{item.contentDigest}</dd>
        <dd className="break-all">{t($ => $.publication.contract)} · {item.contractDigest}</dd></div>
    )}</dl>
    <OntologyChanges changes={basis.changes} />
    <h4 className="font-medium">{t($ => $.training.roles)}</h4>
    {basis.roles.map(role => <details key={role.bindingId} className="min-w-0 rounded-md border p-2">
      <summary className="cursor-pointer break-words">{role.role} · {role.agentId} · {role.compatible ? t($ => $.migration.compatible) : t($ => $.migration.blocked)}</summary>
      <OntologyChanges changes={role.definitionChanges} />
      <div className="grid min-w-0 gap-2 sm:grid-cols-2">
        {(["before", "after"] as const).map(side => <div key={side} className="min-w-0">
          <h5>{t($ => $.publication[side])}</h5>
          <p className="break-all text-caption">{side === "before" ? role.beforeDigest : role.afterDigest}</p>
          <ul className="text-caption">
            {(side === "before" ? role.beforeMappings : role.afterMappings).map(mapping =>
              <li className="break-all" key={mapping.behaviorId}>{mapping.behaviorId} · {mapping.connectorVersion}</li>)}
          </ul>
        </div>)}
      </div>
    </details>)}
    {basis.canConfirm && <p>{t($ => $.migration.impact)}</p>}
  </div>;
}

export function TrainingMigrationAudit({ migration }: { migration: TrainingMigrationReceipt }) {
  const { t } = useT("ontology");
  return <div className="grid min-w-0 gap-1 text-caption">
    <p>{t($ => $.migration.title)} · {t($ => $.publication.version)} {migration.source.version} → {migration.target.version}</p>
    <p className="break-all">{migration.source.contentDigest} → {migration.target.contentDigest}</p>
    <p className="break-all">{migration.operationId} · {migration.previewDigest}</p>
  </div>;
}
