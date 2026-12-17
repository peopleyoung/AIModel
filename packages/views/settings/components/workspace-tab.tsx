"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Button } from "@multica/ui/components/ui/button";
import { Label } from "@multica/ui/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { toast } from "sonner";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import {
  memberListOptions,
  workspaceKeys,
} from "@multica/core/workspace/queries";
import { issueKeys } from "@multica/core/issues/queries";
import { api } from "@multica/core/api";
import { useCurrentWorkspace } from "@multica/core/paths";
import type { Workspace } from "@multica/core/types";
import { AvatarUploadControl } from "../../common/avatar-upload-control";
import { useT } from "../../i18n";
import {
  SettingsCard,
  SettingsReadOnlyNotice,
  SettingsRow,
  SettingsSaveState,
  SettingsSection,
  SettingsTab,
  type SettingsSaveStatus,
} from "./settings-layout";
import { useAutoSave } from "./use-auto-save";

interface WorkspaceDetailsDraft {
  name: string;
  description: string;
  context: string;
}

function workspaceDetailsEqual(
  left: WorkspaceDetailsDraft,
  right: WorkspaceDetailsDraft,
) {
  return (
    left.name === right.name &&
    left.description === right.description &&
    left.context === right.context
  );
}

export function WorkspaceTab() {
  const { t } = useT("settings");
  const user = useAuthStore((s) => s.user);
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id;
  const { data: members = [], isFetched: membersFetched } = useQuery({
    ...memberListOptions(wsId ?? ""),
    enabled: !!wsId,
  });
  const qc = useQueryClient();

  const [name, setName] = useState(workspace?.name ?? "");
  const [description, setDescription] = useState(workspace?.description ?? "");
  const [context, setContext] = useState(workspace?.context ?? "");
  const [prefixDraft, setPrefixDraft] = useState<string | null>(null);
  const [prefixSaveStatus, setPrefixSaveStatus] =
    useState<SettingsSaveStatus>("idle");

  const currentMember = members.find((m) => m.user_id === user?.id) ?? null;
  const canManageWorkspace =
    currentMember?.role === "owner" || currentMember?.role === "admin";

  useEffect(() => {
    setName(workspace?.name ?? "");
    setDescription(workspace?.description ?? "");
    setContext(workspace?.context ?? "");
    setPrefixDraft(null);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- intentionally keyed on id only
  }, [workspace?.id]);

  const normalizePrefix = (raw: string) =>
    raw.toUpperCase().replace(/[^A-Z0-9]/g, "").slice(0, 10);

  const normalizedPrefix = normalizePrefix(prefixDraft ?? "");
  const prefixChanged =
    !!workspace && normalizedPrefix !== workspace.issue_prefix;
  const prefixInvalid = normalizedPrefix.length === 0;

  const detailsDraft = useMemo(
    () => ({ name, description, context }),
    [context, description, name],
  );
  const savedDetails = useMemo(
    () => ({
      name: workspace?.name ?? "",
      description: workspace?.description ?? "",
      context: workspace?.context ?? "",
    }),
    [workspace?.context, workspace?.description, workspace?.name],
  );
  const saveDetails = useCallback(
    async (next: WorkspaceDetailsDraft) => {
      if (!workspace) return;
      const updated = await api.updateWorkspace(workspace.id, next);
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
    },
    [qc, workspace],
  );
  const detailsAutoSave = useAutoSave({
    value: detailsDraft,
    savedValue: savedDetails,
    onSave: saveDetails,
    onError: (error) =>
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.workspace.toast_save_failed),
      ),
    enabled: !!workspace && canManageWorkspace && !!name.trim(),
    isEqual: workspaceDetailsEqual,
  });

  const performPrefixSave = async (nextPrefix: string) => {
    if (!workspace) return;
    setPrefixSaveStatus("saving");
    try {
      const updated = await api.updateWorkspace(workspace.id, {
        issue_prefix: nextPrefix,
      });
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
      await qc.invalidateQueries({ queryKey: issueKeys.all(updated.id) });
      setPrefixSaveStatus("saved");
      setPrefixDraft(null);
    } catch (error) {
      setPrefixSaveStatus("error");
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.workspace.toast_save_failed),
      );
    }
  };

  if (!workspace) return null;

  const readOnly = membersFetched && !canManageWorkspace;
  const readOnlyText = (value: string) => (
    <p className="whitespace-pre-wrap break-words text-body text-foreground sm:text-right">
      {value || <span className="text-faint-foreground">—</span>}
    </p>
  );
  const saveStatus =
    prefixSaveStatus === "saving" || prefixSaveStatus === "error"
      ? prefixSaveStatus
      : detailsAutoSave.status === "idle"
        ? prefixSaveStatus
        : detailsAutoSave.status;

  return (
    <SettingsTab title={t(($) => $.page.tabs.general)} scope="workspace">
      {readOnly ? <SettingsReadOnlyNotice wsId={workspace.id} /> : null}
      <SettingsSection
        title={t(($) => $.workspace.section_general)}
        action={
          <SettingsSaveState
            status={saveStatus}
            savingLabel={t(($) => $.auto_save.saving)}
            savedLabel={t(($) => $.auto_save.saved)}
            errorLabel={t(($) => $.auto_save.failed)}
          />
        }
      >
        <SettingsCard>
          <SettingsRow
            anchor="logo"
            label={t(($) => $.workspace.logo_label)}
            description={
              canManageWorkspace ? t(($) => $.workspace.click_logo_hint) : undefined
            }
            size="none"
          >
            <div className="flex justify-start sm:justify-end">
              <AvatarUploadControl
                variant="workspace"
                value={workspace.avatar_url ?? null}
                name={workspace.name}
                size={64}
                disabled={!canManageWorkspace}
                ariaLabel={t(($) => $.workspace.change_logo_aria)}
                onUploaded={async (url) => {
                  try {
                    const updated = await api.updateWorkspace(workspace.id, {
                      avatar_url: url,
                    });
                    qc.setQueryData(
                      workspaceKeys.list(),
                      (old: Workspace[] | undefined) =>
                        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
                    );
                  } catch (error) {
                    toast.error(
                      error instanceof Error
                        ? error.message
                        : t(($) => $.workspace.toast_logo_failed),
                    );
                  }
                }}
              />
            </div>
          </SettingsRow>

          <SettingsRow
            anchor="name"
            label={t(($) => $.workspace.name_label)}
            size={readOnly ? undefined : "text"}
          >
            {readOnly ? (
              readOnlyText(workspace.name)
            ) : (
              <Input
                type="text"
                name="workspace-name"
                autoComplete="organization"
                aria-label={t(($) => $.workspace.name_label)}
                value={name}
                onChange={(event) => setName(event.target.value)}
                onBlur={detailsAutoSave.flush}
                disabled={!canManageWorkspace}
              />
            )}
          </SettingsRow>

          <SettingsRow
            anchor="description"
            label={t(($) => $.workspace.description_label)}
            size={readOnly ? undefined : "text"}
            align="start"
          >
            {readOnly ? (
              readOnlyText(workspace.description ?? "")
            ) : (
              <Textarea
                name="workspace-description"
                autoComplete="off"
                aria-label={t(($) => $.workspace.description_label)}
                value={description}
                onChange={(event) => setDescription(event.target.value)}
                onBlur={detailsAutoSave.flush}
                rows={3}
                disabled={!canManageWorkspace}
                className="resize-none"
                placeholder={t(($) => $.workspace.description_placeholder)}
              />
            )}
          </SettingsRow>

          <SettingsRow
            anchor="context"
            label={t(($) => $.workspace.context_label)}
            description={t(($) => $.workspace.context_hint)}
            size={readOnly ? undefined : "text"}
            align="start"
          >
            {readOnly ? (
              readOnlyText(workspace.context ?? "")
            ) : (
              <Textarea
                name="workspace-context"
                autoComplete="off"
                aria-label={t(($) => $.workspace.context_label)}
                value={context}
                onChange={(event) => setContext(event.target.value)}
                onBlur={detailsAutoSave.flush}
                rows={4}
                disabled={!canManageWorkspace}
                className="resize-y"
                placeholder={t(($) => $.workspace.context_placeholder)}
              />
            )}
          </SettingsRow>

          <SettingsRow
            anchor="issue-prefix"
            label={t(($) => $.workspace.issue_prefix_label)}
            description={t(($) => $.workspace.issue_prefix_hint, {
              example: `${workspace.issue_prefix}-123`,
            })}
          >
            <span className="flex items-center gap-3">
              <code className="font-mono text-label text-foreground">
                {workspace.issue_prefix}
              </code>
              {canManageWorkspace ? (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setPrefixSaveStatus("idle");
                    setPrefixDraft(workspace.issue_prefix);
                  }}
                >
                  {t(($) => $.workspace.change_prefix)}
                </Button>
              ) : null}
            </span>
          </SettingsRow>
        </SettingsCard>
      </SettingsSection>

      <Dialog
        open={prefixDraft !== null}
        onOpenChange={(open) => {
          if (!open && prefixSaveStatus !== "saving") setPrefixDraft(null);
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t(($) => $.workspace.prefix_dialog_title)}</DialogTitle>
            <DialogDescription>
              {t(($) => $.workspace.prefix_dialog_description)}
            </DialogDescription>
          </DialogHeader>
          <form
            className="space-y-4"
            onSubmit={(event) => {
              event.preventDefault();
              if (prefixInvalid || !prefixChanged) return;
              void performPrefixSave(normalizedPrefix);
            }}
          >
            <div className="space-y-1.5">
              <Label htmlFor="workspace-issue-prefix">
                {t(($) => $.workspace.prefix_new_label)}
              </Label>
              <Input
                id="workspace-issue-prefix"
                name="workspace-issue-prefix"
                autoComplete="off"
                autoCapitalize="characters"
                spellCheck={false}
                value={prefixDraft ?? ""}
                onChange={(event) => setPrefixDraft(normalizePrefix(event.target.value))}
                maxLength={10}
                aria-invalid={prefixInvalid}
                className="font-mono uppercase"
                autoFocus
              />
              <p className="text-caption text-muted-foreground">
                {t(($) => $.workspace.prefix_rule)}
              </p>
            </div>
            <div className="flex items-center gap-2 rounded-lg border border-surface-border px-3 py-2 font-mono text-label">
              <span className="text-muted-foreground line-through">
                {`${workspace.issue_prefix}-123`}
              </span>
              <span aria-hidden="true" className="text-muted-foreground">→</span>
              <span className="font-medium">
                {`${normalizedPrefix || workspace.issue_prefix}-123`}
              </span>
            </div>
            <p className="text-caption leading-5 text-destructive">
              {t(($) => $.workspace.prefix_external_warning, {
                oldExample: `${workspace.issue_prefix}-123`,
              })}
            </p>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setPrefixDraft(null)}
                disabled={prefixSaveStatus === "saving"}
              >
                {t(($) => $.workspace.confirm_cancel)}
              </Button>
              <Button
                type="submit"
                variant="destructive"
                disabled={prefixInvalid || !prefixChanged || prefixSaveStatus === "saving"}
                aria-busy={prefixSaveStatus === "saving" || undefined}
              >
                {t(($) => $.workspace.prefix_confirm_action, {
                  prefix: normalizedPrefix || workspace.issue_prefix,
                })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </SettingsTab>
  );
}
