"use client";

import { useId, useState, type FormEvent } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Loader2 } from "lucide-react";
import { api, ApiError } from "@multica/core/api";
import { ontologyKeys, type OntologySourceMaterial, type OntologySourceMaterialInput, type OntologySourceMaterialRevision } from "@multica/core/ontology";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@multica/ui/components/ui/dialog";
import { useT } from "../i18n";
import { knownScope, materialTypeLabel, materialTypes } from "./ontology-material-labels";

interface MaterialDialogProps {
  wsId: string;
  initial?: OntologySourceMaterialRevision;
  isRevision?: boolean;
  disabled?: boolean;
  canMaintain: boolean;
  onSaved: (material: OntologySourceMaterial, revision: number) => void;
}

export function MaterialDialog({ wsId, initial, isRevision = false, disabled, canMaintain, onSaved }: MaterialDialogProps) {
  const { t } = useT("ontology");
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const mutation = useMutation({
    mutationFn: (input: OntologySourceMaterialInput) => isRevision && initial
      ? api.addOntologySourceMaterialRevision(wsId, initial.materialId, input)
      : api.createOntologySourceMaterial(wsId, input),
    onSuccess: async result => {
      if (!result) return;
      await queryClient.invalidateQueries({ queryKey: ontologyKeys.all(wsId) });
      onSaved(result.material, result.revision.revision);
      setOpen(false);
    },
  });
  const knownInitial = !isRevision || !!initial && materialTypes.some(type => type === initial.materialType) &&
    knownScope(initial.accessScope) && ["current", "historical", "not_code"].includes(initial.codeNature);
  const error = mutation.error instanceof ApiError && mutation.error.status === 409
    ? t($ => $.conflict) : mutation.isError || mutation.isSuccess && !mutation.data ? t($ => $.error) : "";
  const title = isRevision ? t($ => $.add_revision) : t($ => $.register);

  return (
    <Dialog open={open} onOpenChange={next => {
      if (mutation.isPending) return;
      if (next) mutation.reset();
      setOpen(next);
    }}>
      <DialogTrigger render={<Button variant={isRevision ? "outline" : "default"} size={isRevision ? "sm" : "default"} disabled={disabled || !knownInitial} />}>{title}</DialogTrigger>
      <DialogContent className="max-h-[92vh] overflow-y-auto sm:max-w-2xl" showCloseButton={!mutation.isPending}>
        <DialogHeader><DialogTitle>{title}</DialogTitle><DialogDescription>{t($ => $.content_help)}</DialogDescription></DialogHeader>
        {open && <MaterialForm initial={initial} canMaintain={canMaintain} pending={mutation.isPending} error={error} onClose={() => setOpen(false)} onSubmit={async input => {
          try { await mutation.mutateAsync(input); } catch { /* The dialog keeps the draft and displays the mutation error. */ }
        }} />}
      </DialogContent>
    </Dialog>
  );
}

