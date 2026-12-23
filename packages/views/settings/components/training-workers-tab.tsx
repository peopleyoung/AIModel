"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { useTrainingWorkerAction, useTrainingWorkerCredential } from "@multica/core/api/training-mutations";
import { trainingWorkersOptions } from "@multica/core/api/training-queries";
import type { TrainingWorker } from "@multica/core/api/training-schemas";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

function formatBytes(value: number) {
  if (!Number.isFinite(value) || value <= 0) return "0 MiB";
  const units = ["B", "KiB", "MiB", "GiB"];
  let index = 0;
  let current = value;
  while (current >= 1024 && index < units.length - 1) {
    current /= 1024;
    index += 1;
  }
  return `${current.toFixed(index > 1 ? 1 : 0)} ${units[index]}`;
}

function errorMessage(error: unknown) {
  return error instanceof Error ? error.message : "Request failed";
}

export function TrainingWorkersTab() {
  const { t } = useT("training");
  const wsId = useWorkspaceId();
  const { role } = useCurrentMember(wsId);
  const administrator = role === "owner" || role === "admin";
  const workers = useQuery(trainingWorkersOptions(wsId));
  const [name, setName] = useState("");
  const [labelText, setLabelText] = useState("");
  const [maxParallelJobs, setMaxParallelJobs] = useState("1");
  const [credential, setCredential] = useState("");
  const [copied, setCopied] = useState(false);
  const [tokenOpen, setTokenOpen] = useState(false);
  const [details, setDetails] = useState<TrainingWorker | null>(null);
  const [revoke, setRevoke] = useState<string | null>(null);
  const create = useTrainingWorkerCredential(wsId, token => { setCredential(token); setTokenOpen(true); });
  const action = useTrainingWorkerAction(wsId);
  const slots = Number(maxParallelJobs);
  const slotsValid = Number.isInteger(slots) && slots >= 1 && slots <= 64;

  const register = () => {
    const labels = Object.fromEntries(labelText.split(",").map(value => value.trim()).filter(Boolean).map(value => {
      const parts = value.split("=");
      const key = parts.shift()?.trim() ?? "";
      return [key, parts.join("=").trim()];
    }).filter(([key, value]) => key && value));
    if (!slotsValid) return;
    create.mutate({ node_name: name.trim(), labels, max_parallel_jobs: slots, hardware: { ordered_indices: [], gpus: [], p2p_matrix: [], host_memory_bytes: 0, disk_free_bytes: 0 } }, { onSuccess: () => { setName(""); setLabelText(""); setMaxParallelJobs("1"); } });
  };
  const rotate = (workerId: string) => create.mutate({ workerId });
  const runAction = (workerId: string, next: "drain" | "resume" | "revoke") => action.mutate({ workerId, action: next }, { onSuccess: () => setRevoke(null) });
  const busy = create.isPending || action.isPending;
  const copyCredential = async () => {
    if (!credential) return;
    let copiedSuccessfully = false;
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(credential);
        copiedSuccessfully = true;
      } else {
        throw new Error("clipboard unavailable");
      }
    } catch {
      const textarea = document.createElement("textarea");
      textarea.value = credential;
      textarea.setAttribute("readonly", "");
      textarea.style.position = "fixed";
      textarea.style.opacity = "0";
      document.body.appendChild(textarea);
      textarea.select();
      try { copiedSuccessfully = document.execCommand("copy"); } finally { textarea.remove(); }
    }
    if (copiedSuccessfully) setCopied(true);
  };

  return <section className="space-y-4" aria-label={t($ => $.workers_title)}>
    <header className="flex flex-wrap items-center justify-between gap-3">
      <h2 className="text-title-sm font-medium">{t($ => $.workers_title)}</h2>
      {administrator && <div className="flex gap-2">
        <Input aria-label={t($ => $.node_name)} value={name} onChange={event => setName(event.target.value)} className="max-w-44" />
        <Input aria-label={t($ => $.labels)} value={labelText} onChange={event => setLabelText(event.target.value)} placeholder={t($ => $.register_placeholder)} className="max-w-44" />
        <Input aria-label={t($ => $.slots)} type="number" min={1} max={64} value={maxParallelJobs} onChange={event => setMaxParallelJobs(event.target.value)} className="max-w-20" />
        <Button disabled={!name.trim() || !slotsValid || busy} aria-busy={create.isPending} onClick={register}>{t($ => $.register)}</Button>
      </div>}
    </header>
    <p className="text-caption text-muted-foreground">{t($ => $.host_hint)}</p>
    {workers.isPending && <p role="status">…</p>}
    {administrator && <p className="text-caption text-muted-foreground">{t($ => $.register_help)}</p>}
    {administrator && !slotsValid && <p role="alert" className="text-caption text-destructive">{t($ => $.slots_invalid)}</p>}
    {workers.isError && <p role="alert">{errorMessage(workers.error)}</p>}
    {workers.data?.items.length === 0 && <p className="text-body text-muted-foreground">{t($ => $.empty_workers)}</p>}
    {!!workers.data?.items.length && <div className="overflow-x-auto rounded-lg border">
      <table className="w-full text-left text-body">
        <thead><tr className="border-b bg-muted/30 text-caption"><th className="p-2">{t($ => $.node_name)}</th><th>{t($ => $.status)}</th><th>{t($ => $.labels)}</th><th>{t($ => $.gpus)}</th><th>{t($ => $.free_memory)}</th><th>{t($ => $.slots)}</th><th>{t($ => $.worker_version)}</th><th>{t($ => $.heartbeat)}</th><th /></tr></thead>
        <tbody>{workers.data.items.map(worker => <tr key={worker.id} className="border-b last:border-0">
          <td className="p-2"><button className="underline underline-offset-2" onClick={() => setDetails(worker)}>{worker.node_name}</button></td>
          <td>{worker.state}</td><td>{Object.entries(worker.labels).map(([key, value]) => `${key}=${value}`).join(", ") || "—"}</td>
          <td>{worker.gpu_count}</td><td>{formatBytes(worker.hardware.gpus.reduce((sum, gpu) => sum + gpu.free_memory_bytes, 0))}</td>
          <td>{worker.active_jobs}/{worker.max_parallel_jobs}</td><td>{worker.worker_version || "—"}</td><td>{worker.last_heartbeat_at || "—"}</td>
          <td className="space-x-1 whitespace-nowrap">{administrator && <>
            {worker.state !== "revoked" && <Button size="xs" variant="outline" disabled={busy} onClick={() => rotate(worker.id)}>{t($ => $.rotate)}</Button>}
            {worker.state === "draining" ? <Button size="xs" variant="outline" disabled={busy} onClick={() => runAction(worker.id, "resume")}>{t($ => $.resume)}</Button> : worker.state === "active" && <Button size="xs" variant="outline" disabled={busy} onClick={() => runAction(worker.id, "drain")}>{t($ => $.drain)}</Button>}
            {worker.state !== "revoked" && <Button size="xs" variant="destructive" disabled={busy} onClick={() => setRevoke(worker.id)}>{t($ => $.revoke)}</Button>}
          </>}</td>
        </tr>)}</tbody>
      </table>
    </div>}
    {action.isError && <p role="alert" className="text-destructive">{errorMessage(action.error)}</p>}
    {create.isError && <p role="alert" className="text-destructive">{errorMessage(create.error)}</p>}
    <Dialog open={tokenOpen} onOpenChange={open => { setTokenOpen(open); if (!open) { setCredential(""); setCopied(false); } }}>
      <DialogContent><DialogHeader><DialogTitle>{t($ => $.token_title)}</DialogTitle><DialogDescription>{t($ => $.token_warning)}</DialogDescription></DialogHeader>
        <code className="block break-all rounded bg-muted p-3 select-all">{credential}</code>
        <DialogFooter><Button variant="outline" onClick={() => void copyCredential()}>{copied ? t($ => $.copied) : t($ => $.copy)}</Button><Button onClick={() => { setTokenOpen(false); setCredential(""); setCopied(false); }}>{t($ => $.close)}</Button></DialogFooter>
      </DialogContent>
    </Dialog>
    <Dialog open={!!details} onOpenChange={open => { if (!open) setDetails(null); }}>
      <DialogContent><DialogHeader><DialogTitle>{details?.node_name}</DialogTitle><DialogDescription>{t($ => $.details)}</DialogDescription></DialogHeader>
        <dl className="space-y-3 text-body"><div><dt className="text-caption text-muted-foreground">{t($ => $.gpus)}</dt><dd>{details?.hardware.gpus.map(gpu => `${gpu.model || "GPU"} · ${(gpu.memory_bytes / 1024 ** 3).toFixed(1)} GB`).join(", ") || details?.gpu_count}</dd></div>
          <div><dt className="text-caption text-muted-foreground">{t($ => $.p2p)}</dt><dd>{details?.hardware.p2p_summary || (details?.hardware.p2p_matrix.length ? `${details.hardware.p2p_matrix.length} × ${details.hardware.p2p_matrix.length}` : "—")}</dd></div>
          <div><dt className="text-caption text-muted-foreground">{t($ => $.cache)}</dt><dd>{details?.hardware.pretrained_cache.join(", ") || "—"}</dd></div>
          <div><dt className="text-caption text-muted-foreground">{t($ => $.recent_error)}</dt><dd>{details?.hardware.recent_error || "—"}</dd></div>
        </dl>
      </DialogContent>
    </Dialog>
    <Dialog open={!!revoke} onOpenChange={open => { if (!open) setRevoke(null); }}>
      <DialogContent><DialogHeader><DialogTitle>{t($ => $.revoke)}</DialogTitle><DialogDescription>{t($ => $.revoke_confirm)}</DialogDescription></DialogHeader>
        <DialogFooter><Button variant="outline" onClick={() => setRevoke(null)}>{t($ => $.close)}</Button><Button variant="destructive" disabled={action.isPending} onClick={() => revoke && runAction(revoke, "revoke")}>{t($ => $.revoke)}</Button></DialogFooter>
      </DialogContent>
    </Dialog>
  </section>;
}
