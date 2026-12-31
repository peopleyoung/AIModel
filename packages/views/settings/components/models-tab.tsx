"use client";

import { useState, type FormEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, Plus } from "lucide-react";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { workspaceModelsOptions, workspaceModelChannelsOptions, discoverWorkspaceModelsOptions } from "@multica/core/workspace/queries";
import {
  useSaveWorkspaceModelChannel,
  useDeleteWorkspaceModelChannel,
  useBatchCreateWorkspaceModels,
  useSaveWorkspaceModel,
  useDeleteWorkspaceModel,
} from "@multica/core/workspace/mutations";
import type {
  WorkspaceModelChannel,
  WorkspaceModel,
  WorkspaceModelInput,
} from "@multica/core/types/workspace-model";
import { Badge } from "@multica/ui/components/ui/badge";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@multica/ui/components/ui/collapsible";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from "@multica/ui/components/ui/select";
import {
  Dialog,
  DialogTrigger,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogFooter,
  DialogClose,
} from "@multica/ui/components/ui/dialog";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogCancel,
  AlertDialogAction,
} from "@multica/ui/components/ui/alert-dialog";
import {
  SettingsTab,
  SettingsCard,
  SettingsReadOnlyNotice,
} from "./settings-layout";
import { useT } from "../../i18n";
import { ModelConnectionTest } from "./model-connection-test";

const modelAPIs = [
  { value: "chat_completions", label: "Chat Completions" },
  { value: "responses", label: "Responses" },
] as const;

const newModel: WorkspaceModelInput = {
  name: "",
  channel_id: "",
  model: "",
  purpose: "chat",
  is_default: false,
  enabled: true,
  capabilities: {
    api: "chat_completions",
    streaming_tool_calls: false,
    json_object: false,
    context_tokens: 1_000_000,
    max_output_tokens: 256_000,
    max_tool_argument_bytes: 65536,
    max_tools: 128,
    image_input: false,
  },
};

export function ModelsTab() {
  const wsId = useCurrentWorkspace()?.id ?? "";
  return <WorkspaceModels key={wsId} wsId={wsId} />;
}

