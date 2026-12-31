"use client";

import { displayText } from "../common/display-text";

import { useEffect, useId, useState } from "react";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { useDeleteTrainingWorkerOnboarding, useTrainingWorkerAction, useTrainingWorkerCredential } from "@multica/core/api/training-mutations";
import { trainingWorkerOnboardingConfigOptions, trainingWorkerOnboardingsOptions, trainingWorkersOptions } from "@multica/core/api/training-queries";
import type { TrainingWorker, TrainingWorkerOnboarding } from "@multica/core/api/training-schemas";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription,
  AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { TrainingWorkerOnboardingDialog } from "./training-worker-onboarding-dialog";
import { TrainingOfflineReadiness } from "./training-offline-readiness";
import { isOnline } from "./training-capacity";
import { useT } from "../i18n";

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
  return error instanceof Error ? displayText(error.message) : "Request failed";
}

function getCommandExpiry(onboarding: TrainingWorkerOnboarding) {
  if (onboarding.mode !== "command") return undefined;
  const expiresAt = onboarding.bootstrapCodeExpiresAt
    ? Date.parse(onboarding.bootstrapCodeExpiresAt)
    : Date.parse(onboarding.createdAt) + 15 * 60 * 1000;
  return Number.isFinite(expiresAt) ? expiresAt : undefined;
}

function isExpiredPendingCommand(onboarding: TrainingWorkerOnboarding, now = Date.now()) {
  if (onboarding.mode !== "command" || onboarding.state !== "pending") return false;
  const expiresAt = getCommandExpiry(onboarding);
  return expiresAt !== undefined && expiresAt <= now;
}

function canDeleteOnboarding({ state, errorMessage }: TrainingWorkerOnboarding) {
  return state === "succeeded" || state === "failed" ||
    (state === "cancelled" && errorMessage !== "token_revoke_pending");
}

function workerComputeType(worker: TrainingWorker) {
  return worker.hardware.compute_type || (worker.gpu_count > 0 ? "gpu" : "cpu");
}

export function TrainingWorkersTab() {
  const wsId = useWorkspaceId();
  const workers = useQuery(trainingWorkersOptions(wsId));
  return <TrainingWorkersPanel wsId={wsId} workers={workers} />;
}