function MaterialForm({ initial, canMaintain, pending, error, onClose, onSubmit }: {
  initial?: OntologySourceMaterialRevision;
  canMaintain: boolean;
  pending: boolean;
  error: string;
  onClose: () => void;
  onSubmit: (input: OntologySourceMaterialInput) => Promise<void>;
}) {
  const { t } = useT("ontology");
  const helpId = useId();
  const errorId = useId();
  const [expectedRevision] = useState(initial?.revision);
  const [name, setName] = useState(initial?.name ?? "");
  const [contentSummary, setContentSummary] = useState(initial?.contentSummary ?? "");
  const [materialType, setMaterialType] = useState<OntologySourceMaterialInput["materialType"]>(materialTypes.find(type => type === initial?.materialType) ?? "procedure");
  const [originalSource, setOriginalSource] = useState(initial?.originalSource ?? "");
  const [sourceVersion, setSourceVersion] = useState(initial?.sourceVersion ?? "");
  const [projectResourceId, setProjectResourceId] = useState(initial?.projectResourceId ?? "");
  const [codeNature, setCodeNature] = useState<OntologySourceMaterialInput["codeNature"]>(initial?.codeNature === "current" ? "current" : initial?.codeNature === "historical" ? "historical" : "not_code");
  const [accessScope, setAccessScope] = useState<OntologySourceMaterialInput["accessScope"]>(initial?.accessScope === "maintainers" ? "maintainers" : "workspace");
  const [content, setContent] = useState(initial?.content ?? "");
  const [localError, setLocalError] = useState("");
  const isCode = materialType === "code";
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (pending) return;
    if (!content.trim()) { setLocalError(t($ => $.content_required)); return; }
    if (new TextEncoder().encode(content).length > 1 << 20) { setLocalError(t($ => $.content_too_large)); return; }
    setLocalError("");
    await onSubmit({ name, contentSummary, materialType, originalSource, sourceVersion, projectResourceId, expectedRevision,
      codeNature: isCode ? codeNature : "not_code", accessScope, content });
  };

  return (
    <form onSubmit={submit} className="flex flex-col gap-3">
      <fieldset disabled={pending} className="contents">
        <label className="grid gap-1 text-caption">{t($ => $.name)}<Input required maxLength={200} value={name} onChange={event => setName(event.target.value)} /></label>
        <label className="grid gap-1 text-caption">{t($ => $.content_summary)}<Textarea rows={2} maxLength={2000} value={contentSummary} onChange={event => setContentSummary(event.target.value)} /></label>
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="grid gap-1 text-caption">{t($ => $.material_type)}
            <select aria-label={t($ => $.material_type)} className="h-9 rounded-md border bg-background px-2 text-body" value={materialType} onChange={event => {
              const next = materialTypes.find(type => type === event.target.value);
              if (next) { setMaterialType(next); setCodeNature(next === "code" ? "current" : "not_code"); }
            }}>{materialTypes.map(type => <option key={type} value={type}>{materialTypeLabel(type, t)}</option>)}</select>
          </label>
          {isCode && <label className="grid gap-1 text-caption">{t($ => $.code_nature)}
            <select aria-label={t($ => $.code_nature)} className="h-9 rounded-md border bg-background px-2 text-body" value={codeNature} onChange={event => {
              if (event.target.value === "current" || event.target.value === "historical") setCodeNature(event.target.value);
            }}><option value="current">{t($ => $.current)}</option><option value="historical">{t($ => $.historical)}</option></select>
          </label>}
          <label className="grid gap-1 text-caption">{t($ => $.original_source)}<Input required maxLength={500} value={originalSource} onChange={event => setOriginalSource(event.target.value)} /></label>
          <label className="grid gap-1 text-caption">{t($ => $.source_version)}<Input maxLength={200} value={sourceVersion} onChange={event => setSourceVersion(event.target.value)} /></label>
          <label className="grid gap-1 text-caption">{t($ => $.access_scope)}
            <select aria-label={t($ => $.access_scope)} className="h-9 rounded-md border bg-background px-2 text-body" value={accessScope} onChange={event => {
              if (knownScope(event.target.value)) setAccessScope(event.target.value);
            }}><option value="workspace">{t($ => $.workspace)}</option>{canMaintain && <option value="maintainers">{t($ => $.maintainers)}</option>}</select>
          </label>
        </div>
        <label className="grid gap-1 text-caption">{t($ => $.project_resource)}
          <Input value={projectResourceId} onChange={event => setProjectResourceId(event.target.value)} pattern="[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}" aria-describedby={helpId} />
        </label>
        <p id={helpId} className="text-caption text-muted-foreground">{t($ => $.project_resource_help)}</p>
        <label className="grid gap-1 text-caption">{t($ => $.content)}
          <Textarea required maxLength={1 << 20} rows={12} value={content} onChange={event => setContent(event.target.value)} aria-invalid={!!localError} aria-describedby={localError ? errorId : undefined} />
        </label>
      </fieldset>
      {(error || localError) && <p id={errorId} role="alert" className="text-caption text-destructive">{localError || error}</p>}
      <DialogFooter>
        <Button type="button" variant="outline" disabled={pending} onClick={onClose}>{t($ => $.cancel)}</Button>
        <Button type="submit" disabled={pending} aria-busy={pending}>{pending && <Loader2 className="animate-spin" aria-hidden="true" />}{t($ => $.save)}</Button>
      </DialogFooter>
    </form>
  );
}