function WorkspaceModels({ wsId }: { wsId: string }) {
  const { t } = useT("settings");
  const { role } = useCurrentMember(wsId);
  const canManage = role === "owner" || role === "admin";
  const models = useQuery(workspaceModelsOptions(wsId));
  const channels = useQuery(workspaceModelChannelsOptions(wsId));
  const saveChannel = useSaveWorkspaceModelChannel(wsId);
  const removeChannel = useDeleteWorkspaceModelChannel(wsId);
  const batch = useBatchCreateWorkspaceModels(wsId);
  const [channel, setChannel] = useState<WorkspaceModelChannel | null>(null);
  const [mode, setMode] = useState<"channel" | "batch" | "model">("channel");
  const [clearKey, setClearKey] = useState(false);
  const [selected, setSelected] = useState<string[]>([]);
  const save = useSaveWorkspaceModel(wsId);
  const remove = useDeleteWorkspaceModel(wsId);
  const [editing, setEditing] = useState<WorkspaceModel | null>(null);
  const [draft, setDraft] = useState<WorkspaceModelInput>(newModel);

  const [open, setOpen] = useState(false);
  const [deleting, setDeleting] = useState<WorkspaceModel | WorkspaceModelChannel | null>(null);
  const [error, setError] = useState("");
  const [deleteError, setDeleteError] = useState("");

  const busy = save.isPending || saveChannel.isPending || batch.isPending;
  const removing = remove.isPending || removeChannel.isPending;
  const discovery = useQuery(discoverWorkspaceModelsOptions(wsId, open && mode === "batch" && channel ? channel.id : ""));

  function startChannel(current: WorkspaceModelChannel | null) {
    setClearKey(false);
    setMode("channel");
    setChannel(current);
    setError("");
  }

  function startBatch(current: WorkspaceModelChannel) {
    setEditing(null);
    setMode("batch");
    setChannel(current);
    setSelected([]);
    setDraft({ ...newModel, channel_id: current.id });
    setError("");
  }

  function startEditor(model: WorkspaceModel | null) {
    setMode("model");
    setEditing(model);
    setDraft(
      model
        ? {
            name: model.name,
            channel_id: model.channel_id,
            model: model.model,
            purpose: model.purpose === "embedding" ? "embedding" : "chat",
            is_default: model.is_default,
            enabled: model.enabled,
            capabilities: { ...model.capabilities },
          }
        : {
            ...newModel,
            channel_id: draft.channel_id,
            purpose: draft.purpose,
            capabilities: { ...newModel.capabilities },
            is_default: models.data?.every((model) => model.purpose !== draft.purpose) ?? false,
          },
    );
    setError("");
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    setError("");
    try {
      if (mode === "batch") {
        await batch.mutateAsync({ channel_id: draft.channel_id, purpose: draft.purpose ?? "chat", model_ids: selected });
      } else {
        await save.mutateAsync({ id: editing?.id, input: draft });
      }
      setOpen(false);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t(($) => $.models.save_failed),
      );
    }
  }

  const purposes = [
    { value: "chat", label: t(($) => $.models.purpose_chat) },
    { value: "embedding", label: t(($) => $.models.purpose_embedding) },
  ] as const;
  const embedding = draft.purpose === "embedding";

  const probe = discovery.data;
  const failure = discovery.isError ? "unknown" : probe && !probe.ok ? probe.error_code : undefined;
  const editor = (
    <DialogContent className="max-h-[85vh] overflow-y-auto">
      <form onSubmit={submit} className="space-y-4">
        <DialogHeader>
          <DialogTitle>
            {mode === "model" && editing ? t(($) => $.models.edit) : t(($) => $.models.add)} · {channel?.name}
          </DialogTitle>
        </DialogHeader>
        <div className="space-y-1.5">
          <Label htmlFor="model-purpose">{t(($) => $.models.purpose)}</Label>
          <Select
            items={purposes}
            value={draft.purpose ?? "chat"}
            disabled={busy || (mode === "model" && editing !== null)}
            onValueChange={(purpose) => {
              if (purpose !== "chat" && purpose !== "embedding") return;
              setSelected([]);
              const first = models.data?.every((model) => model.purpose !== purpose) ?? false;
              setDraft({ ...draft, purpose, is_default: first, enabled: true });
            }}
          >
            <SelectTrigger id="model-purpose" className="w-full"><SelectValue /></SelectTrigger>
            <SelectContent>
              {purposes.map(({ value, label }) => (
                <SelectItem key={value} value={value}>{label}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        {mode === "batch" ? (
          <>
            {discovery.isFetching ? <p role="status">{t(($) => $.models.loading)}</p> : failure ? (
              <div className="space-y-2">
                <p role="alert" className="text-body text-destructive">{failure === "auth_failed" ? t(($) => $.models.channel.auth) : failure === "network_error" ? t(($) => $.models.channel.network) : failure === "invalid_response" ? t(($) => $.models.channel.invalid) : t(($) => $.models.load_failed)}</p>
                <Button type="button" variant="outline" onClick={() => discovery.refetch()}>{t(($) => $.models.retry)}</Button>
              </div>
            ) : probe?.ok && probe.models.length ? (
              <>
                <fieldset className="max-h-60 space-y-2 overflow-y-auto">
                  <legend className="mb-2 text-label">{t(($) => $.models.channel.pick)}</legend>
                  {probe.models.map((id) => (
                    <label key={id} className="flex items-center gap-2 break-all text-body">
                      <input type="checkbox" disabled={busy || (selected.length >= 100 && !selected.includes(id))}
                        checked={selected.includes(id)} onChange={(e) => setSelected(e.target.checked ? [...selected, id] : selected.filter((item) => item !== id))} />
                      {id}
                    </label>
                  ))}
                </fieldset>
                {!embedding && <label className="flex items-center gap-2 text-body"><input type="checkbox" required />{t(($) => $.models.streaming_tools)}</label>}
              </>
            ) : <p role="status">{t(($) => $.models.channel.none)}</p>}
            <Button type="button" variant="outline" disabled={busy} onClick={() => startEditor(null)}>{t(($) => $.models.channel.manual)}</Button>
          </>
        ) : <>
        <div className="space-y-1.5">
          <Label htmlFor="model-name">{t(($) => $.models.name)}</Label>
          <Input
            id="model-name"
            required
            maxLength={100}
            value={draft.name}
            onChange={(e) => setDraft({ ...draft, name: e.target.value })}
          />
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="model-upstream">{t(($) => $.models.model_id)}</Label>
          <Input
            id="model-upstream"
            required
            maxLength={200}
            value={draft.model}
            onChange={(e) => setDraft({ ...draft, model: e.target.value })}
          />
        </div>
        {!embedding && <div className="space-y-1.5">
          <Label htmlFor="model-api">{t(($) => $.models.api)}</Label>
          <Select
            items={modelAPIs}
            value={draft.capabilities.api ?? "chat_completions"}
            onValueChange={(value) => {
              if (value === "chat_completions" || value === "responses") {
                setDraft({ ...draft, capabilities: { ...draft.capabilities, api: value } });
              }
            }}
          >
            <SelectTrigger id="model-api" className="w-full"><SelectValue /></SelectTrigger>
            <SelectContent>
              {modelAPIs.map(({ value, label }) => (
                <SelectItem key={value} value={value}>{label}</SelectItem>
              ))}
            </SelectContent>
          </Select>
          <p className="text-caption text-muted-foreground">{t(($) => $.models.api_help)}</p>
        </div>}
        {!embedding && <fieldset className="space-y-3">
          <legend className="mb-2 text-label font-medium">
            {t(($) => $.models.capabilities)}
          </legend>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.models.capabilities_help)}
          </p>
          <div className="grid grid-cols-2 gap-3">
            {(
              [
                ["context_tokens", t(($) => $.models.context_tokens)],
                ["max_output_tokens", t(($) => $.models.output_tokens)],
                ["max_tool_argument_bytes", t(($) => $.models.tool_bytes)],
                ["max_tools", t(($) => $.models.tools)],
              ] as const
            ).map(([key, label]) => (
              <div key={key} className="space-y-1.5">
                <Label htmlFor={`model-${key}`}>{label}</Label>
                <Input
                  id={`model-${key}`}
                  type="number"
                  required
                  min={1}
                  max={
                    key === "max_tools"
                      ? 128
                      : key === "max_tool_argument_bytes"
                        ? 1048576
                        : 10000000
                  }
                  value={draft.capabilities[key]}
                  onChange={(e) =>
                    setDraft({
                      ...draft,
                      capabilities: {
                        ...draft.capabilities,
                        [key]: Number(e.target.value),
                      },
                    })
                  }
                />
              </div>
            ))}
          </div>
          <label className="flex items-center gap-2 text-body">
            <input
              type="checkbox"
              required
              checked={draft.capabilities.streaming_tool_calls}
              onChange={(e) =>
                setDraft({
                  ...draft,
                  capabilities: {
                    ...draft.capabilities,
                    streaming_tool_calls: e.target.checked,
                  },
                })
              }
            />
            {t(($) => $.models.streaming_tools)}
          </label>
          <label className="flex items-center gap-2 text-body">
            <input
              type="checkbox"
              checked={draft.capabilities.image_input}
              onChange={(e) =>
                setDraft({
                  ...draft,
                  capabilities: {
                    ...draft.capabilities,
                    image_input: e.target.checked,
                  },
                })
              }
            />
            {t(($) => $.models.images)}
          </label>
          <label className="flex items-center gap-2 text-body">
            <input
              type="checkbox"
              checked={draft.capabilities.json_object}
              onChange={(e) =>
                setDraft({
                  ...draft,
                  capabilities: {
                    ...draft.capabilities,
                    json_object: e.target.checked,
                  },
                })
              }
            />
            {t(($) => $.models.json)}
          </label>
        </fieldset>}
        <label className="flex items-center gap-2 text-body">
          <input
            type="checkbox"
            checked={draft.is_default}
            onChange={(e) =>
              setDraft({
                ...draft,
                is_default: e.target.checked,
                ...(e.target.checked ? { enabled: true } : {}),
              })
            }
          />
          {t(($) => $.models.default)}
        </label>
        <label className="flex items-center gap-2 text-body">
          <input
            type="checkbox"
            disabled={draft.is_default}
            checked={draft.enabled}
            onChange={(e) => setDraft({ ...draft, enabled: e.target.checked })}
          />
          {t(($) => $.models.enabled)}
        </label>
        </>}
        {error && (
          <p role="alert" className="text-body text-destructive">
            {error}
          </p>
        )}
        {mode === "model" && <>
        <p className="text-caption text-muted-foreground">{t(($) => $.models.connection.help)}</p>
        <ModelConnectionTest
          wsId={wsId}
          modelId={editing?.id}
          config={draft}
          disabled={busy}
        />
        </>}
        <DialogFooter>
          <DialogClose
            render={
              <Button
                type="button"
                variant="outline"
                disabled={busy}
              />
            }
          >
            {t(($) => $.models.cancel)}
          </DialogClose>
          <Button
            type="submit"
            disabled={busy || (mode === "batch" && !selected.length)}
            aria-busy={busy}
          >
            {busy
              ? t(($) => $.models.saving)
              : t(($) => $.models.save)}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  );

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!busy) {
          setOpen(next);
          if (!next) saveChannel.reset();
        }
      }}
    >
      <SettingsTab
        title={t(($) => $.models.title)}
        scope="workspace"
        actions={
          canManage ? (
            <DialogTrigger
              render={<Button onClick={() => startChannel(null)} />}
            >
              <Plus />
              {t(($) => $.models.channel.add)}
            </DialogTrigger>
          ) : undefined
        }
      >
        {!canManage && <SettingsReadOnlyNotice wsId={wsId} />}
        {canManage && !!models.data?.length && <p className="text-caption text-muted-foreground">{t(($) => $.models.connection.help)}</p>}
        {models.isError || channels.isError ? (
          <p role="alert">
            {t(($) => $.models.load_failed)}{" "}
            <Button variant="outline" onClick={() => { void models.refetch(); void channels.refetch(); }}>
              {t(($) => $.models.retry)}
            </Button>
          </p>
        ) : models.isPending || channels.isPending ? (
          <p role="status">{t(($) => $.models.loading)}</p>
        ) : !channels.data.length ? (
          <p className="text-body text-muted-foreground">{t(($) => $.models.channel.empty)}</p>
        ) : channels.data.map((current) => {
          const children = models.data.filter((model) => model.channel_id === current.id);
          const addModel = (
            <DialogTrigger render={<Button variant="outline" onClick={() => startBatch(current)} />}>
              <Plus />{t(($) => $.models.add)}
            </DialogTrigger>
          );
          return <SettingsCard key={current.id}>
            <Collapsible>
              <div className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3">
                <h3 className="min-w-0 flex-1 basis-48">
                  <CollapsibleTrigger className="group flex w-full min-w-0 items-center gap-2 rounded-md text-left focus-visible:ring-2 focus-visible:ring-ring">
                    <ChevronRight aria-hidden className="size-4 shrink-0 transition-transform group-aria-expanded:rotate-90 motion-reduce:transition-none" />
                    <span className="min-w-0">
                      <span className="block truncate text-body font-medium" title={current.name}>{current.name}</span>
                      <span className="block truncate text-caption text-muted-foreground" title={current.base_url}>{current.base_url}</span>
                    </span>
                    <Badge variant="secondary">{children.length}</Badge>
                  </CollapsibleTrigger>
                </h3>
                {canManage && <div className="flex flex-wrap gap-2" onClick={event => event.stopPropagation()}>
                  {addModel}
                  <DialogTrigger render={<Button variant="outline" onClick={() => startChannel(current)} aria-label={`${t(($) => $.models.channel.edit)} ${current.name}`} />}>
                    {t(($) => $.models.channel.edit)}
                  </DialogTrigger>
                  <Button variant="ghost" aria-label={`${t(($) => $.models.channel.delete)} ${current.name}`} onClick={() => { setDeleting(current); setDeleteError(""); }}>
                    {t(($) => $.models.channel.delete)}
                  </Button>
                </div>}
              </div>
              <CollapsibleContent
                className="h-(--collapsible-panel-height) overflow-hidden transition-[height] duration-200 ease-out data-starting-style:h-0 data-ending-style:h-0 motion-reduce:transition-none"
                onClick={event => event.stopPropagation()}
              >
                {!children.length ? (
                  <div className="flex flex-wrap items-center gap-2 px-4 pb-3 text-caption text-muted-foreground">
                    {t(($) => $.models.empty)}
                    {canManage && addModel}
                  </div>
                ) : (
                  <ul className="divide-y divide-border border-t">
                    {children.map((model) => (
                      <li
                        key={model.id}
                        className="flex flex-col items-start justify-between gap-2 px-4 py-2 sm:flex-row"
                      >
                        <div className="min-w-0 flex-1">
                          <p className="break-words text-body font-medium">
                            {model.name}
                            {model.is_default && (
                              <span className="ml-2 text-caption text-muted-foreground">
                                {t(($) => $.models.default_badge)}
                              </span>
                            )}
                            {!model.enabled && (
                              <span className="ml-2 text-caption text-muted-foreground">
                                {t(($) => $.models.disabled)}
                              </span>
                            )}
                          </p>
                          <p className="break-all text-caption text-muted-foreground">
                            {purposes.find(({ value }) => value === model.purpose)?.label ?? t(($) => $.models.purpose_unknown)}
                            {" · "}{model.model}
                          </p>
                        </div>
                        {canManage && model.purpose !== "unknown" && (
                          <div className="w-full min-w-0 sm:w-auto sm:max-w-[60%]">
                            <ModelConnectionTest
                              wsId={wsId}
                              modelId={model.id}
                              config={model}
                              name={model.name}
                              actions={
                                <>
                                  <DialogTrigger
                                    render={
                                      <Button
                                        variant="outline"
                                        onClick={() => { setChannel(current); startEditor(model); }}
                                        aria-label={`${t(($) => $.models.edit)} ${model.name}`}
                                      />
                                    }
                                  >
                                    {t(($) => $.models.edit)}
                                  </DialogTrigger>
                                  <Button
                                    variant="ghost"
                                    onClick={() => {
                                      setDeleting(model);
                                      setDeleteError("");
                                    }}
                                    aria-label={`${t(($) => $.models.delete)} ${model.name}`}
                                  >
                                    {t(($) => $.models.delete)}
                                  </Button>
                                </>
                              }
                            />
                          </div>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
              </CollapsibleContent>
            </Collapsible>
          </SettingsCard>;
        })}
      </SettingsTab>
      {mode === "channel" ? (
        <DialogContent key={channel?.id ?? "new"} className="max-h-[85vh] overflow-y-auto">
          <form className="space-y-4" onSubmit={async (event) => {
            event.preventDefault();
            const data = new FormData(event.currentTarget);
            const key = String(data.get("api_key") ?? "");
            setError("");
            try {
              const saved = await saveChannel.mutateAsync({ id: channel?.id, input: {
                name: String(data.get("name")), base_url: String(data.get("base_url")),
                ...(data.has("clear") ? { api_key: "" } : key ? { api_key: key } : {}),
              }});
              if (channel) setOpen(false);
              else startBatch(saved);
            } catch {
              setError(t(($) => $.models.channel.failed));
            } finally {
              saveChannel.reset();
            }
          }}>
            <DialogHeader><DialogTitle>{channel ? t(($) => $.models.channel.edit) : t(($) => $.models.channel.add)}</DialogTitle></DialogHeader>
            <Label htmlFor="channel-name">{t(($) => $.models.channel.name)}</Label>
            <Input id="channel-name" name="name" required maxLength={100} defaultValue={channel?.name} />
            <Label htmlFor="channel-url">{t(($) => $.models.base_url)}</Label>
            <Input id="channel-url" type="url" name="base_url" required maxLength={2048} placeholder="https://api.example.com/v1" defaultValue={channel?.base_url} />
            <Label htmlFor="channel-key">{t(($) => $.models.api_key)}</Label>
            <Input id="channel-key" type="password" autoComplete="new-password" name="api_key" maxLength={8192} disabled={clearKey} />
            <p className="text-caption text-muted-foreground">{channel?.has_api_key ? t(($) => $.models.key_keep) : t(($) => $.models.key_help)}</p>
            {channel?.has_api_key && <label className="flex items-center gap-2 text-body"><input name="clear" type="checkbox" checked={clearKey} onChange={(e) => setClearKey(e.target.checked)} />{t(($) => $.models.clear_key)}</label>}
            {channel && <p className="text-caption text-muted-foreground">{t(($) => $.models.channel.shared)}</p>}
            {error && <p role="alert" className="text-destructive">{error}</p>}
            <DialogFooter>
              <DialogClose render={<Button type="button" variant="outline" disabled={busy} />}>{t(($) => $.models.cancel)}</DialogClose>
              <Button type="submit" disabled={busy} aria-busy={busy}>{busy ? t(($) => $.models.saving) : t(($) => $.models.save)}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      ) : editor}
      <AlertDialog
        open={!!deleting}
        onOpenChange={(next) => {
          if (!next && !removing) setDeleting(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.models.delete_title, { name: deleting?.name })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {deleting && "model" in deleting ? t(($) => $.models.delete_help) : t(($) => $.models.channel.blocked)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {deleteError && (
            <p role="alert" className="text-destructive">
              {deleteError}
            </p>
          )}
          <AlertDialogFooter>
            <AlertDialogCancel disabled={removing}>
              {t(($) => $.models.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={removing}
              onClick={async (event) => {
                event.preventDefault();
                if (!deleting) return;
                try {
                  if ("model" in deleting) await remove.mutateAsync(deleting.id);
                  else await removeChannel.mutateAsync(deleting.id);
                  setDeleting(null);
                } catch (err) {
                  setDeleteError(
                    err instanceof Error
                      ? err.message
                      : t(($) => $.models.delete_failed),
                  );
                }
              }}
            >
              {t(($) => $.models.delete)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Dialog>
  );
}
