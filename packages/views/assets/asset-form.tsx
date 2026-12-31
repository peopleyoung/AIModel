"use client";

import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { assetKeys, emptyAssetMetadata, isManagedIssueLocation, type AssetDetail, type AssetFile, type AssetFileInput, type AssetLocationInput, type AssetRelationInput, type AssetVersionInput } from "@multica/core/assets";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { memberListOptions } from "@multica/core/workspace/queries";
import { projectListOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Dialog, DialogTrigger, DialogContent, DialogHeader, DialogTitle, DialogDescription, DialogFooter, DialogClose } from "@multica/ui/components/ui/dialog";
import { useNavigation } from "../navigation";
import { useT } from "../i18n";
import { AssetField, AssetSelect, useAssetError, useAssetLabels } from "./asset-controls";

const commaValues = (s: string) => s.split(/[,，]/).map(v => v.trim()).filter(Boolean);
const initialVersion = (detail?: AssetDetail, isNew?: boolean): AssetVersionInput => ({
  label: isNew ? "" : detail?.version.label ?? "v1", revision: isNew ? undefined : detail?.version.revision,
  metadata: detail?.version.metadata ?? { ...emptyAssetMetadata }, sourceSummary: detail?.version.sourceSummary ?? "",
  files: [],
  locations: detail?.locations
    .filter((l) => !isManagedIssueLocation(l))
    .map((l) => ({ ...l, referenceId: l.referenceId ?? "" })) ?? [],
  relations: detail?.relations.map(r => ({ kind: r.kind, sourceVersionId: r.sourceVersionId })) ?? [],
});

