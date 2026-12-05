"use client";

import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { api } from "@multica/core/api";
import { loadAssetFileDeclarations, type AssetDetail } from "@multica/core/assets";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";

const registration = z.object({
  specification: z.object({
    version: z.string().trim().min(1),
    instructions: z.string().default(""),
    labels: z.array(z.string().trim().min(1)).min(1),
    allow_empty: z.boolean().default(false),
  }),
  images: z.record(z.string(), z.object({
    path: z.string().min(1),
    valid: z.boolean().default(true),
    state: z.enum(["unannotated", "annotated", "awaiting_review", "returned"]).default("unannotated"),
    formal: z.array(z.object({ label: z.string().min(1), note: z.string().optional() })).optional(),
  })),
});

export function AssetAnnotationDialog({ detail, workspaceId }: { detail: AssetDetail; workspaceId: string }) {
  const { t } = useT("assets");
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [registered, setRegistered] = useState(false);
  const [file, setFile] = useState<File>();
  const form = useMutation({
    mutationFn: async (manifest: File) => {
      let record: z.output<typeof registration>;
      try {
        if (manifest.size > 256 * 1024) throw new Error();
        record = registration.parse(JSON.parse(await manifest.text()));
        if (!Object.keys(record.images).length) throw new Error();
      } catch {
        throw new Error(t(($) => $.annotation.invalid));
      }
      const declarations = await loadAssetFileDeclarations(api, workspaceId, detail);
      const imageFiles = new Map(declarations.filter((item) => item.contentType.startsWith("image/")).map((item) => [item.relativePath, item.id]));
      const images = Object.fromEntries(Object.entries(record.images).map(([id, { path, ...image }]) => {
        const fileId = imageFiles.get(path);
        if (!fileId) throw new Error(t(($) => $.annotation.missing_image, { path }));
        return [id, { ...image, file_id: fileId }];
      }));
      return api.registerAnnotationDataset(workspaceId, detail.asset.id, detail.version.id, { ...record, images });
    },
    onSuccess: () => {
      setRegistered(true);
      setFile(undefined);
      setOpen(false);
      void client.invalidateQueries({ queryKey: ["annotation", workspaceId] });
    },
  });
  if (registered) return <p role="status" className="text-caption">{t(($) => $.annotation.registered)}</p>;
  return <Dialog open={open} onOpenChange={setOpen}>
    <DialogTrigger render={<Button variant="outline" />}>{t(($) => $.annotation.register)}</DialogTrigger>
    <DialogContent>
      <form className="space-y-4" onSubmit={(event) => {
        event.preventDefault();
        if (file) form.mutate(file);
      }}>
        <DialogHeader>
          <DialogTitle>{t(($) => $.annotation.register)}</DialogTitle>
          <DialogDescription>{t(($) => $.annotation.manifest_help)}</DialogDescription>
        </DialogHeader>
        <label className="block space-y-1 text-label">
          {t(($) => $.annotation.manifest)}
          <Input type="file" accept=".json,application/json" required onChange={(event) => setFile(event.target.files?.[0])} />
        </label>
        <details>
          <summary className="cursor-pointer text-caption">{t(($) => $.annotation.example)}</summary>
          <pre className="overflow-auto rounded-md border p-2 text-caption">{example}</pre>
        </details>
        {form.error && <p role="alert" className="break-words text-caption text-destructive">{form.error.message}</p>}
        <DialogFooter>
          <Button type="submit" disabled={!file || form.isPending}>{t(($) => $.annotation.register)}</Button>
        </DialogFooter>
      </form>
    </DialogContent>
  </Dialog>;
}

const example = JSON.stringify({
  specification: { version: "v1", labels: ["object"] },
  images: { "IMG-01": { path: "images/IMG-01.png" } },
}, null, 2);