export function TrainingWorkersPanel({ wsId, workers }: {
  wsId: string;
  workers: UseQueryResult<{ items: TrainingWorker[] }>;
}) {
  const { t } = useT("training");
  const { t: common } = useT("common");
  const { role } = useCurrentMember(wsId);
  const administrator = role === "owner" || role === "admin";
  const config = useQuery(trainingWorkerOnboardingConfigOptions(wsId, administrator));
  const onboardings = useQuery(trainingWorkerOnboardingsOptions(wsId, administrator));
  const recentOnboardings = onboardings.data?.items.slice(0, 5);
  const deleteHintId = useId();
  const removeOnboarding = useDeleteTrainingWorkerOnboarding(wsId);
  const [deletingId, setDeletingId] = useState<string>();
  const [historyClockNow, setHistoryClockNow] = useState(() => Date.now());
  const [name, setName] = useState("");
  const [labelText, setLabelText] = useState("");
  const [maxParallelJobs, setMaxParallelJobs] = useState("1");
  const [credential, setCredential] = useState("");
  const [copied, setCopied] = useState(false);
  const [tokenOpen, setTokenOpen] = useState(false);
  const [detailsId, setDetails] = useState<string | null>(null);
  const details = workers.data?.items.find(worker => worker.id === detailsId);
  const now = workers.dataUpdatedAt || historyClockNow;
  const [revoke, setRevoke] = useState<string | null>(null);
  const [onboardingOpen, setOnboardingOpen] = useState(false);
  const [selectedOnboardingId, setSelectedOnboardingId] = useState<string | undefined>();

  useEffect(() => {
    const nearestExpiry = onboardings.data?.items.reduce<number | undefined>((nearest, onboarding) => {
      if (onboarding.mode !== "command" || onboarding.state !== "pending") return nearest;
      const expiresAt = getCommandExpiry(onboarding);
      if (expiresAt === undefined || expiresAt <= Date.now()) return nearest;
      return nearest === undefined || expiresAt < nearest ? expiresAt : nearest;
    }, undefined);
    if (nearestExpiry === undefined) return;
    const timer = setTimeout(() => setHistoryClockNow(Date.now()), Math.max(0, nearestExpiry - Date.now()));
    return () => clearTimeout(timer);
  }, [historyClockNow, onboardings.data?.items]);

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
  function deleteRecord() {
    if (!deletingId || removeOnboarding.isPending) return;
    removeOnboarding.mutate(deletingId, {
      onSuccess: () => {
        if (selectedOnboardingId === deletingId) {
          setOnboardingOpen(false);
          setSelectedOnboardingId(undefined);
        }
        setDeletingId(undefined);
        toast.success(t($ => $.onboarding_deleted));
      },
    });
  }
  const onboardingStateLabel = (onboarding: TrainingWorkerOnboarding) => {
    if (isExpiredPendingCommand(onboarding, Math.max(historyClockNow, Date.now()))) return t($ => $.onboarding_history_expired);
    const state = onboarding.state;
    switch (state) {
      case "pending": return t($ => $.onboarding_state_pending);
      case "running": return t($ => $.onboarding_state_running);
      case "succeeded": return t($ => $.onboarding_state_succeeded);
      case "failed": return t($ => $.onboarding_state_failed);
      case "cancelled": return t($ => $.onboarding_state_cancelled);
      default: return t($ => $.onboarding_state_unknown, { state });
    }
  };

  return <section className="space-y-4" aria-label={t($ => $.workers_title)}>
    <header className="flex flex-wrap items-center justify-between gap-3">
      <h2 className="text-title-sm font-medium">{t($ => $.workers_title)}</h2>
      {administrator && <div className="flex flex-wrap gap-2">
        <Button onClick={() => { setSelectedOnboardingId(undefined); setOnboardingOpen(true); }}>{t($ => $.onboarding_title)}</Button>
        <Input aria-label={t($ => $.node_name)} placeholder={t($ => $.node_name)} value={name} onChange={event => setName(event.target.value)} className="max-w-44" />
        <Input aria-label={t($ => $.labels)} value={labelText} onChange={event => setLabelText(event.target.value)} placeholder={t($ => $.register_placeholder)} className="max-w-44" />
        <Input aria-label={t($ => $.slots)} type="number" min={1} max={64} value={maxParallelJobs} onChange={event => setMaxParallelJobs(event.target.value)} className="max-w-20" />
        <Button disabled={!name.trim() || !slotsValid || busy} aria-busy={create.isPending} onClick={register}>{t($ => $.register)}</Button>
      </div>}
    </header>
    {administrator && config.data && <TrainingOfflineReadiness config={config.data} />}
    {administrator && config.isError && <p role="alert">{t($ => $.onboarding_status_load_failed)} <Button variant="outline" size="sm" onClick={() => void config.refetch()}>{t($ => $.retry)}</Button></p>}
    {administrator && <p className="text-caption text-muted-foreground">{t($ => $.host_hint)}</p>}
    {workers.isPending && <p role="status">…</p>}
    {administrator && <p className="text-caption text-muted-foreground">{t($ => $.register_help)}</p>}
    {administrator && !slotsValid && <p role="alert" className="text-caption text-destructive">{t($ => $.slots_invalid)}</p>}
    {workers.isError && <p role="alert">{t($ => $.center.load_failed)} <Button variant="outline" size="sm" onClick={() => void workers.refetch()}>{t($ => $.retry)}</Button></p>}
    {workers.data?.items.length === 0 && <p className="text-body text-muted-foreground">{t($ => $.empty_workers)}</p>}
    {!!workers.data?.items.length && <div className="overflow-x-auto rounded-lg border">
      <table className="w-full text-left text-body [&_td]:px-2 [&_td]:py-3 [&_th]:whitespace-nowrap [&_th]:px-2">
        <thead><tr className="border-b bg-muted/30 text-caption"><th className="p-2">{t($ => $.node_name)}</th><th>{t($ => $.status)}</th><th>{t($ => $.labels)}</th><th>{t($ => $.compute_device)}</th><th>{t($ => $.free_memory)}</th><th>{t($ => $.slots)}</th><th>{t($ => $.worker_version)}</th><th>{t($ => $.heartbeat)}</th><th /></tr></thead>
        <tbody>{workers.data.items.map(worker => <tr key={worker.id} className="border-b last:border-0">
          <td className="p-2"><button className="underline underline-offset-2" onClick={() => setDetails(worker.id)}>{displayText(worker.node_name)}</button></td>
          <td>{worker.state === "active" ? (isOnline(worker, now) ? t($ => $.center.online) : t($ => $.center.offline)) : t($ => $.worker_state[worker.state])}</td><td>{displayText(Object.entries(worker.labels).map(([key, value]) => `${key}=${value}`).join(", ")) || "—"}</td>
          <td>{workerComputeType(worker) === "cpu" ? `${worker.hardware.cpu_count || "?"} ${t($ => $.cpu)}` : `${worker.gpu_count} ${t($ => $.gpu)}`}</td><td>{workerComputeType(worker) === "cpu" ? "—" : formatBytes(worker.hardware.gpus.reduce((sum, gpu) => sum + gpu.free_memory_bytes, 0))}</td>
          <td>{worker.active_jobs}/{worker.max_parallel_jobs}</td><td>{displayText(worker.worker_version) || "—"}</td><td>{worker.last_heartbeat_at || "—"}</td>
          <td className="space-x-1 whitespace-nowrap">{administrator && <>
            {worker.state !== "revoked" && <Button size="xs" variant="outline" disabled={busy} onClick={() => rotate(worker.id)}>{t($ => $.rotate)}</Button>}
            {worker.state === "draining" ? <Button size="xs" variant="outline" disabled={busy} onClick={() => runAction(worker.id, "resume")}>{t($ => $.resume)}</Button> : (worker.state === "active" || worker.state === "pending") && <Button size="xs" variant="outline" disabled={busy} onClick={() => runAction(worker.id, "drain")}>{t($ => $.drain)}</Button>}
            {worker.state !== "revoked" && <Button size="xs" variant="destructive" disabled={busy} onClick={() => setRevoke(worker.id)}>{t($ => $.revoke)}</Button>}
          </>}</td>
        </tr>)}</tbody>
      </table>
    </div>}
    {administrator && <section className="space-y-2" aria-label={t($ => $.onboarding_history_title)}>
      <h3 className="flex items-center gap-2 text-body font-medium">
        {t($ => $.onboarding_history_title)}
        {recentOnboardings && <Badge variant="secondary">{recentOnboardings.length}</Badge>}
      </h3>
      {onboardings.isPending && <p role="status">{t($ => $.onboarding_loading)}</p>}
      {onboardings.isError && <p role="alert" className="text-destructive">{t($ => $.onboarding_status_load_failed)}</p>}
      {recentOnboardings?.length === 0 && <p className="text-caption text-muted-foreground">{t($ => $.onboarding_empty)}</p>}
      {recentOnboardings?.some(item => !canDeleteOnboarding(item)) && (
        <p id={deleteHintId} className="text-caption text-muted-foreground">{t($ => $.onboarding_delete_disabled)}</p>
      )}
      {!!recentOnboardings?.length && <ul className="space-y-2">
        {recentOnboardings.map(onboarding => {
          const deletable = canDeleteOnboarding(onboarding);
          return <li key={onboarding.id} className="flex min-w-0 flex-wrap items-center justify-between gap-3 rounded-lg border p-3">
            <div className="min-w-0">
              <p className="break-words font-medium">{displayText(onboarding.nodeName || onboarding.targetHost) || `${t($ => $.onboarding_pending_target)} · ${onboarding.id.slice(0, 8)}`}</p>
              <p className="text-caption text-muted-foreground">{onboarding.mode === "command" ? t($ => $.onboarding_mode_command) : t($ => $.onboarding_mode_ssh)} · {onboardingStateLabel(onboarding)}</p>
            </div>
            <div className="flex items-center gap-2">
              <Button type="button" size="sm" variant="outline" onClick={() => { setSelectedOnboardingId(onboarding.id); setOnboardingOpen(true); }}>{t($ => $.onboarding_view_status)}</Button>
              <Button type="button" size="sm" variant="ghost" className="text-destructive"
                disabled={!deletable || removeOnboarding.isPending} aria-describedby={deletable ? undefined : deleteHintId}
                onClick={() => { removeOnboarding.reset(); setDeletingId(onboarding.id); }}>
                {common($ => $.delete)}
              </Button>
            </div>
          </li>;
        })}
      </ul>}
      <AlertDialog open={!!deletingId} onOpenChange={open => {
        if (!open && !removeOnboarding.isPending) setDeletingId(undefined);
      }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t($ => $.onboarding_delete_title)}</AlertDialogTitle>
            <AlertDialogDescription>{t($ => $.onboarding_delete_description)}</AlertDialogDescription>
          </AlertDialogHeader>
          {removeOnboarding.isError && <p role="alert" className="break-words text-destructive">{errorMessage(removeOnboarding.error)}</p>}
          <AlertDialogFooter>
            <AlertDialogCancel disabled={removeOnboarding.isPending}>{common($ => $.cancel)}</AlertDialogCancel>
            <AlertDialogAction variant="destructive" disabled={removeOnboarding.isPending} aria-busy={removeOnboarding.isPending} onClick={deleteRecord}>
              {removeOnboarding.isPending && <Spinner aria-hidden />}
              {common($ => $.delete)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>}
    {action.isError && <p role="alert" className="text-destructive">{errorMessage(action.error)}</p>}
    {create.isError && <p role="alert" className="text-destructive">{errorMessage(create.error)}</p>}
    {administrator && <Dialog open={tokenOpen} onOpenChange={open => { setTokenOpen(open); if (!open) { setCredential(""); setCopied(false); } }}>
      <DialogContent><DialogHeader><DialogTitle>{t($ => $.token_title)}</DialogTitle><DialogDescription>{t($ => $.token_warning)}</DialogDescription></DialogHeader>
        <code className="block break-all rounded bg-muted p-3 select-all">{credential}</code>
        <DialogFooter><Button variant="outline" onClick={() => void copyCredential()}>{copied ? t($ => $.copied) : t($ => $.copy)}</Button><Button onClick={() => { setTokenOpen(false); setCredential(""); setCopied(false); }}>{t($ => $.close)}</Button></DialogFooter>
      </DialogContent>
    </Dialog>}
    <Dialog open={!!details} onOpenChange={open => { if (!open) setDetails(null); }}>
      <DialogContent><DialogHeader><DialogTitle>{displayText(details?.node_name)}</DialogTitle><DialogDescription>{t($ => $.details)}</DialogDescription></DialogHeader>
        <dl className="space-y-3 text-body"><div><dt className="text-caption text-muted-foreground">{t($ => $.compute_device)}</dt><dd>{details && workerComputeType(details) === "cpu" ? `${details.hardware.cpu_count || "?"} ${t($ => $.cpu)}` : `${details?.gpu_count ?? 0} ${t($ => $.gpu)}`}</dd></div><div><dt className="text-caption text-muted-foreground">{t($ => $.gpus)}</dt><dd>{details?.hardware.gpus.map(gpu => `${gpu.model || "GPU"} · ${(gpu.memory_bytes / 1024 ** 3).toFixed(1)} GB`).join(", ") || details?.gpu_count}</dd></div>
          <div><dt className="text-caption text-muted-foreground">{t($ => $.p2p)}</dt><dd>{displayText(details?.hardware.p2p_summary) || (details?.hardware.p2p_matrix.length ? `${details.hardware.p2p_matrix.length} × ${details.hardware.p2p_matrix.length}` : "—")}</dd></div>
          {administrator && details && details.hardware.disk_free_bytes > 0 && <div><dt className="text-caption text-muted-foreground">{t($ => $.center.free_disk)}</dt><dd>{formatBytes(details.hardware.disk_free_bytes)}</dd></div>}
          <div><dt className="text-caption text-muted-foreground">{t($ => $.cache)}</dt><dd>{displayText(details?.hardware.pretrained_cache.join(", ")) || "—"}</dd></div>
          <div><dt className="text-caption text-muted-foreground">{t($ => $.recent_error)}</dt><dd>{displayText(details?.hardware.recent_error) || "—"}</dd></div>
        </dl>
      </DialogContent>
    </Dialog>
    {administrator && <Dialog open={!!revoke} onOpenChange={open => { if (!open) setRevoke(null); }}>
      <DialogContent><DialogHeader><DialogTitle>{t($ => $.revoke)}</DialogTitle><DialogDescription>{t($ => $.revoke_confirm)}</DialogDescription></DialogHeader>
        <DialogFooter><Button variant="outline" onClick={() => setRevoke(null)}>{t($ => $.close)}</Button><Button variant="destructive" disabled={action.isPending} onClick={() => revoke && runAction(revoke, "revoke")}>{t($ => $.revoke)}</Button></DialogFooter>
      </DialogContent>
    </Dialog>}
    {administrator && <TrainingWorkerOnboardingDialog
      wsId={wsId}
      open={onboardingOpen}
      initialOnboardingId={selectedOnboardingId}
      onOpenChange={open => { setOnboardingOpen(open); if (!open) setSelectedOnboardingId(undefined); }}
    />}
  </section>;
}
