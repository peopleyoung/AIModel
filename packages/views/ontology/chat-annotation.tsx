"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  annotationPreviewSchema,
  annotationTaskSchema,
  type AnnotationTask,
} from "@multica/core/api/ontology-schema";
import { useAuthStore } from "@multica/core/auth";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";

export function ChatAnnotation({ workspaceId, sessionId }: { workspaceId: string; sessionId: string }) {
  const { t } = useT("chat");
  const [dataset, setDataset] = useState("");
  const [previewId, setPreviewId] = useState("");
  const [taskId, setTaskId] = useState("");
  const datasets = useQuery({
    queryKey: ["annotation", workspaceId, sessionId, "datasets"],
    queryFn: () => api.listChatAnnotationDatasets(sessionId),
  });
  const versionId = dataset || datasets.data?.[0]?.version_id || "";
  const previewKey = ["annotation", workspaceId, sessionId, versionId, "preview", previewId];
  const taskKey = ["annotation", workspaceId, sessionId, versionId, "task", taskId];
  const preview = useQuery({
    queryKey: previewKey,
    queryFn: async () => annotationPreviewSchema.parse(await api.chatAnnotation(sessionId, {
      action: "get_preview", version_id: versionId, preview_id: previewId.trim(),
    })),
    enabled: Boolean(previewId.trim() && versionId),
    retry: false,
  });
  const task = useQuery({
    queryKey: taskKey,
    queryFn: async () => annotationTaskSchema.parse(await api.chatAnnotation(sessionId, {
      action: "task", version_id: versionId, task_id: taskId.trim(),
    })),
    enabled: Boolean(taskId.trim() && versionId),
    retry: false,
  });
  const client = useQueryClient();
  const confirm = useMutation({
    mutationFn: async () => annotationPreviewSchema.parse(await api.chatAnnotation(sessionId, {
      action: "confirm", version_id: versionId, preview_id: previewId.trim(),
    })),
    onSuccess: (result) => client.setQueryData(previewKey, result),
  });
  const error = confirm.error ?? datasets.error ?? preview.error ?? task.error;
  if (datasets.data?.length === 0) return <p className="text-caption text-muted-foreground">{t(($) => $.ontology.no_datasets)}</p>;
  return (
    <div className="space-y-2">
      <label className="block text-label">
        {t(($) => $.ontology.dataset_version)}
        <select className="ml-2 max-w-full rounded-md border bg-background p-1" value={versionId} onChange={(event) => setDataset(event.target.value)}>
          {datasets.data?.map((row) => <option key={row.version_id} value={row.version_id}>
            {row.name ? [row.name, row.label].filter(Boolean).join(" · ") : row.version_id}
          </option>)}
        </select>
      </label>
      <form className="flex flex-wrap items-end gap-2" onSubmit={(event) => {
        event.preventDefault();
        const form = new FormData(event.currentTarget);
        setPreviewId(String(form.get("preview") ?? "").trim());
      }}>
        <label className="text-label">{t(($) => $.ontology.preview_id)}<Input name="preview" required /></label>
        <Button type="submit" variant="outline" disabled={!versionId}>{t(($) => $.ontology.open)}</Button>
      </form>
      {preview.data && (
        <div className="space-y-1">
          <p className="break-words text-caption">{preview.data.image_ids.join(", ")}</p>
          <Button type="button" disabled={preview.data.confirmed || confirm.isPending} onClick={() => confirm.mutate()}>
            {preview.data.confirmed ? t(($) => $.ontology.preview_confirmed) : t(($) => $.ontology.confirm_preview)}
          </Button>
        </div>
      )}
      <form className="flex flex-wrap items-end gap-2" onSubmit={(event) => {
        event.preventDefault();
        const form = new FormData(event.currentTarget);
        setTaskId(String(form.get("task") ?? "").trim());
      }}>
        <label className="text-label">{t(($) => $.ontology.task_id)}<Input name="task" required /></label>
        <Button type="submit" variant="outline" disabled={!versionId}>{t(($) => $.ontology.open)}</Button>
      </form>
      {task.data && <AnnotationTaskEditor
        key={`${task.data.id}/${task.data.revision}`}
        task={task.data}
        sessionId={sessionId}
        versionId={versionId}
        onChange={(result) => client.setQueryData(taskKey, result)}
      />}
      {error && <p role="alert" className="break-words text-caption text-destructive">{error.message}</p>}
    </div>
  );
}

