"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Boxes } from "lucide-react";
import type { OntologySourceMaterial } from "@multica/core/ontology";
import { ontologySourceMaterialRevisionOptions, ontologySourceMaterialsOptions } from "@multica/core/ontology";
import { useWorkspacePaths } from "@multica/core/paths";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { CollectionPageHeader, CollectionPageState } from "../layout/collection-page";
import { AppLink, useNavigation } from "../navigation";
import { useT } from "../i18n";
import { MaterialDialog } from "./ontology-material-form";
import { codeNatureLabel, materialTypeLabel, knownScope } from "./ontology-material-labels";
import { OntologyRoleBindings } from "./ontology-role-bindings";
import { TrainingProcesses } from "./training-processes";
import { OntologyGovernance } from "./ontology-governance";
import { OntologyCandidateReview } from "./ontology-candidate-review";
import { OntologyExtractionPanel } from "./ontology-extraction-panel";

export function OntologyMaterialsPage() {
  const wsId = useWorkspaceId();
  const { searchParams } = useNavigation();
  const candidateId = searchParams.get("candidate");
  const extractionId = searchParams.get("extraction");
  return <WorkspaceMaterials key={`${wsId}:${candidateId ?? ""}:${extractionId ?? ""}`} wsId={wsId} candidateId={candidateId} extractionId={extractionId} />;
}

