"use client";

import { useDeferredValue, useRef, useState, type FormEvent } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { assetKeys, assetTrainingCapabilitiesOptions, assetTrainingApprovalOptions, type AssetDetail, type AssetRecord, type AssetTrainingCapabilities, type AssetTrainingRun, type AssetTrainingSpec } from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { trainingProcessKeys } from "@multica/core/ontology";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Dialog, DialogTrigger, DialogContent, DialogHeader, DialogTitle, DialogDescription, DialogFooter, DialogClose } from "@multica/ui/components/ui/dialog";
import { AlertDialog, AlertDialogTrigger, AlertDialogContent, AlertDialogHeader, AlertDialogTitle, AlertDialogDescription, AlertDialogFooter, AlertDialogCancel } from "@multica/ui/components/ui/alert-dialog";
import { AppLink } from "../navigation";
import { useLocale, useT } from "../i18n";
import { AssetField, AssetSelect, useAssetError } from "./asset-controls";

const activeStates = new Set(["queued", "preparing", "running", "collecting", "cancelling"]);
export function AssetTrainingPanel({ detail, admin, userId }: { detail: AssetDetail; admin: boolean; userId?: string }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const { asset, version } = detail;
  const capabilities = useQuery(assetTrainingCapabilitiesOptions(wsId));
  const approval = useQuery({ ...assetTrainingApprovalOptions(wsId, asset.id, version.id), enabled: asset.kind === "dataset" });
  const runs = useInfiniteQuery({ queryKey: [...assetKeys.detail(wsId, asset.id, version.id), "training-runs"], initialPageParam: "",
    queryFn: ({ pageParam }) => api.listAssetTrainingRuns(wsId, version.id, pageParam), getNextPageParam: page => page.nextCursor || undefined,
    refetchInterval: query => query.state.data?.pages.some(p => p.items.some(r => activeStates.has(r.state))) ? 5000 : false });
  const eligible = asset.kind === "dataset" && !asset.archivedAt && version.publicationStatus === "published" && version.verificationStatus === "verified" && version.filesManaged && !!version.manifestDigest;
  const authorized = !!approval.data?.approval && !approval.data.approval.revokedAt && approval.data.approval.manifestDigest === version.manifestDigest;
  return <section className="space-y-3" aria-label={t($ => $.training.title)}>
    <h2 className="text-title-sm font-medium">{t($ => $.training.title)}</h2>
    {capabilities.isSuccess && !capabilities.data.enabled && <p className="text-body text-muted-foreground">{t($ => $.training.disabled)}</p>}
    {capabilities.isError && <Retry onClick={() => capabilities.refetch()} />}
    {asset.kind === "dataset" && <div className="space-y-2">
      <p className="text-body">{authorized ? t($ => $.training.authorized) : t($ => $.training.not_authorized)}</p>
      {approval.data?.approval && <p className="whitespace-pre-wrap break-words text-caption text-muted-foreground">{approval.data.approval.rationale}</p>}
      {approval.isError && <Retry onClick={() => approval.refetch()} />}
      {!eligible && <p className="text-caption text-muted-foreground">{t($ => $.training.prerequisites)}</p>}
      <div className="flex flex-wrap gap-2">
        {admin && eligible && approval.isSuccess && <TrainingApprovalDialog detail={detail} revoke={authorized} />}
        {eligible && authorized && capabilities.data?.enabled && <TrainingSubmitDialog detail={detail} capabilities={capabilities.data} />}
      </div>
    </div>}
    {runs.isPending && <p role="status">{t($ => $.loading)}</p>}
    {runs.isError && <Retry onClick={() => runs.refetch()} />}
    {runs.isSuccess && !runs.data.pages.some(p => p.items.length) && <p className="text-body text-muted-foreground">{t($ => $.training.no_runs)}</p>}
    {runs.data?.pages.flatMap(p => p.items).map(run => <TrainingRunCard key={run.id} run={run} canCancel={admin || run.actorId === userId} />)}
    {runs.hasNextPage && <Button variant="outline" disabled={runs.isFetchingNextPage} onClick={() => runs.fetchNextPage()}>{t($ => $.more)}</Button>}
    {asset.kind === "model" && <EvaluationList detail={detail} />}
  </section>;
}
function Retry({ onClick }: { onClick: () => unknown }) {
  const { t } = useT("assets");
  return <p role="alert" className="text-body text-destructive">{t($ => $.error)} <Button variant="outline" onClick={onClick}>{t($ => $.retry)}</Button></p>;
}
function TrainingApprovalDialog({ detail, revoke }: { detail: AssetDetail; revoke: boolean }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const client = useQueryClient();
  const errorLabel = useAssetError();
  const [open, setOpen] = useState(false);
  const [rationale, setRationale] = useState("");
  const mutation = useMutation({ mutationFn: () => api.setAssetTrainingApproval(wsId, detail.asset.id, detail.version.id, detail.version.manifestDigest!, !revoke, rationale.trim()),
    onSuccess: async () => { await client.invalidateQueries({ queryKey: assetKeys.all(wsId) }); setOpen(false); } });
  const title = revoke ? t($ => $.training.revoke) : t($ => $.training.authorize);
  return <Dialog open={open} onOpenChange={next => { if (!mutation.isPending) setOpen(next); }}>
    <DialogTrigger render={<Button size="sm" variant="outline" />}>{title}</DialogTrigger>
    <DialogContent><DialogHeader><DialogTitle>{title}</DialogTitle><DialogDescription>{revoke ? t($ => $.training.revoke_help) : t($ => $.training.approval_help)}</DialogDescription></DialogHeader>
      <p className="break-all font-mono text-caption">{detail.version.manifestDigest}</p>
      {!revoke && <AssetField label={t($ => $.training.rationale)}>{id => <Textarea id={id} value={rationale} maxLength={2000} minLength={10} disabled={mutation.isPending} onChange={e => setRationale(e.target.value)} />}</AssetField>}
      {mutation.isError && <p role="alert" className="text-body text-destructive">{errorLabel(mutation.error)}</p>}
      <DialogFooter><DialogClose render={<Button variant="outline" disabled={mutation.isPending} />}>{t($ => $.cancel)}</DialogClose>
        <Button disabled={mutation.isPending || (!revoke && rationale.trim().length < 10)} aria-busy={mutation.isPending} onClick={() => mutation.mutate()}>{title}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>;
}
function TrainingSubmitDialog({ detail, capabilities }: { detail: AssetDetail; capabilities: AssetTrainingCapabilities }) {
  const { t } = useT("assets");
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  return <Dialog open={open} onOpenChange={next => { if (!busy) setOpen(next); }}>
    <DialogTrigger render={<Button size="sm" />}>{t($ => $.training.submit)}</DialogTrigger>
    <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-2xl" showCloseButton={!busy}>
      <DialogHeader><DialogTitle>{t($ => $.training.submit)}</DialogTitle><DialogDescription>{t($ => $.training.submit_help)}</DialogDescription></DialogHeader>
      {open && <TrainingForm detail={detail} capabilities={capabilities} onBusy={setBusy} onSaved={() => setOpen(false)} />}
    </DialogContent>
  </Dialog>;
}
function TrainingForm({ detail, capabilities, onBusy, onSaved }: { detail: AssetDetail; capabilities: AssetTrainingCapabilities; onBusy: (busy: boolean) => void; onSaved: () => void }) {
  const { t } = useT("assets");
  const errorLabel = useAssetError();
  const wsId = useWorkspaceId();
  const client = useQueryClient();
  const [runnerId, setRunnerId] = useState(capabilities.runners[0]?.id ?? "");
  const runner = capabilities.runners.find(r => r.id === runnerId);
  const [outputName, setOutputName] = useState("");
  const [framework, setFramework] = useState("");
  const [config, setConfig] = useState("{}");
  const [timeoutSeconds, setTimeoutSeconds] = useState(86400);
  const [baseModel, setBaseModel] = useState<AssetRecord | null>(null);
  const [evaluation, setEvaluation] = useState<AssetRecord | null>(null);
  const [split, setSplit] = useState("");
  const [protocol, setProtocol] = useState("");
  const [evaluationCode, setEvaluationCode] = useState("");
  const [localError, setLocalError] = useState("");
  const intent = useRef<{ payload: string; token: string } | null>(null);
  const submit = useMutation({ mutationFn: async (spec: AssetTrainingSpec) => {
    const payload = JSON.stringify(spec);
    if (!intent.current || intent.current.payload !== payload) intent.current = { payload, token: crypto.randomUUID() };
    return api.submitAssetTraining(wsId, spec, intent.current.token);
  }, onMutate: () => onBusy(true), onSettled: () => onBusy(false),
  onSuccess: async () => { await client.invalidateQueries({ queryKey: assetKeys.all(wsId) }); onSaved(); } });
  function save(event: FormEvent) {
    event.preventDefault(); setLocalError("");
    let parsed: unknown;
    try { parsed = JSON.parse(config); } catch { setLocalError(t($ => $.training.invalid_config)); return; }
    if (!parsed || Array.isArray(parsed) || typeof parsed !== "object" || config.length > 64 * 1024 || !runner) { setLocalError(t($ => $.training.invalid_config)); return; }
    submit.mutate({ runnerId, dataset: { versionId: detail.version.id, manifestDigest: detail.version.manifestDigest! },
      ...(baseModel ? { baseModel: { versionId: baseModel.version.id, manifestDigest: baseModel.version.manifestDigest! } } : {}),
      ...(evaluation ? { evaluation: { versionId: evaluation.version.id, manifestDigest: evaluation.version.manifestDigest! }, evaluationSplit: split, evaluationProtocol: protocol, evaluationCodeSHA256: evaluationCode } : {}),
      codeSHA256: runner.codeSHA256, environmentSHA256: runner.environmentSHA256, config: Object.fromEntries(Object.entries(parsed)),
      outputName: outputName.trim(), framework, taskType: detail.version.metadata.taskType, timeoutSeconds });
  }
  return <form className="space-y-4" onSubmit={save}>
    <fieldset disabled={submit.isPending} className="min-w-0 space-y-4">
      <p className="break-all text-caption">{detail.asset.name} · {detail.version.label} · {detail.version.manifestDigest}</p>
      <AssetSelect label={t($ => $.training.runner)} value={runnerId} onChange={setRunnerId} options={capabilities.runners.map(r => ({ value: r.id, label: r.id }))} />
      {runner && <dl className="space-y-2 break-all font-mono text-caption"><div><dt>{t($ => $.training.code)}</dt><dd>{runner.codeSHA256}</dd></div><div><dt>{t($ => $.training.environment)}</dt><dd>{runner.environmentSHA256}</dd></div></dl>}
      <div className="grid gap-3 sm:grid-cols-2">
        <AssetField label={t($ => $.training.output_name)}>{id => <Input id={id} value={outputName} maxLength={200} required onChange={e => setOutputName(e.target.value)} />}</AssetField>
        <AssetField label={t($ => $.framework)}>{id => <Input id={id} value={framework} maxLength={200} onChange={e => setFramework(e.target.value)} />}</AssetField>
      </div>
      <VersionPicker kind="model" title={t($ => $.training.optional_base)} value={baseModel} onChange={setBaseModel} />
      <VersionPicker kind="dataset" title={t($ => $.training.optional_evaluation)} value={evaluation} onChange={setEvaluation} />
      {evaluation && <div className="space-y-3">
        <AssetField label={t($ => $.training.evaluation_split)}>{id => <Input id={id} value={split} maxLength={200} required onChange={e => setSplit(e.target.value)} />}</AssetField>
        <AssetField label={t($ => $.training.protocol)}>{id => <Textarea id={id} value={protocol} maxLength={2000} required onChange={e => setProtocol(e.target.value)} />}</AssetField>
        <AssetField label={t($ => $.training.evaluation_code)}>{id => <Input id={id} value={evaluationCode} pattern="[a-f0-9]{64}" required onChange={e => setEvaluationCode(e.target.value)} />}</AssetField>
        <p className="text-caption text-muted-foreground">{t($ => $.training.evaluation_approval)}</p>
      </div>}
      <AssetField label={t($ => $.training.config)}>{id => <Textarea id={id} value={config} maxLength={65536} rows={5} className="font-mono" required onChange={e => setConfig(e.target.value)} />}</AssetField>
      <p className="text-caption text-muted-foreground">{t($ => $.training.no_secrets)}</p>
      <AssetField label={t($ => $.training.timeout)}>{id => <Input id={id} type="number" min={60} max={604800} value={timeoutSeconds} required onChange={e => setTimeoutSeconds(Number(e.target.value))} />}</AssetField>
    </fieldset>
    {(localError || submit.isError) && <p role="alert" className="text-body text-destructive">{localError || errorLabel(submit.error)}</p>}
    <DialogFooter><DialogClose render={<Button variant="outline" disabled={submit.isPending} />}>{t($ => $.cancel)}</DialogClose><Button type="submit" disabled={submit.isPending || !runner} aria-busy={submit.isPending}>{t($ => $.training.submit)}</Button></DialogFooter>
  </form>;
}
function VersionPicker({ kind, title, value, onChange }: { kind: "dataset" | "model"; title: string; value: AssetRecord | null; onChange: (v: AssetRecord | null) => void }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const [search, setSearch] = useState("");
  const deferredSearch = useDeferredValue(search);
  const choices = useInfiniteQuery({ queryKey: [...assetKeys.all(wsId), "training-choices", kind, deferredSearch], initialPageParam: "",
    queryFn: ({ pageParam }) => api.listAssets(wsId, { kind, publication: "published", verification: "verified", search: deferredSearch }, pageParam), getNextPageParam: page => page.nextCursor || undefined });
  const items = choices.data?.pages.flatMap(p => p.items).filter(r => r.version.filesManaged && r.version.manifestDigest && !r.asset.archivedAt) ?? [];
  if (value && !items.some(i => i.version.id === value.version.id)) items.unshift(value);
  return <div className="space-y-2">
    <AssetField label={title}>{id => <Input id={id} value={search} onChange={e => setSearch(e.target.value)} />}</AssetField>
    <AssetSelect label={t($ => $.version)} value={value?.version.id ?? ""} onChange={id => onChange(items.find(i => i.version.id === id) ?? null)} options={[{ value: "", label: t($ => $.none) }, ...items.map(i => ({ value: i.version.id, label: `${i.asset.name} · ${i.version.label}` }))]} />
    {value && <p className="break-all font-mono text-caption">{value.version.id} · {value.version.manifestDigest}</p>}
    {choices.isPending && <p role="status">{t($ => $.loading)}</p>}
    {choices.isError && <Retry onClick={() => choices.refetch()} />}
    {choices.hasNextPage && <Button type="button" variant="outline" disabled={choices.isFetchingNextPage} onClick={() => choices.fetchNextPage()}>{t($ => $.more)}</Button>}
  </div>;
}
export function TrainingRunCard({ run, canCancel = false }: { run: AssetTrainingRun; canCancel?: boolean }) {
  const { t } = useT("assets");
  const { t: tOntology } = useT("ontology");
  const locale = useLocale();
  const paths = useWorkspacePaths();
  const context = run.processContext;
  const labels: Record<string, string> = { queued: t($ => $.training.queued), preparing: t($ => $.training.preparing), running: t($ => $.training.running), collecting: t($ => $.training.collecting), cancelling: t($ => $.training.cancelling), succeeded: t($ => $.training.succeeded), failed: t($ => $.training.failed), cancelled: t($ => $.training.cancelled), unknown: t($ => $.unknown) };
  const roles: Record<string, string> = { dataset: t($ => $.dataset), base_model: t($ => $.base_model), evaluation: t($ => $.training.evaluation) };
  const reasons = {
    executor_result_unknown: t($ => $.training.recovery.result_unknown),
    terminal_result_changed: t($ => $.training.recovery.result_changed),
    cancellation_too_late: t($ => $.training.recovery.too_late),
    executor_protocol: t($ => $.training.recovery.protocol_error),
    authorization_lost: t($ => $.training.recovery.authority_lost),
    timeout: t($ => $.training.recovery.timeout),
    input_integrity: t($ => $.training.recovery.input_integrity),
    output_integrity: t($ => $.training.recovery.output_integrity),
    input_unavailable: t($ => $.training.recovery.input_unavailable),
    output_unavailable: t($ => $.training.recovery.output_unavailable),
  };
  const reason = Object.entries(reasons).find(([code]) => code === run.errorCode)?.[1];
  const active = activeStates.has(run.state);
  const stateLabel = run.state === "running" && run.executorState === "queued" ? labels.queued : labels[run.state];
  const canCheck = !!context && run.state !== "queued" && !!run.errorCode;
  return <article className="space-y-3 rounded-lg border p-3 text-body">
    <div className="flex flex-wrap items-center justify-between gap-2"><h3 className="break-all font-medium">{run.runnerId} · {stateLabel}</h3><time className="text-caption text-muted-foreground" dateTime={run.createdAt}>{new Date(run.createdAt).toLocaleString(locale)}</time></div>
    {context && run.executorState && run.executorObservedAt && <p className="text-caption text-muted-foreground">
      {t($ => $.training.recovery.observed, { state: labels[run.executorState], time: new Date(run.executorObservedAt).toLocaleString(locale) })}
    </p>}
    <ul className="space-y-1">{run.inputs.map(input => <li key={input.role}><AppLink className="break-all underline" href={paths.assetDetail(input.assetId, input.versionId)}>{roles[input.role] ?? t($ => $.unknown)} · {input.versionId}</AppLink></li>)}</ul>
    {run.outputAssetId && run.outputVersionId && (!context || run.state === "succeeded") && <AppLink className="inline-block underline" href={paths.assetDetail(run.outputAssetId, run.outputVersionId)}>{t($ => $.training.candidate)}</AppLink>}
    <details><summary className="cursor-pointer text-caption">{t($ => $.training.provenance)}</summary><dl className="mt-2 space-y-2 break-all font-mono text-caption">{[
      [t($ => $.training.run_id), run.id], [t($ => $.training.spec_digest), run.specDigest], [t($ => $.training.config_digest), run.configSHA256],
      [t($ => $.training.code), run.codeSHA256], [t($ => $.training.environment), run.environmentSHA256],
      ...run.inputs.map(input => [roles[input.role] ?? t($ => $.unknown), input.manifestDigest]),
      ...(context ? [
        [t($ => $.training.submission_intent), context.initiatingOperationId],
        [t($ => $.training.external_job), run.externalJobId],
        [t($ => $.training.initiating_agent), context.initiatingAgentId],
        [t($ => $.training.initiating_task), context.initiatingTaskId],
        [t($ => $.training.plan_approval), `${context.g3ApproverId} · ${context.planReviewId}`],
        [t($ => $.training.input_approval), `${context.inputApproverId} · ${context.inputApprovalId}`],
        [t($ => $.training.plan_digest), context.planDigest],
        [t($ => $.training.scope_digest), context.inputScopeDigest],
        [t($ => $.training.execution_binding), `${context.bindingId} · ${context.bindingRevision} · ${context.ontologyDigest} · ${context.behaviorId} · ${context.connectorVersion}`],
        [tOntology($ => $.plan.budget), `${tOntology($ => $.plan.cpus)} ${context.resources.cpus} · ${tOntology($ => $.plan.memory)} ${context.resources.memoryMiB} · ${tOntology($ => $.plan.gpus)} ${context.resources.gpus}`],
        [tOntology($ => $.plan.stop), context.stopConditions],
      ] : []),
    ].map(([title, value], index) => value && <div key={`${title}-${index}`}><dt>{title}</dt><dd>{value}</dd></div>)}</dl></details>
    {run.errorCode && !["user_requested", "workspace_deleted", "cancellation_pending"].includes(run.errorCode) &&
      <p className="text-caption text-muted-foreground">{reason ?? t($ => $.training.run_error)}</p>}
    {canCancel && active && (run.state !== "cancelling" || canCheck) && <div className="flex flex-wrap items-center gap-2">
      {run.state !== "cancelling" && <TrainingCancelDialog runId={run.id} />}
      {canCheck && <TrainingReconcileButton runId={run.id} />}
    </div>}
  </article>;
}

