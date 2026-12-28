"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { errorCode } from "@multica/core/api";
import type { TrainingWorkerOnboarding, TrainingWorkerOnboardingInput } from "@multica/core/api/training-schemas";
import {
  trainingKeys,
  trainingWorkerOptions,
  trainingWorkerOnboardingConfigOptions,
  trainingWorkerOnboardingOptions,
} from "@multica/core/api/training-queries";
import {
  useCancelTrainingWorkerOnboarding,
  useCreateTrainingWorkerOnboarding,
} from "@multica/core/api/training-mutations";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Check, Circle, Eye, EyeOff, LoaderCircle, OctagonAlert } from "lucide-react";
import { useT } from "../i18n";
import {
  validateTrainingWorkerOnboardingForm,
  type TrainingWorkerOnboardingFormErrors,
  type TrainingWorkerOnboardingFormValues,
} from "./training-worker-onboarding-form";

const SSH_STEPS = [
  "preflight",
  "register",
  "prepare_host",
  "prepare_images",
  "start_worker",
  "wait_heartbeat",
] as const;
const COMMAND_TTL_MS = 15 * 60 * 1000;
const WORKER_ONLINE_TIMEOUT_MS = 5 * 60 * 1000;
const TERMINAL_STATES = new Set(["succeeded", "failed", "cancelled"]);

type OnboardingMode = "ssh" | "command";

function getCommandExpiry(onboarding: TrainingWorkerOnboarding | undefined) {
  if (!onboarding || onboarding.mode !== "command") return undefined;
  const expiresAt = onboarding.bootstrapCodeExpiresAt
    ? Date.parse(onboarding.bootstrapCodeExpiresAt)
    : Date.parse(onboarding.createdAt) + COMMAND_TTL_MS;
  return Number.isFinite(expiresAt) ? expiresAt : undefined;
}

function isExpiredCommand(onboarding: TrainingWorkerOnboarding | undefined, now = Date.now()) {
  if (!onboarding || onboarding.mode !== "command" || onboarding.state !== "pending") return false;
  const expiresAt = getCommandExpiry(onboarding);
  return expiresAt !== undefined && expiresAt <= now;
}

function hasRecentWorkerHeartbeat(worker: { state: string; last_heartbeat_at?: string | null } | undefined, now = Date.now()) {
  if (worker?.state !== "active" || !worker.last_heartbeat_at) return false;
  const heartbeatAt = Date.parse(worker.last_heartbeat_at);
  const age = now - heartbeatAt;
  return Number.isFinite(heartbeatAt) && age >= -60_000 && age < 60_000;
}

function getOrderedSteps(onboarding: TrainingWorkerOnboarding): TrainingWorkerOnboarding["steps"] {
  const byName = new Map(onboarding.steps.map(step => [step.name, step]));
  if (onboarding.mode === "command") {
    return [...onboarding.steps].sort((left, right) => {
      const leftIndex = SSH_STEPS.indexOf(left.name as typeof SSH_STEPS[number]);
      const rightIndex = SSH_STEPS.indexOf(right.name as typeof SSH_STEPS[number]);
      return (leftIndex < 0 ? SSH_STEPS.length : leftIndex) - (rightIndex < 0 ? SSH_STEPS.length : rightIndex);
    });
  }
  const known = SSH_STEPS.map(name => byName.get(name) ?? { name, state: "pending", startedAt: undefined, finishedAt: undefined, errorCode: undefined, metadata: {} });
  const extras = onboarding.steps.filter(step => !SSH_STEPS.includes(step.name as typeof SSH_STEPS[number]));
  return [...known, ...extras];
}

async function copyText(text: string) {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Use the document copy command for browsers without clipboard permission.
  }
  const textarea = document.createElement("textarea");
  textarea.value = text;
  textarea.setAttribute("readonly", "");
  textarea.style.position = "fixed";
  textarea.style.opacity = "0";
  document.body.appendChild(textarea);
  textarea.select();
  try {
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    textarea.remove();
  }
}

interface TrainingWorkerOnboardingDialogProps {
  wsId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initialOnboardingId?: string;
}