function WorkspaceMaterials({ wsId, candidateId, extractionId }: { wsId: string; candidateId: string | null; extractionId: string | null }) {
  const { t } = useT("ontology");
  const paths = useWorkspacePaths();
  const { role } = useCurrentMember(wsId);
  const canMaintain = role === "owner" || role === "admin";
  const [cursors, setCursors] = useState([""]);
  const cursor = cursors[cursors.length - 1] ?? "";
  const materials = useQuery(ontologySourceMaterialsOptions(wsId, cursor));
  const [selected, setSelected] = useState<{ material: OntologySourceMaterial; revision: number } | null>(null);
  const selectedMaterial = materials.data?.items.find(item => item.id === selected?.material.id) ?? selected?.material;
  const readable = !!selectedMaterial && knownScope(selectedMaterial.accessScope) &&
    (selectedMaterial.accessScope === "workspace" || canMaintain);
  const detail = useQuery(ontologySourceMaterialRevisionOptions(wsId, readable ? selectedMaterial.id : "", selected?.revision ?? 0));
  const latest = useQuery(ontologySourceMaterialRevisionOptions(wsId, readable ? selectedMaterial.id : "", selectedMaterial?.latestRevision ?? 0));
  const snapshot = readable && detail.data && knownScope(detail.data.accessScope) &&
    (detail.data.accessScope === "workspace" || canMaintain) ? detail.data : null;
  const latestSnapshot = readable && latest.data && knownScope(latest.data.accessScope) &&
    (latest.data.accessScope === "workspace" || canMaintain) ? latest.data : null;
  const saved = (material: OntologySourceMaterial, revision: number) => {
    setCursors([""]);
    setSelected({ material, revision });
  };
  const changePage = (next: string[] ) => {
    setSelected(null);
    setCursors(next);
  };

  if (candidateId || extractionId) {
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        <CollectionPageHeader icon={Boxes} title={t($ => $.title)} />
        <div className="min-h-0 flex-1 overflow-auto p-4 md:p-6">
          {candidateId
            ? <OntologyCandidateReview wsId={wsId} extractionId={candidateId} />
            : <OntologyExtractionPanel wsId={wsId} materials={materials.data?.items ?? []} canMaintain={canMaintain} initialId={extractionId ?? undefined} />}
        </div>
      </div>
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <CollectionPageHeader icon={Boxes} title={t($ => $.title)} actions={
        <div className="flex flex-wrap items-center gap-3"><a href="#training-processes" className="text-body underline">{t($ => $.training.title)}</a><MaterialDialog wsId={wsId} canMaintain={canMaintain} disabled={!role} onSaved={saved} /></div>
      } />
      <div className="grid min-h-0 flex-1 gap-4 overflow-auto p-4 md:grid-cols-[minmax(16rem,0.8fr)_minmax(0,1.5fr)] md:p-6">
        <section aria-label={t($ => $.title)} className="min-w-0">
          {materials.isPending ? (
            <p role="status" className="py-8 text-body text-muted-foreground">{t($ => $.loading)}</p>
          ) : materials.isError ? (
            <CollectionPageState icon={Boxes} title={t($ => $.error)} role="alert" tone="destructive" actions={
              <Button variant="outline" onClick={() => materials.refetch()}>{t($ => $.retry)}</Button>
            } />
          ) : materials.data.items.length === 0 ? (
            <CollectionPageState icon={Boxes} title={t($ => $.empty)} />
          ) : (
            <ul className="rounded-lg border">
              {materials.data.items.map(item => (
                <li key={item.id}>
                  <button type="button" onClick={() => setSelected({ material: item, revision: item.latestRevision })}
                    aria-current={selected?.material.id === item.id ? "true" : undefined}
                    className="flex w-full flex-col items-start gap-1 rounded-md p-3 text-left hover:bg-surface-hover focus-visible:outline-ring aria-[current=true]:bg-accent aria-[current=true]:text-accent-foreground">
                    <span className="break-words text-body font-medium">{item.name}</span>
                    <span className="text-caption text-muted-foreground">{materialTypeLabel(item.materialType, t)} · {t($ => $.revision)} {item.latestRevision}</span>
                    <span className="break-all text-caption text-muted-foreground">{item.originalSource}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          {(cursors.length > 1 || materials.data?.nextCursor) && (
            <nav aria-label={t($ => $.pagination)} className="mt-3 flex gap-2">
              <Button variant="outline" disabled={cursors.length === 1 || materials.isFetching} onClick={() => changePage(cursors.slice(0, -1))}>{t($ => $.previous_page)}</Button>
              <Button variant="outline" disabled={!materials.data?.nextCursor || materials.isFetching} onClick={() => {
                if (materials.data?.nextCursor) changePage([...cursors, materials.data.nextCursor]);
              }}>{t($ => $.next_page)}</Button>
            </nav>
          )}
        </section>
        <section aria-label={t($ => $.preview)} className="min-w-0">
          {selected && selectedMaterial && (
            <>
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <label className="flex items-center gap-2 text-caption">
                  {t($ => $.revision)}
                  <Input className="w-24" type="number" min={1} max={selectedMaterial.latestRevision} value={selected.revision} onChange={event => {
                    const revision = Number(event.target.value);
                    if (Number.isSafeInteger(revision) && revision > 0 && revision <= selectedMaterial.latestRevision) setSelected({ material: selectedMaterial, revision });
                  }} />
                </label>
                <MaterialDialog key={selectedMaterial.id} wsId={wsId} initial={latestSnapshot ?? undefined} canMaintain={canMaintain}
                  disabled={!latestSnapshot || !role} isRevision onSaved={saved} />
              </div>
              {readable && detail.isPending ? (
                <p role="status" className="py-6 text-body text-muted-foreground">{t($ => $.loading)}</p>
              ) : detail.isError || !snapshot ? (
                <div role="alert" className="rounded-lg border p-4 text-body text-destructive">
                  <p>{t($ => $.no_preview)}</p>
                  {readable && <Button variant="outline" className="mt-2" onClick={() => detail.refetch()}>{t($ => $.retry)}</Button>}
                </div>
              ) : (
                <>
                  <dl className="mb-3 grid gap-x-4 gap-y-2 rounded-lg border p-3 text-caption sm:grid-cols-2">
                    <Metadata label={t($ => $.name)} value={snapshot.name} />
                    {snapshot.contentSummary && <Metadata label={t($ => $.content_summary)} value={snapshot.contentSummary} />}
                    <Metadata label={t($ => $.original_source)} value={snapshot.originalSource} />
                    <Metadata label={t($ => $.source_version)} value={snapshot.sourceVersion || "—"} />
                    <Metadata label={t($ => $.code_nature)} value={codeNatureLabel(snapshot.codeNature, t)} />
                    <Metadata label={t($ => $.access_scope)} value={snapshot.accessScope === "maintainers" ? t($ => $.maintainers) : t($ => $.workspace)} />
                    <Metadata label={t($ => $.created_at)} value={new Date(snapshot.createdAt).toLocaleString()} />
                    <Metadata label={t($ => $.created_by)} value={snapshot.createdBy} />
                    <Metadata label={t($ => $.sha256)} value={snapshot.sha256} />
                    {snapshot.projectResourceId && <Metadata label={t($ => $.project_resource)} value={snapshot.projectResourceId} />}
                  </dl>
                  <pre className="max-h-[65vh] overflow-auto whitespace-pre-wrap break-words rounded-lg border bg-muted/30 p-4 font-mono text-caption" tabIndex={0}>{snapshot.content}</pre>
                </>
              )}
            </>
          )}
        </section>
      </div>
      <TrainingProcesses wsId={wsId} />
      <OntologyGovernance wsId={wsId} />
      <OntologyRoleBindings wsId={wsId} />
      <AppLink className="w-fit font-medium underline" href={`${paths.chat()}?ontology=new`}>{t($ => $.chat.start)}</AppLink>
      <OntologyExtractionPanel wsId={wsId} materials={materials.data?.items ?? []} canMaintain={canMaintain} />
    </div>
  );
}

function Metadata({ label, value }: { label: string; value: string }) {
  return <div className="min-w-0"><dt className="text-muted-foreground">{label}</dt><dd className="break-all">{value}</dd></div>;
}