function useRefreshTrainingRuns(wsId: string) {
  const client = useQueryClient();
  return () => Promise.all([
    client.invalidateQueries({ queryKey: assetKeys.all(wsId) }),
    client.invalidateQueries({ queryKey: [...trainingProcessKeys.all(wsId), "runs"] }),
  ]);
}

function TrainingReconcileButton({ runId }: { runId: string }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const refresh = useRefreshTrainingRuns(wsId);
  const errorLabel = useAssetError();
  const check = useMutation({ mutationFn: () => api.reconcileProcessTrainingRun(wsId, runId), onSuccess: refresh });
  return <>
    <Button size="sm" variant="outline" disabled={check.isPending} aria-busy={check.isPending} onClick={() => check.mutate()}>{t($ => $.training.recovery.check)}</Button>
    {check.isSuccess && <p role="status" className="text-caption">{t($ => $.training.recovery.check_queued)}</p>}
    {check.isError && <p role="alert" className="text-caption">{errorLabel(check.error)}</p>}
  </>;
}

function TrainingCancelDialog({ runId }: { runId: string }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const refresh = useRefreshTrainingRuns(wsId);
  const [open, setOpen] = useState(false);
  const errorLabel = useAssetError();
  const cancel = useMutation({ mutationFn: () => api.cancelAssetTraining(wsId, runId), onSuccess: async () => { setOpen(false); await refresh(); } });
  return <AlertDialog open={open} onOpenChange={v => { if (!cancel.isPending) setOpen(v); }}>
    <AlertDialogTrigger render={<Button size="sm" variant="outline" />}>{t($ => $.training.cancel)}</AlertDialogTrigger>
    <AlertDialogContent><AlertDialogHeader><AlertDialogTitle>{t($ => $.training.cancel)}</AlertDialogTitle><AlertDialogDescription>{t($ => $.training.cancel_help)}</AlertDialogDescription></AlertDialogHeader>
      {cancel.isError && <p role="alert">{errorLabel(cancel.error)}</p>}
      <AlertDialogFooter><AlertDialogCancel disabled={cancel.isPending}>{t($ => $.close)}</AlertDialogCancel><Button disabled={cancel.isPending} onClick={() => cancel.mutate()}>{t($ => $.training.cancel)}</Button></AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>;
}
function EvaluationList({ detail }: { detail: AssetDetail }) {
  const { t } = useT("assets");
  const wsId = useWorkspaceId();
  const evaluations = useQuery({ queryKey: [...assetKeys.detail(wsId, detail.asset.id, detail.version.id), "evaluations"], queryFn: () => api.getAssetEvaluations(wsId, detail.asset.id, detail.version.id) });
  return <div className="space-y-3"><h3 className="text-body font-medium">{t($ => $.training.evaluation)}</h3>
    {evaluations.isError && <Retry onClick={() => evaluations.refetch()} />}
    {evaluations.isSuccess && !evaluations.data.items.length && <p className="text-caption text-muted-foreground">{t($ => $.none)}</p>}
    {evaluations.data?.items.map(item => <dl key={item.id} className="space-y-2 rounded-lg border p-3 text-caption">
      <div><dt>{t($ => $.training.source)}</dt><dd>{item.source === "executor_reported" ? t($ => $.training.executor_reported) : t($ => $.unknown)}</dd></div>
      {[[t($ => $.training.run_id), item.trainingRunId], [t($ => $.dataset), item.datasetVersionId], [t($ => $.manifest), item.datasetManifest], [t($ => $.training.evaluation_split), item.split], [t($ => $.training.protocol), item.protocol], [t($ => $.training.code), item.codeSHA256], [t($ => $.training.environment), item.environmentSHA256], [t($ => $.training.device), item.device], [t($ => $.evaluation_context), item.contextDigest], ...Object.entries(item.metrics).map(([key, value]) => [key, String(value)])].map(([label, value]) => <div key={label}><dt className="text-muted-foreground">{label}</dt><dd className="break-all">{value}</dd></div>)}
    </dl>)}
  </div>;
}