export function AssetFormDialog({
  detail,
  newVersion = false,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  hideTrigger = false,
}: {
  detail?: AssetDetail;
  newVersion?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  hideTrigger?: boolean;
}) {
  const { t } = useT("assets");
  const [internalOpen, setInternalOpen] = useState(false);
  const open = controlledOpen ?? internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;
  const [busy, setBusy] = useState(false);
  const title = detail ? newVersion ? t($ => $.new_version) : t($ => $.edit) : t($ => $.create);
  return <Dialog open={open} onOpenChange={next => { if (!busy) setOpen(next); }}>
    {!hideTrigger && <DialogTrigger render={<Button size="sm" variant={detail ? "outline" : "default"} />}>{title}</DialogTrigger>}
    <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-3xl">
      <DialogHeader><DialogTitle>{title}</DialogTitle><DialogDescription>{t($ => $.shared_drafts)}</DialogDescription></DialogHeader>
      {open && <AssetForm key={detail?.version.id ?? "create"} detail={detail} newVersion={newVersion} onBusy={setBusy} onSaved={() => setOpen(false)} />}
    </DialogContent>
  </Dialog>;
}
function AssetForm({ detail, newVersion, onSaved, onBusy }: { detail?: AssetDetail; newVersion: boolean; onSaved: () => void; onBusy: (busy: boolean) => void }) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const errorLabel = useAssetError();
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const client = useQueryClient();
  const userId = useAuthStore(s => s.user?.id) ?? "";
  const members = useQuery(memberListOptions(wsId));
  const projects = useQuery(projectListOptions(wsId));
  const [name, setName] = useState("");
  const [kind, setKind] = useState<"dataset" | "model">("dataset");
  const [description, setDescription] = useState("");
  const [ownerId, setOwnerId] = useState(userId);
  const [projectId, setProjectId] = useState("");
  const [tags, setTags] = useState("");
  const [version, setVersion] = useState(() => initialVersion(detail, newVersion));
  const [classes, setClasses] = useState(detail?.version.metadata.classes.join(", ") ?? "");
  const [metrics, setMetrics] = useState(JSON.stringify(detail?.version.metadata.metrics ?? {}, null, 2));
  const [localError, setLocalError] = useState("");
  // Fetch the entire bounded declaration before editing; never save only the first manifest page.
  const declaration = useQuery({
    queryKey: [...assetKeys.detail(wsId, detail?.asset.id ?? "", detail?.version.id), "declaration"],
    enabled: !!detail,
    queryFn: async () => {
      const files: AssetFileInput[] = [];
      let cursor = "";
      do {
        const page = await api.listAssetFiles(wsId, detail!.asset.id, detail!.version.id, cursor);
        files.push(...page.items.map((f: AssetFile) => ({ ...f, sha256: f.sha256 ?? "" })));
        if (files.length > 1000) throw new Error("declaration bound exceeded");
        cursor = page.nextCursor;
      } while (cursor);
      return files;
    },
    staleTime: 0,
  });
  const [filesOverride, setFilesOverride] = useState<AssetFileInput[] | null>(null);
  const files = filesOverride ?? declaration.data ?? [];
  const change = <K extends keyof AssetVersionInput>(key: K, value: AssetVersionInput[K]) => setVersion(v => ({ ...v, [key]: value }));
  const meta = <K extends keyof AssetVersionInput["metadata"]>(key: K, value: AssetVersionInput["metadata"][K]) => setVersion(v => ({ ...v, metadata: { ...v.metadata, [key]: value } }));
  const save = useMutation({ onMutate: () => onBusy(true), onSettled: () => onBusy(false), mutationFn: async (input: AssetVersionInput) => {
    if (detail) {
      const v = await api.saveAssetVersion(wsId, detail.asset.id, input, newVersion ? "" : detail.version.id);
      if (!v) throw new Error("invalid response");
      return { id: detail.asset.id, version: v.id };
    }
    const record = await api.createAsset(wsId, { name, kind, description, ownerId, projectId, tags: commaValues(tags), version: input });
    if (!record) throw new Error("invalid response");
    return { id: record.asset.id, version: record.version.id };
  }, onSuccess: async result => {
    await client.invalidateQueries({ queryKey: assetKeys.all(wsId) });
    onSaved();
    nav.push(paths.assetDetail(result.id, result.version));
  } });
  const submit = (event: FormEvent) => {
    event.preventDefault();
    setLocalError("");
    let parsed: unknown;
    try { parsed = JSON.parse(metrics); } catch { setLocalError(t($ => $.invalid_json)); return; }
    if (!parsed || Array.isArray(parsed) || typeof parsed !== "object" || Object.values(parsed).some(v => typeof v !== "number" || !Number.isFinite(v))) {
      setLocalError(t($ => $.invalid_json)); return;
    }
    const metricValues: Record<string, number> = {};
    for (const [k, v] of Object.entries(parsed)) if (typeof v === "number") metricValues[k] = v;
    save.mutate({
      ...version,
      files,
      locations: version.locations.filter((l) => !isManagedIssueLocation(l)),
      metadata: { ...version.metadata, classes: commaValues(classes), metrics: metricValues },
    });
  };
  const input = (text: string, value: string, onChange: (v: string) => void, required = false, maxLength = 2000) =>
    <AssetField label={text}>{id => <Input id={id} value={value} onChange={e => onChange(e.target.value)} required={required} maxLength={maxLength} />}</AssetField>;
  const options = (values: string[]) => values.map(value => ({ value, label: label(value) }));
  return <form onSubmit={submit} className="space-y-5">
    <fieldset disabled={save.isPending} className="space-y-5">
      {!detail && <div className="grid gap-4 sm:grid-cols-2">
        {input(t($ => $.name), name, setName, true, 200)}
        <AssetSelect label={t($ => $.kind)} value={kind} onChange={v => { if (v === "dataset" || v === "model") setKind(v); }} options={options(["dataset", "model"])} />
        <AssetSelect label={t($ => $.owner)} value={ownerId} onChange={setOwnerId} options={(members.data ?? []).map(m => ({ value: m.user_id, label: m.name || m.user_id }))} />
        <AssetSelect label={t($ => $.project)} value={projectId} onChange={setProjectId} options={[{ value: "", label: t($ => $.none) }, ...(projects.data ?? []).map(p => ({ value: p.id, label: p.title }))]} />
        {input(t($ => $.tags), tags, setTags)}
        {input(t($ => $.description), description, setDescription, false, 4000)}
      </div>}
      {input(t($ => $.version), version.label, v => change("label", v), true, 100)}
      <AssetField label={t($ => $.source)}>{id => <Textarea id={id} value={version.sourceSummary} onChange={e => change("sourceSummary", e.target.value)} required maxLength={4000} />}</AssetField>
      <p className="text-caption text-muted-foreground">{t($ => $.source_help)}</p>
      <div className="grid gap-4 sm:grid-cols-2">
        {input(t($ => $.format), version.metadata.format, v => meta("format", v))}
        {input(t($ => $.task_type), version.metadata.taskType, v => meta("taskType", v))}
        {(detail?.asset.kind ?? kind) === "dataset" ? <>
          <AssetField label={t($ => $.sample_count)}>{id => <Input id={id} type="number" min={0} max={Number.MAX_SAFE_INTEGER} step={1} value={version.metadata.sampleCount ?? ""} onChange={e => meta("sampleCount", e.target.value === "" ? null : Number(e.target.value))} />}</AssetField>
          {input(t($ => $.classes), classes, setClasses)}
          {input(t($ => $.split), version.metadata.split, v => meta("split", v))}
        </> : <>
          {input(t($ => $.framework), version.metadata.framework, v => meta("framework", v))}
          {input(t($ => $.base_model), version.metadata.baseModel, v => meta("baseModel", v))}
        </>}
        <AssetField label={t($ => $.metrics)}>{id => <Textarea id={id} value={metrics} onChange={e => setMetrics(e.target.value)} spellCheck={false} />}</AssetField>
        {input(t($ => $.evaluation_context), version.metadata.evaluationContext, v => meta("evaluationContext", v), metrics.trim() !== "{}")}
      </div>
      <section className="space-y-3"><h3 className="text-body font-medium">{t($ => $.locations)}</h3>
        {version.locations.map((l, i) => {
          const update = (p: Partial<AssetLocationInput>) => change("locations", version.locations.map((v, n) => n === i ? { ...v, ...p } : v));
          return <fieldset key={i} className="grid gap-3 rounded-lg border p-3 sm:grid-cols-2"><legend className="px-1 text-caption">{t($ => $.locations)} {i + 1}</legend>
            <AssetSelect label={t($ => $.location_kind)} value={l.kind} onChange={kind => update({ kind, referenceId: "" })} options={options(["external", "issue", "preannotation", "project_resource"])} />
            {l.kind !== "external" && input(t($ => $.reference_id), l.referenceId, referenceId => update({ referenceId }), true)}
            {input(t($ => $.node), l.node, node => update({ node }), false, 200)}
            {input(t($ => $.path), l.path, path => update({ path }))}
            {input(t($ => $.description), l.description, description => update({ description }))}
            <Button type="button" variant="ghost" onClick={() => change("locations", version.locations.filter((_, n) => n !== i))}>{t($ => $.remove)}</Button>
          </fieldset>;
        })}
        <Button type="button" variant="outline" size="sm" disabled={version.locations.length >= 20} onClick={() => change("locations", [...version.locations, { kind: "external", referenceId: "", node: "", path: "", description: "" }])}>{t($ => $.add)}: {t($ => $.locations)}</Button>
      </section>
      <section className="space-y-3"><h3 className="text-body font-medium">{t($ => $.files)}</h3>
        {detail && declaration.isPending && <p role="status">{t($ => $.loading)}</p>}
        {detail && declaration.isError && <p role="alert">{t($ => $.error)} <Button type="button" variant="outline" onClick={() => declaration.refetch()}>{t($ => $.retry)}</Button></p>}
        {files.map((f, i) => {
          const update = (p: Partial<AssetFileInput>) => setFilesOverride(files.map((v, n) => n === i ? { ...v, ...p } : v));
          return <fieldset key={i} className="grid gap-3 rounded-lg border p-3 sm:grid-cols-2"><legend className="px-1 text-caption">{t($ => $.files)} {i + 1}</legend>
            {input(t($ => $.relative_path), f.relativePath, relativePath => update({ relativePath }), true, 1000)}
            {input(t($ => $.role), f.role, role => update({ role }), false, 100)}
            <AssetField label={t($ => $.size)}>{id => <Input id={id} type="number" min={0} max={Number.MAX_SAFE_INTEGER} step={1} value={f.sizeBytes ?? ""} onChange={e => update({ sizeBytes: e.target.value === "" ? null : Number(e.target.value) })} />}</AssetField>
            <AssetField label={t($ => $.sha256)}>{id => <Input id={id} type="password" autoComplete="off" maxLength={64} value={f.sha256} onChange={e => update({ sha256: e.target.value })} />}</AssetField>
            {input(t($ => $.content_type), f.contentType, contentType => update({ contentType }), false, 200)}
            <Button type="button" variant="ghost" onClick={() => setFilesOverride(files.filter((_, n) => n !== i))}>{t($ => $.remove)}</Button>
          </fieldset>;
        })}
        <Button type="button" variant="outline" size="sm" disabled={files.length >= 1000 || (!!detail && !declaration.isSuccess)} onClick={() => setFilesOverride([...files, { relativePath: "", role: "data", sizeBytes: null, sha256: "", contentType: "" }])}>{t($ => $.add)}: {t($ => $.files)}</Button>
      </section>
      <section className="space-y-3"><h3 className="text-body font-medium">{t($ => $.relations)}</h3>
        {version.relations.map((r, i) => {
          const update = (p: Partial<AssetRelationInput>) => change("relations", version.relations.map((v, n) => n === i ? { ...v, ...p } : v));
          return <fieldset key={i} className="grid gap-3 rounded-lg border p-3 sm:grid-cols-2"><legend className="px-1 text-caption">{t($ => $.relations)} {i + 1}</legend>
            {input(t($ => $.source_version), r.sourceVersionId, sourceVersionId => update({ sourceVersionId }), true)}
            <AssetSelect label={t($ => $.kind)} value={r.kind} onChange={kind => update({ kind })} options={options(["derived_from", "fine_tuned_from", "converted_from"])} />
            <Button type="button" variant="ghost" onClick={() => change("relations", version.relations.filter((_, n) => n !== i))}>{t($ => $.remove)}</Button>
          </fieldset>;
        })}
        <Button type="button" variant="outline" size="sm" disabled={version.relations.length >= 20} onClick={() => change("relations", [...version.relations, { kind: "derived_from", sourceVersionId: "" }])}>{t($ => $.add)}: {t($ => $.relations)}</Button>
      </section>
    </fieldset>
    {(save.isError || localError) && <p role="alert" className="text-body text-destructive">{localError || errorLabel(save.error)}</p>}
    <DialogFooter><DialogClose render={<Button type="button" variant="outline" disabled={save.isPending} />}>{t($ => $.cancel)}</DialogClose>
      <Button type="submit" aria-busy={save.isPending} disabled={save.isPending || (!!detail && !declaration.isSuccess) || (!detail && (!ownerId || members.isError))}>{save.isPending ? t($ => $.loading) : t($ => $.save)}</Button>
    </DialogFooter>
  </form>;
}