function AnnotationTaskEditor({ task, sessionId, versionId, onChange }: {
  task: AnnotationTask; sessionId: string; versionId: string; onChange: (task: AnnotationTask) => void;
}) {
  const { t } = useT("chat");
  const userId = useAuthStore((state) => state.user?.id);
  const annotator = userId === task.annotator && (task.state === "draft" || task.state === "returned");
  const reviewer = userId === task.reviewer && task.state === "awaiting_review";
  const [selection, setSelection] = useState<Record<string, string>>({});
  const [note, setNote] = useState("");
  const change = useMutation({
    mutationFn: async (operation: { action: string } & Record<string, unknown>) => annotationTaskSchema.parse(
      await api.chatAnnotation(sessionId, { ...operation, version_id: versionId, task_id: task.id, revision: task.revision }),
    ),
    onSuccess: onChange,
  });

  return (
    <fieldset className="space-y-2 rounded-md border p-2" disabled={change.isPending}>
      <legend className="px-1 text-label">{t(($) => $.ontology.task_states[task.state])}</legend>
      {task.specification.instructions && <p className="text-caption">{task.specification.instructions}</p>}
      {task.review_note && <p className="text-caption">{task.review_note}</p>}
      {task.image_ids.map((id) => (
        <label key={id} className="flex flex-wrap items-center gap-2 text-label">
          {id}
          {annotator ? (
            <select className="rounded-md border bg-background p-1" value={selection[id] ?? ""}
              onChange={(event) => setSelection({ ...selection, [id]: event.target.value })}>
              <option value="">{t(($) => $.ontology.choose_label)}</option>
              {task.specification.allow_empty && <option value="__empty__">{t(($) => $.ontology.empty_mark)}</option>}
              {task.specification.labels.map((label) => <option key={label}>{label}</option>)}
            </select>
          ) : null}
          {task.marks[id] && <span className="text-caption text-muted-foreground">
            {task.marks[id].map((mark) => mark.label).join(", ") || t(($) => $.ontology.empty_mark)}
          </span>}
        </label>
      ))}
      {annotator && <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" disabled={!Object.values(selection).some(Boolean)} onClick={() => {
          const marks = Object.fromEntries(Object.entries(selection).filter(([, label]) => label).map(([id, label]) =>
            [id, label === "__empty__" ? [] : [{ label }]],
          ));
          change.mutate({ action: "record", marks });
        }}>{t(($) => $.ontology.save_marks)}</Button>
        <Button type="button" onClick={() => change.mutate({ action: "submit" })}>{t(($) => $.ontology.submit_review)}</Button>
      </div>}
      {reviewer && (
        <>
          <label className="block text-label">
            {t(($) => $.ontology.review_note)}
            <Input value={note} onChange={(event) => setNote(event.target.value)} />
          </label>
          <div className="flex flex-wrap gap-2">
            <Button type="button" variant="outline" disabled={!note.trim()} onClick={() => change.mutate({ action: "review", approve: false, note })}>{t(($) => $.ontology.return)}</Button>
            <Button type="button" onClick={() => change.mutate({ action: "review", approve: true, note })}>{t(($) => $.ontology.approve)}</Button>
          </div>
        </>
      )}
      {task.receipt && <p className="text-caption">{t(($) => $.ontology.written_images, { images: task.receipt.image_ids.join(", ") })}</p>}
      {change.error && <p role="alert" className="text-caption text-destructive">{change.error.message}</p>}
    </fieldset>
  );
}
