"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import type { Agent, AgentRuntime } from "@multica/core/types";
import {
  nativeRuntimeConfigReady,
  parseNativeRuntimeConfig,
  parseNativeRuntimeLimits,
  nativeRuntimeConfigRetired,
} from "@multica/core/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Label } from "@multica/ui/components/ui/label";
import { Switch } from "@multica/ui/components/ui/switch";
import { toast } from "sonner";
import { useT } from "../../../i18n";

export function NativeRuntimeConfigTab({
  agent,
  runtime,
  canConfigure,
  onSave,
  onDirtyChange,
}: {
  agent: Agent;
  runtime: AgentRuntime;
  canConfigure: boolean;
  onSave: (updates: {
    runtime_config: Record<string, unknown>;
  }) => Promise<void>;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const { t } = useT("agents");
  const original = useMemo(
    () => parseNativeRuntimeConfig(agent.runtime_config),
    [agent.runtime_config],
  );
  const limits = useMemo(
    () => parseNativeRuntimeLimits(runtime.metadata.native_limits),
    [runtime.metadata],
  );
  const [draft, setDraft] = useState(original);
  const [saving, setSaving] = useState(false);
  const previous = useRef(original);
  useEffect(() => {
    setDraft((current) =>
      JSON.stringify(current) === JSON.stringify(previous.current)
        ? original
        : current,
    );
    previous.current = original;
  }, [original]);
  const retired = nativeRuntimeConfigRetired(agent.runtime_config);
  const dirty = retired || JSON.stringify(draft) !== JSON.stringify(original);
  useEffect(() => {
    onDirtyChange?.(dirty);
  }, [dirty, onDirtyChange]);
  const ready = nativeRuntimeConfigReady(draft, limits);
  const save = async () => {
    if (!ready || saving || !canConfigure) return;
    setSaving(true);
    try {
      await onSave({ runtime_config: { ...draft } });
      toast.success(t(($) => $.tab_body.runtime_config.saved_toast));
    } catch {
      toast.error(t(($) => $.tab_body.runtime_config.save_failed_toast));
    } finally {
      setSaving(false);
    }
  };
  return (
    <div className="space-y-5">
      <p className="text-caption text-muted-foreground">
        {t(($) => $.tab_body.native_runtime.host_limits)}
      </p>
      {!canConfigure && (
        <p className="text-caption">
          {t(($) => $.tab_body.native_runtime.owner_only)}
        </p>
      )}
      {runtime.status !== "online" && (
        <p role="status" className="text-caption">
          {t(($) => $.tab_body.native_runtime.offline)}
        </p>
      )}
      {retired && (
        <p role="alert" className="text-caption text-destructive">
          {t(($) => $.tab_body.native_runtime.retired_config)}
        </p>
      )}
      <fieldset disabled={!canConfigure || saving} className="space-y-5">
        <div className="flex items-center justify-between gap-4">
          <Label htmlFor="native-write">
            {t(($) => $.tab_body.native_runtime.write_files)}
          </Label>
          <Switch
            id="native-write"
            checked={draft.write_files}
            disabled={
              !canConfigure ||
              saving ||
              (!limits.write_files && !draft.write_files)
            }
            onCheckedChange={(checked) =>
              setDraft((value) => ({ ...value, write_files: checked }))
            }
          />
        </div>
        <p className="text-caption text-muted-foreground">
          {t(($) =>
            limits.write_files
              ? $.tab_body.native_runtime.host_allowed
              : $.tab_body.native_runtime.host_disabled,
          )}
        </p>
        <div className="flex items-center justify-between gap-4">
          <Label htmlFor="native-shell">
            {t(($) => $.tab_body.native_runtime.shell)}
          </Label>
          <Switch
            id="native-shell"
            checked={draft.shell}
            disabled={
              !canConfigure || saving || (!limits.shell && !draft.shell)
            }
            onCheckedChange={(checked) =>
              setDraft((value) => ({ ...value, shell: checked }))
            }
          />
        </div>
        <p className="text-caption text-muted-foreground">
          {t(($) => $.tab_body.native_runtime.shell_effect)}
        </p>
        <p className="text-caption text-muted-foreground">
          {t(($) =>
            limits.shell
              ? $.tab_body.native_runtime.host_allowed
              : $.tab_body.native_runtime.host_disabled,
          )}
        </p>
      </fieldset>
      {!ready && (
        <p role="alert" className="text-caption text-destructive">
          {t(($) => $.tab_body.native_runtime.invalid)}
        </p>
      )}
      <details className="space-y-2 text-caption text-muted-foreground">
        <summary className="cursor-pointer">
          {t(($) => $.tab_body.native_runtime.host_setup)}
        </summary>
        <p className="mt-2 break-words">
          {t(($) => $.tab_body.native_runtime.host_setup_help)}
        </p>
      </details>
      {canConfigure && (
        <Button
          type="button"
          disabled={!dirty || !ready || saving}
          aria-busy={saving}
          onClick={save}
        >
          {t(($) => $.tab_body.native_runtime.save)}
        </Button>
      )}
    </div>
  );
}
