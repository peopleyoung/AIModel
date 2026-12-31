"use client";

import { displayText } from "../common/display-text";
import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, ChevronDown, ChevronRight, GitBranch, Sparkles } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError } from "@multica/core/api";
import {
  assetKeys,
  type Asset,
  type AssetVersion,
  type CollaborationFlowTemplate,
} from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueKeys } from "@multica/core/issues/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { agentListOptions, memberListOptions, squadListOptions } from "@multica/core/workspace/queries";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";
import { AssetField, useAssetError, useAssetLabels } from "./asset-controls";
import { deriveAssetReadiness } from "./asset-readiness";

const DATASET_TEMPLATES: CollaborationFlowTemplate[] = ["process", "annotate", "train", "custom"];
const MODEL_TEMPLATES: CollaborationFlowTemplate[] = ["eval", "convert", "preannotate", "custom"];

export interface AssetCollabIssueDialogProps {
  asset: Pick<Asset, "id" | "kind" | "name" | "projectId" | "archivedAt">;
  version: Pick<AssetVersion, "id" | "label" | "publicationStatus" | "verificationStatus" | "reviewStatus">;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  trigger?: ReactNode;
  hideTrigger?: boolean;
  defaultTemplate?: CollaborationFlowTemplate;
}

export function AssetCollabIssueDialog({
  asset,
  version,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  trigger,
  hideTrigger = false,
  defaultTemplate,
}: AssetCollabIssueDialogProps) {
  const { t } = useT("assets");
  const [internalOpen, setInternalOpen] = useState(false);
  const open = controlledOpen ?? internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;
  const [busy, setBusy] = useState(false);

  if (asset.archivedAt) return null;

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!busy) setOpen(next); }}>
      {!hideTrigger && (
        <DialogTrigger
          render={
            trigger ? (
              <span className="inline-flex">{trigger}</span>
            ) : (
              <Button size="sm">
                <Sparkles className="mr-1.5 size-3.5" />
                {t(($) => $.collab_action)}
              </Button>
            )
          }
        />
      )}
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.collab_dialog_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.collab_dialog_desc)}</DialogDescription>
        </DialogHeader>
        {open && (
          <AssetCollabIssueForm
            asset={asset}
            version={version}
            defaultTemplate={defaultTemplate}
            onBusy={setBusy}
            onCreated={() => setOpen(false)}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

function AssetCollabIssueForm({
  asset,
  version,
  defaultTemplate,
  onBusy,
  onCreated,
}: {
  asset: Pick<Asset, "id" | "kind" | "name" | "projectId" | "archivedAt">;
  version: Pick<AssetVersion, "id" | "label" | "publicationStatus" | "verificationStatus" | "reviewStatus">;
  defaultTemplate?: CollaborationFlowTemplate;
  onBusy: (busy: boolean) => void;
  onCreated: () => void;
}) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const errorLabel = useAssetError();
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const client = useQueryClient();

  const templates = asset.kind === "model" ? MODEL_TEMPLATES : DATASET_TEMPLATES;
  const initialTemplate = defaultTemplate && templates.includes(defaultTemplate) ? defaultTemplate : templates[0]!;
  const readiness = deriveAssetReadiness(asset, version);

  const agents = useQuery(agentListOptions(wsId));
  const squads = useQuery(squadListOptions(wsId));
  const members = useQuery(memberListOptions(wsId));

  const templateLabel = (tpl: CollaborationFlowTemplate) => {
    switch (tpl) {
      case "process": return t(($) => $.collab_tpl_process);
      case "annotate": return t(($) => $.collab_tpl_annotate);
      case "train": return t(($) => $.collab_tpl_train);
      case "eval": return t(($) => $.collab_tpl_eval);
      case "convert": return t(($) => $.collab_tpl_convert);
      case "preannotate": return t(($) => $.collab_tpl_preannotate);
      case "custom":
      default: return t(($) => $.collab_tpl_custom);
    }
  };

  const buildDefaultTitle = (tpl: CollaborationFlowTemplate) =>
    `${templateLabel(tpl)}: ${asset.name} (${version.label})`;

  const [flowTemplate, setFlowTemplate] = useState<CollaborationFlowTemplate>(initialTemplate);
  const [title, setTitle] = useState(() => buildDefaultTitle(initialTemplate));
  const [titleEdited, setTitleEdited] = useState(false);
  const [description, setDescription] = useState("");
  const [status, setStatus] = useState<"todo" | "backlog">("todo");
  const [assigneeValue, setAssigneeValue] = useState<string>("");
  const [attachParent, setAttachParent] = useState(false);
  const [parentQuery, setParentQuery] = useState("");
  const [parentIssueId, setParentIssueId] = useState("");
  const [parentIssueLabel, setParentIssueLabel] = useState("");
  const [stageText, setStageText] = useState("");
  const [localError, setLocalError] = useState("");

  const activeAgents = useMemo(
    () => (agents.data ?? []).filter((a) => !a.archived_at),
    [agents.data],
  );

  const defaultAssigneeInitialized = useRef(false);
  // Pick a sensible default assignee once when agents first load; never override user's manual selection.
  useEffect(() => {
    if (defaultAssigneeInitialized.current || activeAgents.length === 0) return;
    defaultAssigneeInitialized.current = true;
    const first = activeAgents[0];
    if (first) setAssigneeValue(`agent:${first.id}`);
  }, [activeAgents]);

  const parsedAssignee = useMemo(() => {
    if (!assigneeValue) return { type: null as string | null, id: null as string | null };
    const idx = assigneeValue.indexOf(":");
    if (idx <= 0) return { type: null, id: null };
    return { type: assigneeValue.slice(0, idx), id: assigneeValue.slice(idx + 1) };
  }, [assigneeValue]);

  const parentSearch = useQuery({
    queryKey: ["assets", wsId, "collab-parent-search", parentQuery],
    enabled: attachParent && parentQuery.trim().length > 0,
    queryFn: () => api.searchIssues({ q: parentQuery.trim(), limit: 8, include_closed: false }),
    staleTime: 10_000,
  });

  const handleSelectTemplate = (tpl: CollaborationFlowTemplate) => {
    setFlowTemplate(tpl);
    if (!titleEdited) setTitle(buildDefaultTitle(tpl));
  };

  const showUnapprovedTrainHint =
    asset.kind === "dataset" && flowTemplate === "train" && readiness !== "approved";

  const mutation = useMutation({
    onMutate: () => onBusy(true),
    onSettled: () => onBusy(false),
    mutationFn: async () => {
      const trimmedTitle = title.trim();
      if (!trimmedTitle) throw new Error("title is required");
      let stage: number | null = null;
      if (attachParent && stageText.trim() !== "") {
        const parsed = Number(stageText.trim());
        if (!Number.isInteger(parsed) || parsed < 1) {
          throw new Error("stage must be >= 1");
        }
        stage = parsed;
      }
      const res = await api.createAssetCollaborationIssue(wsId, asset.id, {
        versionId: version.id,
        flowTemplate,
        title: trimmedTitle,
        description: description.trim() || undefined,
        status,
        priority: "medium",
        assigneeType: parsedAssignee.type,
        assigneeId: parsedAssignee.id,
        parentIssueId: attachParent && parentIssueId ? parentIssueId : null,
        stage: attachParent && parentIssueId ? stage : null,
      });
      if (!res) throw new Error("invalid response");
      return res;
    },
    onSuccess: async (res) => {
      await Promise.all([
        client.invalidateQueries({ queryKey: assetKeys.all(wsId) }),
        client.invalidateQueries({ queryKey: issueKeys.all(wsId) }),
      ]);
      onCreated();
      const issueUrl = paths.issueDetail(res.issue.id);
      toast.success(
        res.issue.identifier
          ? `${t(($) => $.collab_created_toast)} (${res.issue.identifier})`
          : t(($) => $.collab_created_toast),
        {
          action: {
            label: t(($) => $.collab_open_issue),
            onClick: () => nav.push(issueUrl),
          },
        },
      );
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setLocalError("");
    if (!title.trim()) {
      setLocalError(t(($) => $.collab_title_required));
      return;
    }
    if (attachParent && stageText.trim() !== "") {
      const n = Number(stageText.trim());
      if (!Number.isInteger(n) || n < 1) {
        setLocalError(t(($) => $.collab_stage_invalid));
        return;
      }
    }
    mutation.mutate();
  };

  const formatCollabError = (error: unknown): string => {
    if (error instanceof ApiError) {
      const msg = error.message.toLowerCase();
      if (error.status === 400) return t(($) => $.collab_error_bad_request);
      if (error.status === 402 || msg.includes("issue_limit_reached")) {
        return t(($) => $.collab_error_quota_limit);
      }
      if (error.status === 409) {
        if (msg.includes("archived")) return t(($) => $.collab_error_archived);
        return t(($) => $.collab_error_duplicate);
      }
    }
    return errorLabel(error);
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/40 px-3 py-2 text-caption">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="outline">{label(asset.kind)}</Badge>
          <span className="font-medium text-foreground">{displayText(asset.name)}</span>
          <span className="text-muted-foreground">{displayText(version.label)}</span>
        </div>
        <span className="text-muted-foreground">{t(($) => $.collab_binding_note)}</span>
      </div>

      <fieldset disabled={mutation.isPending} className="space-y-4">
        <div className="space-y-1.5">
          <span className="text-body font-medium">{t(($) => $.collab_step_template)}</span>
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            {templates.map((tpl) => {
              const selected = flowTemplate === tpl;
              return (
                <button
                  key={tpl}
                  type="button"
                  onClick={() => handleSelectTemplate(tpl)}
                  aria-pressed={selected}
                  className={`rounded-md border px-3 py-2 text-left text-caption transition-colors ${
                    selected
                      ? "border-primary bg-primary/10 font-medium text-foreground"
                      : "border-border bg-background text-muted-foreground hover:bg-surface-hover"
                  }`}
                >
                  {templateLabel(tpl)}
                </button>
              );
            })}
          </div>
          {showUnapprovedTrainHint && (
            <div
              role="note"
              className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-2.5 text-caption text-amber-800 dark:text-amber-300"
            >
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>{t(($) => $.collab_unapproved_train_hint)}</span>
            </div>
          )}
        </div>

        <div className="grid gap-3 sm:grid-cols-2">
          <AssetField label={t(($) => $.collab_step_assignee)}>
            {(id) => (
              <select
                id={id}
                value={assigneeValue}
                onChange={(e) => setAssigneeValue(e.target.value)}
                className="flex h-9 w-full rounded-md border bg-background px-3 text-body"
              >
                <option value="">{t(($) => $.collab_unassigned)}</option>
                {activeAgents.length > 0 && (
                  <optgroup label={t(($) => $.collab_group_agents)}>
                    {activeAgents.map((a) => (
                      <option key={a.id} value={`agent:${a.id}`}>
                        {a.name}
                      </option>
                    ))}
                  </optgroup>
                )}
                {(squads.data ?? []).length > 0 && (
                  <optgroup label={t(($) => $.collab_group_squads)}>
                    {(squads.data ?? []).map((s) => (
                      <option key={s.id} value={`squad:${s.id}`}>
                        {s.name}
                      </option>
                    ))}
                  </optgroup>
                )}
                {(members.data ?? []).length > 0 && (
                  <optgroup label={t(($) => $.collab_group_members)}>
                    {(members.data ?? []).map((m) => (
                      <option key={m.user_id} value={`member:${m.user_id}`}>
                        {displayText(m.name || m.user_id)}
                      </option>
                    ))}
                  </optgroup>
                )}
              </select>
            )}
          </AssetField>

          <div className="space-y-1.5">
            <span className="text-body font-medium">{t(($) => $.collab_step_status)}</span>
            <div className="grid grid-cols-2 gap-2">
              <button
                type="button"
                aria-pressed={status === "todo"}
                onClick={() => setStatus("todo")}
                className={`rounded-md border px-3 py-1.5 text-left text-caption ${
                  status === "todo"
                    ? "border-primary bg-primary/10 font-medium text-foreground"
                    : "border-border text-muted-foreground hover:bg-surface-hover"
                }`}
              >
                <div>{t(($) => $.collab_status_todo)}</div>
                <div className="text-[11px] text-muted-foreground">{t(($) => $.collab_status_todo_hint)}</div>
              </button>
              <button
                type="button"
                aria-pressed={status === "backlog"}
                onClick={() => setStatus("backlog")}
                className={`rounded-md border px-3 py-1.5 text-left text-caption ${
                  status === "backlog"
                    ? "border-primary bg-primary/10 font-medium text-foreground"
                    : "border-border text-muted-foreground hover:bg-surface-hover"
                }`}
              >
                <div>{t(($) => $.collab_status_backlog)}</div>
                <div className="text-[11px] text-muted-foreground">{t(($) => $.collab_status_backlog_hint)}</div>
              </button>
            </div>
          </div>
        </div>

        <AssetField label={t(($) => $.collab_title_label)}>
          {(id) => (
            <Input
              id={id}
              value={title}
              onChange={(e) => {
                setTitle(e.target.value);
                setTitleEdited(true);
              }}
              required
              maxLength={200}
            />
          )}
        </AssetField>

        <AssetField label={t(($) => $.collab_desc_label)}>
          {(id) => (
            <Textarea
              id={id}
              rows={3}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t(($) => $.collab_desc_placeholder)}
            />
          )}
        </AssetField>

        <div className="rounded-md border p-3">
          <div className="flex items-center gap-2">
            <Checkbox
              id="collab-attach-parent"
              checked={attachParent}
              onCheckedChange={(checked) => setAttachParent(checked === true)}
            />
            <label
              htmlFor="collab-attach-parent"
              className="flex cursor-pointer items-center gap-1.5 text-body font-medium"
            >
              <GitBranch className="size-3.5 text-muted-foreground" />
              {t(($) => $.collab_attach_parent)}
              {attachParent ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
            </label>
          </div>
          {attachParent && (
            <div className="mt-3 space-y-3">
              <div className="grid gap-3 sm:grid-cols-3">
                <div className="sm:col-span-2">
                  <AssetField label={t(($) => $.collab_parent_issue)}>
                    {(id) => (
                      <div className="space-y-1.5">
                        <Input
                          id={id}
                          value={parentQuery}
                          onChange={(e) => setParentQuery(e.target.value)}
                          placeholder={t(($) => $.collab_parent_search_placeholder)}
                        />
                        {parentIssueId && (
                          <div className="flex items-center justify-between rounded border bg-muted/40 px-2 py-1 text-caption">
                            <span>{displayText(parentIssueLabel) || "—"}</span>
                            <button
                              type="button"
                              className="text-muted-foreground underline"
                              onClick={() => {
                                setParentIssueId("");
                                setParentIssueLabel("");
                              }}
                            >
                              {t(($) => $.clear)}
                            </button>
                          </div>
                        )}
                        {parentSearch.data && parentSearch.data.issues.length > 0 && (
                          <ul className="max-h-36 overflow-y-auto rounded-md border bg-background text-caption">
                            {parentSearch.data.issues.map((item) => (
                              <li key={item.id}>
                                <button
                                  type="button"
                                  className="flex w-full items-center gap-2 px-2.5 py-1.5 text-left hover:bg-surface-hover"
                                  onClick={() => {
                                    setParentIssueId(item.id);
                                    setParentIssueLabel(`${item.identifier} · ${item.title}`);
                                    setParentQuery("");
                                  }}
                                >
                                  <span className="font-mono text-muted-foreground">{item.identifier}</span>
                                  <span className="truncate">{item.title}</span>
                                </button>
                              </li>
                            ))}
                          </ul>
                        )}
                      </div>
                    )}
                  </AssetField>
                </div>
                <AssetField label={t(($) => $.collab_stage_label)}>
                  {(id) => (
                    <Input
                      id={id}
                      type="number"
                      min={1}
                      step={1}
                      value={stageText}
                      onChange={(e) => setStageText(e.target.value)}
                      placeholder="1"
                    />
                  )}
                </AssetField>
              </div>
              <p className="text-caption text-muted-foreground">{t(($) => $.collab_stage_help)}</p>
            </div>
          )}
        </div>
      </fieldset>

      {(localError || mutation.isError) && (
        <p role="alert" className="text-body text-destructive">
          {localError || formatCollabError(mutation.error)}
        </p>
      )}

      <DialogFooter>
        <DialogClose render={<Button type="button" variant="outline" disabled={mutation.isPending} />}>
          {t(($) => $.cancel)}
        </DialogClose>
        <Button type="submit" disabled={mutation.isPending} aria-busy={mutation.isPending}>
          {mutation.isPending ? t(($) => $.collab_submitting) : t(($) => $.collab_submit)}
        </Button>
      </DialogFooter>
    </form>
  );
}