export function TrainingWorkerOnboardingDialog({
  wsId,
  open,
  onOpenChange,
  initialOnboardingId,
}: TrainingWorkerOnboardingDialogProps) {
  const { t } = useT("training");
  const queryClient = useQueryClient();
  const [tab, setTab] = useState<OnboardingMode>("ssh");
  const [authMode, setAuthMode] = useState<TrainingWorkerOnboardingFormValues["authMode"]>("password");
  const [targetHost, setTargetHost] = useState("");
  const [targetPort, setTargetPort] = useState("22");
  const [sshUser, setSshUser] = useState("ubuntu");
  const [password, setPassword] = useState("");
  const [passwordVisible, setPasswordVisible] = useState(false);
  const [privateKey, setPrivateKey] = useState("");
  const [privateKeyPassphrase, setPrivateKeyPassphrase] = useState("");
  const [passphraseVisible, setPassphraseVisible] = useState(false);
  const [nodeName, setNodeName] = useState("");
  const [formErrors, setFormErrors] = useState<TrainingWorkerOnboardingFormErrors>({});
  const [submissionError, setSubmissionError] = useState("");
  const [statusError, setStatusError] = useState("");
  const [activeId, setActiveId] = useState<string | null>(initialOnboardingId ?? null);
  const [installCommand, setInstallCommand] = useState("");
  const [commandCopied, setCommandCopied] = useState(false);
  const [clockNow, setClockNow] = useState(() => Date.now());
  const [workerWaitStartedAt, setWorkerWaitStartedAt] = useState<number | null>(null);
  const [workerWaitTimedOutId, setWorkerWaitTimedOutId] = useState<string | null>(null);
  const [cancelConfirmation, setCancelConfirmation] = useState(false);
  const [replaceConfirmation, setReplaceConfirmation] = useState(false);
  const [replacingCommand, setReplacingCommand] = useState(false);
  const createMutation = useCreateTrainingWorkerOnboarding(wsId);
  const cancelMutation = useCancelTrainingWorkerOnboarding(wsId);
  const resetCreateMutation = createMutation.reset;
  const resetCancelMutation = cancelMutation.reset;
  const configQuery = useQuery(trainingWorkerOnboardingConfigOptions(wsId, open));
  const onboardingQuery = useQuery(trainingWorkerOnboardingOptions(wsId, activeId ?? "", open && !!activeId));
  const onboarding = onboardingQuery.data;
  const workerWaitTrackingId = onboarding?.workerId ?? onboarding?.id;
  const onboardingMode = onboarding?.mode;
  const onboardingState = onboarding?.state;
  const onboardingWorkerId = onboarding?.workerId;
  const onboardingId = onboarding?.id;
  const onboardingCreatedAt = onboarding?.createdAt;
  const onboardingExpiry = onboarding?.bootstrapCodeExpiresAt;
  const commandWorkerActive = open && onboarding?.mode === "command" && onboarding.state === "succeeded" && !!onboarding.workerId && workerWaitTimedOutId !== workerWaitTrackingId;
  const workerQuery = useQuery(trainingWorkerOptions(wsId, onboarding?.workerId ?? "", commandWorkerActive));
  const targetHostRef = useRef<HTMLInputElement>(null);
  const targetPortRef = useRef<HTMLInputElement>(null);
  const sshUserRef = useRef<HTMLInputElement>(null);
  const passwordRef = useRef<HTMLInputElement>(null);
  const privateKeyRef = useRef<HTMLTextAreaElement>(null);
  const nodeNameRef = useRef<HTMLInputElement>(null);
  const submissionInFlight = useRef(false);
  const cancellationInFlight = useRef(false);
  const replacementInFlight = useRef(false);
  const sessionGeneration = useRef(0);
  const mountedRef = useRef(false);
  const openRef = useRef(open);
  const createAbortController = useRef<AbortController | null>(null);
  const copiedResetTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const cancelConfirmationRef = useRef<HTMLDivElement>(null);
  const replaceConfirmationRef = useRef<HTMLDivElement>(null);
  const terminalRefreshKey = useRef("");
  openRef.current = open;
  const commandExpired = isExpiredCommand(onboarding, clockNow);
  const currentMode = (onboarding?.mode ?? (activeId ? tab : "ssh")) as OnboardingMode;
  const busy = createMutation.isPending || cancelMutation.isPending || replacingCommand;
  const workerOnline = hasRecentWorkerHeartbeat(workerQuery.data, clockNow);
  const workerGpuCount = workerQuery.data && workerQuery.data.hardware.gpus.length > 0
    ? workerQuery.data.hardware.gpus.length
    : workerQuery.data && workerQuery.data.gpu_count > 0 ? workerQuery.data.gpu_count : undefined;
  const workerComputeType = workerQuery.data?.hardware.compute_type || (workerGpuCount === undefined ? "cpu" : "gpu");

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      sessionGeneration.current += 1;
      createAbortController.current?.abort();
      createAbortController.current = null;
      if (copiedResetTimer.current) clearTimeout(copiedResetTimer.current);
    };
  }, []);

  useEffect(() => {
    sessionGeneration.current += 1;
    createAbortController.current?.abort();
    createAbortController.current = null;
    setActiveId(initialOnboardingId ?? null);
    setTab("ssh");
    setAuthMode("password");
    setTargetHost("");
    setTargetPort("22");
    setSshUser("ubuntu");
    setPassword("");
    setPasswordVisible(false);
    setPrivateKey("");
    setPrivateKeyPassphrase("");
    setPassphraseVisible(false);
    setNodeName("");
    setFormErrors({});
    setSubmissionError("");
    setStatusError("");
    setInstallCommand("");
    setCommandCopied(false);
    setCancelConfirmation(false);
    setReplaceConfirmation(false);
    setReplacingCommand(false);
    submissionInFlight.current = false;
    cancellationInFlight.current = false;
    replacementInFlight.current = false;
    setWorkerWaitStartedAt(null);
    setWorkerWaitTimedOutId(null);
    setClockNow(Date.now());
    terminalRefreshKey.current = "";
    resetCreateMutation();
    resetCancelMutation();
  }, [initialOnboardingId, open, resetCancelMutation, resetCreateMutation]);

  useEffect(() => {
    if (onboardingMode !== "command" || onboardingState !== "succeeded") {
      setWorkerWaitStartedAt(null);
      return;
    }
    setWorkerWaitStartedAt(startedAt => startedAt ?? Date.now());
  }, [onboardingId, onboardingMode, onboardingState, onboardingWorkerId]);

  useEffect(() => {
    if (!commandWorkerActive || !workerQuery.dataUpdatedAt) return;
    setClockNow(Date.now());
  }, [commandWorkerActive, workerQuery.dataUpdatedAt]);

  useEffect(() => {
    if (!commandWorkerActive) return;
    const timer = setInterval(() => setClockNow(Date.now()), 10_000);
    return () => clearInterval(timer);
  }, [commandWorkerActive]);

  useEffect(() => {
    if (!workerOnline) return;
    setWorkerWaitStartedAt(null);
    setWorkerWaitTimedOutId(null);
  }, [workerOnline]);

  useEffect(() => {
    if (!workerWaitStartedAt || !onboardingId || workerOnline) return;
    const trackingId = onboardingWorkerId ?? onboardingId;
    const remaining = WORKER_ONLINE_TIMEOUT_MS - (Date.now() - workerWaitStartedAt);
    if (remaining <= 0) {
      setWorkerWaitTimedOutId(trackingId);
      return;
    }
    const timer = setTimeout(() => setWorkerWaitTimedOutId(trackingId), remaining);
    return () => clearTimeout(timer);
  }, [onboardingId, onboardingWorkerId, workerOnline, workerWaitStartedAt]);

  useEffect(() => {
    if (onboardingMode !== "command" || onboardingState !== "pending") return;
    const expiresAt = onboardingExpiry
      ? Date.parse(onboardingExpiry)
      : onboardingCreatedAt ? Date.parse(onboardingCreatedAt) + COMMAND_TTL_MS : undefined;
    if (expiresAt === undefined || expiresAt <= Date.now()) {
      setClockNow(Date.now());
      return;
    }
    const timer = setTimeout(() => setClockNow(Date.now()), expiresAt - Date.now());
    return () => clearTimeout(timer);
  }, [onboardingId, onboardingMode, onboardingState, onboardingExpiry, onboardingCreatedAt]);

  useEffect(() => {
    if (onboarding?.state !== "pending" && onboarding?.state !== "running") setCancelConfirmation(false);
  }, [onboarding?.state]);

  useEffect(() => {
    if (cancelConfirmation) cancelConfirmationRef.current?.focus();
    else if (replaceConfirmation) replaceConfirmationRef.current?.focus();
  }, [cancelConfirmation, replaceConfirmation]);

  useEffect(() => {
    if (!onboarding || !TERMINAL_STATES.has(onboarding.state)) return;
    const refreshKey = `${onboarding.id}:${onboarding.state}`;
    if (terminalRefreshKey.current === refreshKey) return;
    terminalRefreshKey.current = refreshKey;
    void queryClient.invalidateQueries({ queryKey: trainingKeys.onboardings(wsId), exact: true });
    if (onboarding.state === "succeeded") {
      void queryClient.invalidateQueries({ queryKey: trainingKeys.workers(wsId) });
    }
  }, [onboarding, queryClient, wsId]);

  const resetEphemeralState = () => {
    createAbortController.current?.abort();
    createAbortController.current = null;
    if (copiedResetTimer.current) clearTimeout(copiedResetTimer.current);
    copiedResetTimer.current = null;
    setTab("ssh");
    setAuthMode("password");
    setTargetHost("");
    setTargetPort("22");
    setSshUser("ubuntu");
    setPassword("");
    setPasswordVisible(false);
    setPrivateKey("");
    setPrivateKeyPassphrase("");
    setPassphraseVisible(false);
    setNodeName("");
    setFormErrors({});
    setSubmissionError("");
    setStatusError("");
    setActiveId(null);
    setInstallCommand("");
    setCommandCopied(false);
    setCancelConfirmation(false);
    setReplaceConfirmation(false);
    setReplacingCommand(false);
    terminalRefreshKey.current = "";
    createMutation.reset();
    cancelMutation.reset();
  };

  const handleOpenChange = (nextOpen: boolean) => {
    if (!nextOpen && (submissionInFlight.current || cancellationInFlight.current || replacementInFlight.current || createMutation.isPending || cancelMutation.isPending)) return;
    if (!nextOpen) {
      sessionGeneration.current += 1;
      resetEphemeralState();
      void queryClient.cancelQueries({ queryKey: trainingKeys.onboardingConfig(wsId), exact: true });
      if (activeId) void queryClient.cancelQueries({ queryKey: trainingKeys.onboarding(wsId, activeId), exact: true });
      void queryClient.invalidateQueries({ queryKey: trainingKeys.onboardings(wsId), exact: true });
    }
    onOpenChange(nextOpen);
  };

  const describeOnboardingError = (code: string, fallback?: string) => {
    switch (code) {
      case "training_onboarding_target_not_allowed":
      case "target_not_allowed":
        return t($ => $.onboarding_error_target_not_allowed);
      case "invalid_training_onboarding":
        return t($ => $.onboarding_error_invalid_request);
      case "ssh_authentication_failed":
        return t($ => $.onboarding_error_ssh_authentication_failed);
      case "ssh_auth_config_failed":
        return t($ => $.onboarding_error_ssh_auth_config_failed);
      case "gpu_missing":
        return t($ => $.onboarding_error_gpu_missing);
      case "gpu_unavailable":
        return t($ => $.onboarding_error_gpu_unavailable);
      case "docker_unavailable":
        return t($ => $.onboarding_error_docker_unavailable);
      case "docker_socket_failed":
        return t($ => $.onboarding_error_docker_socket_failed);
      case "nvidia_container_toolkit_unavailable":
        return t($ => $.onboarding_error_nvidia_toolkit_unavailable);
      case "platform_unreachable":
        return t($ => $.onboarding_error_platform_unreachable);
      case "heartbeat_timeout":
        return t($ => $.onboarding_error_heartbeat_timeout);
      case "disk_space_insufficient":
        return t($ => $.onboarding_error_disk_space_insufficient);
      case "hostname_failed":
        return t($ => $.onboarding_error_hostname_failed);
      case "register_failed":
        return t($ => $.onboarding_error_register_failed);
      case "prepare_host_failed":
        return t($ => $.onboarding_error_prepare_host_failed);
      case "prepare_images_failed":
        return t($ => $.onboarding_error_prepare_images_failed);
      case "start_worker_failed":
        return t($ => $.onboarding_error_start_worker_failed);
      case "training_onboarding_cancelled":
      case "cancelled":
        return t($ => $.onboarding_error_cancelled);
      case "preflight_failed":
      case "onboarding_panic":
      case "onboarding_failed":
        return t($ => $.onboarding_error_generic);
      default:
        return fallback || t($ => $.onboarding_error_generic);
    }
  };

  const submitOnboarding = async (input: TrainingWorkerOnboardingInput) => {
    if (submissionInFlight.current) return;
    submissionInFlight.current = true;
    const generation = sessionGeneration.current;
    const controller = new AbortController();
    createAbortController.current = controller;
    setSubmissionError("");
    setStatusError("");
    try {
      const result = await createMutation.mutateAsync({ input, signal: controller.signal });
      if (!mountedRef.current || !openRef.current || sessionGeneration.current !== generation) return;
      setActiveId(result.id);
      setInstallCommand(result.installCommand ?? "");
      setCommandCopied(false);
      setCancelConfirmation(false);
      setReplaceConfirmation(false);
    } catch (error) {
      if (!controller.signal.aborted && mountedRef.current && openRef.current && sessionGeneration.current === generation) {
        setSubmissionError(describeOnboardingError(errorCode(error) ?? ""));
      }
    } finally {
      if (createAbortController.current === controller) createAbortController.current = null;
      if (sessionGeneration.current === generation) {
        createMutation.reset();
        submissionInFlight.current = false;
      }
    }
  };

  const handleSSHSubmit = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const values: TrainingWorkerOnboardingFormValues = {
      targetHost,
      targetPort,
      sshUser,
      authMode,
      password,
      privateKey,
      nodeName,
    };
    const errors = validateTrainingWorkerOnboardingForm(values);
    setFormErrors(errors);
    const firstInvalid = errors.targetHost ? targetHostRef.current
      : errors.targetPort ? targetPortRef.current
        : errors.sshUser ? sshUserRef.current
          : errors.sshCredential ? (authMode === "password" ? passwordRef.current : privateKeyRef.current)
            : errors.nodeName ? nodeNameRef.current
              : null;
    if (firstInvalid) {
      firstInvalid.focus();
      return;
    }
    await submitOnboarding({
      mode: "ssh",
      targetHost: targetHost.trim(),
      targetPort: Number(targetPort),
      nodeName: nodeName.trim(),
      labels: {},
      maxParallelJobs: 1,
      sshUser: sshUser.trim(),
      ...(authMode === "password" ? { sshPassword: password } : { sshPrivateKey: privateKey, ...(privateKeyPassphrase ? { sshPrivateKeyPassphrase: privateKeyPassphrase } : {}) }),
    });
  };

  const generateCommand = async () => {
    await submitOnboarding({
      mode: "command",
      nodeName: nodeName.trim(),
      labels: {},
      maxParallelJobs: 1,
    });
  };

  const replaceCommand = async () => {
    if (!activeId || replacementInFlight.current || submissionInFlight.current) return;
    replacementInFlight.current = true;
    const generation = sessionGeneration.current;
    setStatusError("");
    setReplacingCommand(true);
    try {
      if (onboarding?.state === "pending" || onboarding?.state === "running") {
        await cancelMutation.mutateAsync(activeId);
        if (!mountedRef.current || !openRef.current || sessionGeneration.current !== generation) return;
        cancelMutation.reset();
      }
      if (!mountedRef.current || !openRef.current || sessionGeneration.current !== generation) return;
      setInstallCommand("");
      setCommandCopied(false);
      setReplaceConfirmation(false);
      setActiveId(null);
      await submitOnboarding({
        mode: "command",
        nodeName: onboarding?.nodeName ?? nodeName.trim(),
        labels: onboarding?.labels ?? {},
        maxParallelJobs: onboarding?.maxParallelJobs ?? 1,
      });
    } catch (error) {
      if (mountedRef.current && openRef.current && sessionGeneration.current === generation) setStatusError(describeOnboardingError(errorCode(error) ?? ""));
    } finally {
      if (sessionGeneration.current === generation) {
        replacementInFlight.current = false;
        setReplacingCommand(false);
      }
    }
  };

  const confirmCancel = async () => {
    if (!activeId || cancellationInFlight.current) return;
    cancellationInFlight.current = true;
    const generation = sessionGeneration.current;
    setStatusError("");
    try {
      await cancelMutation.mutateAsync(activeId);
      if (sessionGeneration.current === generation) setCancelConfirmation(false);
    } catch (error) {
      if (sessionGeneration.current === generation) setStatusError(describeOnboardingError(errorCode(error) ?? ""));
    } finally {
      if (sessionGeneration.current === generation) {
        cancelMutation.reset();
        cancellationInFlight.current = false;
      }
    }
  };

  const stepLabel = (name: string) => {
    switch (name) {
      case "preflight": return t($ => $.onboarding_step_preflight);
      case "register": return t($ => $.onboarding_step_register);
      case "prepare_host": return t($ => $.onboarding_step_prepare_host);
      case "prepare_images": return t($ => $.onboarding_step_prepare_images);
      case "start_worker": return t($ => $.onboarding_step_start_worker);
      case "wait_heartbeat": return t($ => $.onboarding_step_wait_heartbeat);
      default: return t($ => $.onboarding_step_unknown, { step: name });
    }
  };

  const stateLabel = (state: string) => {
    switch (state) {
      case "pending": return t($ => $.onboarding_state_pending);
      case "running": return t($ => $.onboarding_state_running);
      case "succeeded": return t($ => $.onboarding_state_succeeded);
      case "failed": return t($ => $.onboarding_state_failed);
      case "cancelled": return t($ => $.onboarding_state_cancelled);
      default: return t($ => $.onboarding_state_unknown, { state });
    }
  };

  const stepStateLabel = (state: string) => {
    switch (state) {
      case "pending": return t($ => $.onboarding_step_state_pending);
      case "running": return t($ => $.onboarding_step_state_running);
      case "succeeded": return t($ => $.onboarding_step_state_succeeded);
      case "failed": return t($ => $.onboarding_step_state_failed);
      case "cancelled": return t($ => $.onboarding_step_state_cancelled);
      default: return t($ => $.onboarding_step_state_unknown, { state });
    }
  };

  const copyInstallCommand = async () => {
    if (!installCommand) return;
    if (await copyText(installCommand)) {
      setCommandCopied(true);
      if (copiedResetTimer.current) clearTimeout(copiedResetTimer.current);
      copiedResetTimer.current = setTimeout(() => setCommandCopied(false), 2000);
    }
  };

  const shouldShowCancel = onboarding && (onboarding.state === "pending" || onboarding.state === "running");
  const shouldShowNewCommand = onboarding?.mode === "command" && onboarding.state !== "succeeded";
  const orderedSteps = onboarding ? getOrderedSteps(onboarding) : [];
  const commandExpiry = getCommandExpiry(onboarding);
  const expiresLabel = commandExpiry !== undefined
    ? new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(commandExpiry))
    : "";
  const displayStateLabel = onboarding?.mode === "command" && onboarding.state === "succeeded"
    ? workerOnline ? t($ => $.onboarding_worker_online_status) : t($ => $.onboarding_code_exchanged)
    : onboarding ? stateLabel(onboarding.state) : "";

  const handleDialogKeyDownCapture = (event: React.KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "Escape") return;
    if (cancelConfirmation) {
      event.preventDefault();
      event.stopPropagation();
      event.nativeEvent.stopImmediatePropagation();
      setCancelConfirmation(false);
    } else if (replaceConfirmation) {
      event.preventDefault();
      event.stopPropagation();
      event.nativeEvent.stopImmediatePropagation();
      setReplaceConfirmation(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent showCloseButton={false} onKeyDownCapture={handleDialogKeyDownCapture} className="sm:max-w-2xl max-h-[calc(100dvh-1rem)] overflow-y-auto overscroll-y-contain">
        <DialogHeader>
          <DialogTitle className="text-pretty">{t($ => $.onboarding_title)}</DialogTitle>
          <DialogDescription>{t($ => $.onboarding_description)}</DialogDescription>
        </DialogHeader>

        {configQuery.data && !activeId && <section aria-label={t($ => $.onboarding_artifact_status)} className="rounded-lg border bg-muted/20 p-3">
          <h3 className="text-caption font-medium">{t($ => $.onboarding_artifact_status)}</h3>
          <dl className="mt-2 grid gap-2 text-caption sm:grid-cols-2">
            <div className="min-w-0"><dt className="text-muted-foreground">{t($ => $.onboarding_offline_images)}</dt><dd>{configQuery.data.offlineBundlesAvailable ? t($ => $.onboarding_available) : t($ => $.onboarding_unavailable)}</dd></div>
            <div className="min-w-0"><dt className="text-muted-foreground">{t($ => $.onboarding_pretrained_weights)}</dt><dd>{configQuery.data.pretrainedWeightsAvailable ? t($ => $.onboarding_available) : t($ => $.onboarding_unavailable)}</dd></div>
          </dl>
        </section>}

        {!activeId ? <>
          <div className="flex flex-wrap gap-2" role="group" aria-label={t($ => $.onboarding_method)}>
            <Button type="button" variant={tab === "ssh" ? "brand" : "outline"} aria-pressed={tab === "ssh"} onClick={() => { setTab("ssh"); setSubmissionError(""); }}>
              {t($ => $.onboarding_tab_ssh)}
            </Button>
            <Button type="button" variant={tab === "command" ? "brand" : "outline"} aria-pressed={tab === "command"} onClick={() => { setTab("command"); setSubmissionError(""); }}>
              {t($ => $.onboarding_tab_command)}
            </Button>
          </div>

          {tab === "ssh" ? <form className="space-y-4" onSubmit={event => void handleSSHSubmit(event)} noValidate>
            <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_8rem]">
              <div className="space-y-1.5">
                <label htmlFor="training-onboarding-host" className="text-caption font-medium">{t($ => $.onboarding_host_label)}</label>
                <Input ref={targetHostRef} id="training-onboarding-host" type="text" inputMode="text" autoComplete="off" spellCheck={false} placeholder="10.0.0.42" value={targetHost} onChange={event => setTargetHost(event.target.value)} aria-invalid={!!formErrors.targetHost} aria-describedby={formErrors.targetHost ? "training-onboarding-host-error" : undefined} disabled={busy} />
                {formErrors.targetHost && <p id="training-onboarding-host-error" role="alert" aria-live="polite" className="text-caption text-destructive">{formErrors.targetHost === "required" ? t($ => $.onboarding_host_required) : t($ => $.onboarding_host_private_only)}</p>}
              </div>
              <div className="space-y-1.5">
                <label htmlFor="training-onboarding-port" className="text-caption font-medium">{t($ => $.onboarding_port_label)}</label>
                <Input ref={targetPortRef} id="training-onboarding-port" type="number" inputMode="numeric" min={1} max={65535} step={1} autoComplete="off" value={targetPort} onChange={event => setTargetPort(event.target.value)} aria-invalid={!!formErrors.targetPort} aria-describedby={formErrors.targetPort ? "training-onboarding-port-error" : undefined} disabled={busy} />
                {formErrors.targetPort && <p id="training-onboarding-port-error" role="alert" aria-live="polite" className="text-caption text-destructive">{t($ => $.onboarding_port_invalid)}</p>}
              </div>
            </div>

            <div className="space-y-1.5">
              <label htmlFor="training-onboarding-user" className="text-caption font-medium">{t($ => $.onboarding_ssh_user)}</label>
              <Input ref={sshUserRef} id="training-onboarding-user" type="text" autoComplete="off" spellCheck={false} value={sshUser} onChange={event => setSshUser(event.target.value)} aria-invalid={!!formErrors.sshUser} aria-describedby={formErrors.sshUser ? "training-onboarding-user-error" : undefined} disabled={busy} />
              {formErrors.sshUser && <p id="training-onboarding-user-error" role="alert" aria-live="polite" className="text-caption text-destructive">{t($ => $.onboarding_ssh_user_required)}</p>}
            </div>

            <fieldset className="space-y-2">
              <legend className="text-caption font-medium">{t($ => $.onboarding_auth_method)}</legend>
              <div className="flex flex-wrap gap-2">
                <Button type="button" size="sm" variant={authMode === "password" ? "brand" : "outline"} aria-pressed={authMode === "password"} onClick={() => { setAuthMode("password"); setPrivateKey(""); setPrivateKeyPassphrase(""); setFormErrors(current => ({ ...current, sshCredential: undefined })); }} disabled={busy}>{t($ => $.onboarding_auth_password)}</Button>
                <Button type="button" size="sm" variant={authMode === "privateKey" ? "brand" : "outline"} aria-pressed={authMode === "privateKey"} onClick={() => { setAuthMode("privateKey"); setPassword(""); setFormErrors(current => ({ ...current, sshCredential: undefined })); }} disabled={busy}>{t($ => $.onboarding_auth_private_key)}</Button>
              </div>
            </fieldset>

            {authMode === "password" ? <div className="space-y-1.5">
              <label htmlFor="training-onboarding-password" className="text-caption font-medium">{t($ => $.onboarding_ssh_password)}</label>
              <div className="flex gap-2">
                <Input ref={passwordRef} id="training-onboarding-password" type={passwordVisible ? "text" : "password"} autoComplete="off" value={password} onChange={event => setPassword(event.target.value)} aria-invalid={!!formErrors.sshCredential} aria-describedby={formErrors.sshCredential ? "training-onboarding-credential-error" : undefined} disabled={busy} />
                <Button type="button" variant="outline" size="icon-sm" aria-label={passwordVisible ? t($ => $.onboarding_hide_secret) : t($ => $.onboarding_show_secret)} aria-pressed={passwordVisible} onClick={() => setPasswordVisible(visible => !visible)} disabled={busy}>
                  {passwordVisible ? <EyeOff aria-hidden="true" /> : <Eye aria-hidden="true" />}
                </Button>
              </div>
              {formErrors.sshCredential && <p id="training-onboarding-credential-error" role="alert" aria-live="polite" className="text-caption text-destructive">{t($ => $.onboarding_password_required)}</p>}
            </div> : <div className="space-y-3">
              <div className="space-y-1.5">
                <label htmlFor="training-onboarding-private-key" className="text-caption font-medium">{t($ => $.onboarding_private_key)}</label>
                <Textarea ref={privateKeyRef} id="training-onboarding-private-key" autoComplete="off" spellCheck={false} rows={5} value={privateKey} onChange={event => setPrivateKey(event.target.value)} aria-invalid={!!formErrors.sshCredential} aria-describedby={formErrors.sshCredential ? "training-onboarding-credential-error" : undefined} disabled={busy} className="font-mono text-caption" />
                <label htmlFor="training-onboarding-key-file" className="text-caption text-muted-foreground">{t($ => $.onboarding_private_key_file)}</label>
                <Input id="training-onboarding-key-file" type="file" accept=".pem,.key,text/plain" autoComplete="off" disabled={busy} onChange={event => {
                  const file = event.currentTarget.files?.[0];
                  if (!file) return;
                  void file.text().then(content => { setPrivateKey(content); setFormErrors(current => ({ ...current, sshCredential: undefined })); }).catch(() => setSubmissionError(t($ => $.onboarding_key_file_read_failed)));
                }} />
                {formErrors.sshCredential && <p id="training-onboarding-credential-error" role="alert" aria-live="polite" className="text-caption text-destructive">{t($ => $.onboarding_private_key_required)}</p>}
              </div>
              <div className="space-y-1.5">
                <label htmlFor="training-onboarding-passphrase" className="text-caption font-medium">{t($ => $.onboarding_private_key_passphrase)}</label>
                <div className="flex gap-2">
                  <Input id="training-onboarding-passphrase" type={passphraseVisible ? "text" : "password"} autoComplete="off" value={privateKeyPassphrase} onChange={event => setPrivateKeyPassphrase(event.target.value)} disabled={busy} />
                  <Button type="button" variant="outline" size="icon-sm" aria-label={passphraseVisible ? t($ => $.onboarding_hide_secret) : t($ => $.onboarding_show_secret)} aria-pressed={passphraseVisible} onClick={() => setPassphraseVisible(visible => !visible)} disabled={busy}>
                    {passphraseVisible ? <EyeOff aria-hidden="true" /> : <Eye aria-hidden="true" />}
                  </Button>
                </div>
              </div>
            </div>}

            <div className="space-y-1.5">
              <label htmlFor="training-onboarding-node-name" className="text-caption font-medium">{t($ => $.onboarding_node_name_optional)}</label>
              <Input ref={nodeNameRef} id="training-onboarding-node-name" type="text" autoComplete="off" value={nodeName} onChange={event => setNodeName(event.target.value)} aria-invalid={!!formErrors.nodeName} aria-describedby={formErrors.nodeName ? "training-onboarding-node-name-error" : undefined} disabled={busy} />
              {formErrors.nodeName && <p id="training-onboarding-node-name-error" role="alert" aria-live="polite" className="text-caption text-destructive">{t($ => $.onboarding_node_name_too_long)}</p>}
            </div>

            <p className="rounded-lg bg-muted/30 p-3 text-caption text-muted-foreground">{t($ => $.onboarding_credential_safety)}</p>
            {submissionError && <p role="alert" aria-live="polite" className="text-caption text-destructive">{submissionError}</p>}
            <DialogFooter className="-mx-0 -mb-0 rounded-lg border p-3">
              <Button type="submit" disabled={busy} aria-busy={createMutation.isPending}>
                {createMutation.isPending && <LoaderCircle aria-hidden="true" className="size-4 animate-spin motion-reduce:animate-none" />}
                {createMutation.isPending ? t($ => $.onboarding_starting) : t($ => $.onboarding_start)}
              </Button>
            </DialogFooter>
          </form> : <div className="space-y-4">
            <p className="text-body text-muted-foreground">{t($ => $.onboarding_command_description)}</p>
            <p className="rounded-lg bg-muted/30 p-3 text-caption text-muted-foreground">{t($ => $.onboarding_command_safety)}</p>
            <div className="space-y-1.5">
              <label htmlFor="training-onboarding-command-node-name" className="text-caption font-medium">{t($ => $.onboarding_node_name_optional)}</label>
              <Input id="training-onboarding-command-node-name" type="text" autoComplete="off" value={nodeName} onChange={event => setNodeName(event.target.value)} disabled={busy} />
            </div>
            {submissionError && <p role="alert" aria-live="polite" className="text-caption text-destructive">{submissionError}</p>}
            <DialogFooter className="-mx-0 -mb-0 rounded-lg border p-3">
              <Button type="button" onClick={() => void generateCommand()} disabled={busy} aria-busy={createMutation.isPending}>
                {createMutation.isPending && <LoaderCircle aria-hidden="true" className="size-4 animate-spin motion-reduce:animate-none" />}
                {createMutation.isPending ? t($ => $.onboarding_starting) : t($ => $.onboarding_generate_command)}
              </Button>
            </DialogFooter>
          </div>}
        </> : <section className="space-y-4" aria-live="polite">
          {onboardingQuery.isPending && <p role="status">{t($ => $.onboarding_loading)}</p>}
          {onboardingQuery.isError && <div role="alert" className="space-y-2 text-destructive"><p>{t($ => $.onboarding_status_load_failed)}</p><Button type="button" variant="outline" onClick={() => void onboardingQuery.refetch()}>{t($ => $.retry)}</Button></div>}
          {onboarding && <>
            <header className="flex flex-wrap items-start justify-between gap-3 rounded-lg border p-3">
              <div className="min-w-0 space-y-1">
                <p className="font-medium">{commandExpired ? t($ => $.onboarding_code_expired) : displayStateLabel}</p>
                <p className="break-words text-caption text-muted-foreground">{onboarding.nodeName || onboarding.targetHost || `${t($ => $.onboarding_pending_target)} · ${onboarding.id.slice(0, 8)}`}</p>
                {onboarding.workerId && <p className="break-all text-caption text-muted-foreground"><span>{t($ => $.onboarding_worker_id)} </span><code translate="no">{onboarding.workerId}</code></p>}
                {onboarding.mode === "command" && onboarding.state === "succeeded" && !workerOnline && <p className="text-caption text-muted-foreground">{t($ => $.onboarding_exchange_success)}</p>}
                {onboarding.mode === "command" && onboarding.state === "succeeded" && workerOnline && <p className="text-caption">{workerComputeType === "cpu" || workerGpuCount === undefined ? t($ => $.onboarding_worker_online_status) : t($ => $.onboarding_worker_online_gpu_count, { count: workerGpuCount })}</p>}
                {onboarding.mode === "command" && onboarding.state === "succeeded" && !workerOnline && workerWaitTimedOutId === workerWaitTrackingId && <div className="space-y-2">
                  <p role="status" className="text-caption text-destructive">{t($ => $.onboarding_worker_wait_timeout)}</p>
                  <Button type="button" variant="outline" size="sm" onClick={() => {
                    const refreshedAt = Date.now();
                    setClockNow(refreshedAt);
                    setWorkerWaitTimedOutId(null);
                    setWorkerWaitStartedAt(refreshedAt);
                    void workerQuery.refetch().then(() => setClockNow(Date.now()));
                  }}>{t($ => $.onboarding_refresh_worker)}</Button>
                </div>}
                {onboarding.mode === "command" && onboarding.state === "succeeded" && !workerOnline && workerWaitTimedOutId !== workerWaitTrackingId && <p role="status" className="text-caption text-muted-foreground">{t($ => $.onboarding_worker_waiting)}</p>}
              </div>
              {onboarding.state === "running" && <LoaderCircle aria-label={t($ => $.onboarding_state_running)} className="size-5 shrink-0 animate-spin motion-reduce:animate-none" />}
              {onboarding.state === "succeeded" && <Check aria-hidden="true" className="size-5 shrink-0 text-status-success" />}
              {(onboarding.state === "failed" || onboarding.state === "cancelled") && <OctagonAlert aria-hidden="true" className="size-5 shrink-0 text-destructive" />}
            </header>

            {currentMode === "command" && onboarding.state === "pending" && !commandExpired && <p role="status" className="text-caption text-muted-foreground">{t($ => $.onboarding_waiting_for_command)}</p>}
            {currentMode === "command" && commandExpired && <p role="status" className="text-caption text-destructive">{t($ => $.onboarding_command_expired_help)}</p>}
            {currentMode === "command" && onboarding.state === "pending" && !installCommand && <p role="status" className="text-caption text-muted-foreground">{t($ => $.onboarding_code_unavailable)}</p>}

            {currentMode === "command" && installCommand && <section className="space-y-2 rounded-lg border p-3" aria-label={t($ => $.onboarding_command_section)}>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-caption font-medium">{t($ => $.onboarding_command_section)}</h3>
                <Button type="button" variant="outline" size="sm" onClick={() => void copyInstallCommand()}>{commandCopied ? t($ => $.copied) : t($ => $.onboarding_copy_command)}</Button>
              </div>
              <code translate="no" className="block max-h-28 overflow-auto break-all rounded-md bg-muted p-3 font-mono text-caption">{installCommand}</code>
            </section>}
            {currentMode === "command" && onboarding.state === "pending" && <p className="text-caption text-muted-foreground">{t($ => $.onboarding_command_ttl)}</p>}
            {currentMode === "command" && expiresLabel && <p className="text-caption text-muted-foreground">{t($ => $.onboarding_expires_at, { time: expiresLabel })}</p>}

            {(onboarding.mode === "ssh" || orderedSteps.length > 0) && <section className="space-y-2" aria-labelledby="training-onboarding-steps-title">
              <h3 id="training-onboarding-steps-title" className="text-body font-medium">{t($ => $.onboarding_steps_title)}</h3>
              <ol aria-label={t($ => $.onboarding_steps_title)} className="space-y-2">
                {orderedSteps.map((step, index) => <li key={`${step.name}-${index}`} className="flex min-w-0 items-start gap-3 rounded-lg border p-3">
                  <span className="mt-0.5 shrink-0" aria-hidden="true">
                    {step.state === "succeeded" ? <Check className="size-4 text-status-success" /> : step.state === "running" ? <LoaderCircle className="size-4 animate-spin motion-reduce:animate-none" /> : step.state === "failed" || step.state === "cancelled" ? <OctagonAlert className="size-4 text-destructive" /> : <Circle className="size-4 text-muted-foreground" />}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
                      <span className="break-words font-medium">{stepLabel(step.name)}</span>
                      <span className="text-caption text-muted-foreground">{stepStateLabel(step.state)}</span>
                    </div>
                    {step.errorCode && <p className="mt-1 break-words text-caption text-destructive"><code translate="no">{step.errorCode}</code><span className="ml-2">{describeOnboardingError(step.errorCode)}</span></p>}
                  </div>
                </li>)}
              </ol>
            </section>}

            {(onboarding.errorCode || onboarding.errorMessage) && <div role="alert" className="space-y-1 rounded-lg border border-destructive/40 bg-destructive/5 p-3">
              {onboarding.errorCode && <p className="break-words text-caption"><span>{t($ => $.onboarding_error_code)} </span><code translate="no">{onboarding.errorCode}</code></p>}
              {onboarding.errorCode && <p className="text-caption text-destructive">{describeOnboardingError(onboarding.errorCode, onboarding.errorMessage)}</p>}
              {onboarding.errorMessage && <p className="break-words text-caption text-muted-foreground">{onboarding.errorMessage}</p>}
            </div>}

            {statusError && <p role="alert" aria-live="polite" className="text-caption text-destructive">{statusError}</p>}
            {onboarding.mode === "ssh" && (onboarding.state === "failed" || onboarding.state === "cancelled") && <div className="space-y-2">
              <p className="text-caption text-muted-foreground">{t($ => $.onboarding_retry_credentials)}</p>
              <Button type="button" variant="outline" onClick={() => { setActiveId(null); setStatusError(""); setSubmissionError(""); setCancelConfirmation(false); setReplaceConfirmation(false); }}>{t($ => $.onboarding_retry_setup)}</Button>
            </div>}
            {cancelConfirmation && <div ref={cancelConfirmationRef} tabIndex={-1} role="alertdialog" aria-label={t($ => $.onboarding_cancel_confirm_title)} onKeyDown={event => { if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); setCancelConfirmation(false); } }} className="space-y-2 rounded-lg border border-destructive/40 p-3 outline-none">
              <p className="text-body">{t($ => $.onboarding_cancel_confirm_description)}</p>
              <div className="flex flex-wrap justify-end gap-2">
                <Button type="button" variant="outline" onClick={() => setCancelConfirmation(false)} disabled={busy}>{t($ => $.onboarding_keep_running)}</Button>
                <Button type="button" variant="destructive" onClick={() => void confirmCancel()} disabled={busy} aria-busy={cancelMutation.isPending}>{cancelMutation.isPending ? t($ => $.onboarding_cancelling) : t($ => $.onboarding_confirm_cancel)}</Button>
              </div>
            </div>}
            {replaceConfirmation && <div ref={replaceConfirmationRef} tabIndex={-1} role="alertdialog" aria-label={t($ => $.onboarding_replace_command_title)} onKeyDown={event => { if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); setReplaceConfirmation(false); } }} className="space-y-2 rounded-lg border p-3 outline-none">
              <p className="text-body">{t($ => $.onboarding_replace_command_description)}</p>
              <div className="flex flex-wrap justify-end gap-2">
                <Button type="button" variant="outline" onClick={() => setReplaceConfirmation(false)} disabled={busy}>{t($ => $.close)}</Button>
                <Button type="button" onClick={() => void replaceCommand()} disabled={busy} aria-busy={replacingCommand}>{replacingCommand ? t($ => $.onboarding_starting) : t($ => $.onboarding_replace_command)}</Button>
              </div>
            </div>}
            {!cancelConfirmation && shouldShowCancel && <Button type="button" variant="destructive" onClick={() => setCancelConfirmation(true)} disabled={busy}>{t($ => $.onboarding_cancel)}</Button>}
            {!replaceConfirmation && shouldShowNewCommand && <Button type="button" variant="outline" onClick={() => setReplaceConfirmation(true)} disabled={busy}>{t($ => $.onboarding_new_command)}</Button>}
          </>}
        </section>}

        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => handleOpenChange(false)} disabled={busy}>{t($ => $.close)}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
