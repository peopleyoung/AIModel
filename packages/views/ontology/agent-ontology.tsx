"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import type { OntologyAgentConfig } from "@multica/core/api/ontology-schema";
import { projectListOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";

export const agentOntologyKey = (workspaceId: string, agentId: string) =>
  ["ontology", workspaceId, "agent", agentId] as const;

const tools = [
  "annotation_datasets",
  "annotation_preview",
  "annotation_create",
  "annotation_submit",
  "annotation_task",
  "annotation_writeback",
] as const;

export function AgentOntology({ workspaceId, agentId, canEdit }: { workspaceId: string; agentId: string; canEdit: boolean }) {
  const { t } = useT("agents");
  const queryClient = useQueryClient();
  const key = agentOntologyKey(workspaceId, agentId);
  const config = useQuery({ queryKey: key, queryFn: () => api.getAgentOntology(agentId), enabled: Boolean(workspaceId) });
  const [draft, setDraft] = useState<OntologyAgentConfig>();
  const current = draft ?? config.data;
  const projectId = current?.binding.project_id ?? "";
  const versionId = current?.binding.version_id ?? "";
  const projects = useQuery(projectListOptions(workspaceId));
  const versions = useQuery({
    queryKey: ["ontology", workspaceId, "versions", projectId],
    queryFn: () => api.listPublishedOntologies(workspaceId, projectId),
    enabled: Boolean(projectId),
  });
  const version = useQuery({
    queryKey: ["ontology", workspaceId, "version", versionId],
    queryFn: () => api.getPublishedOntology(workspaceId, versionId),
    enabled: Boolean(versionId),
  });
  const mcpServers = useQuery({
    queryKey: ["ontology", workspaceId, "agent", agentId, "mcp"],
    queryFn: () => api.listAgentMcpServers(agentId),
    enabled: canEdit && Boolean(versionId),
    staleTime: 0,
    refetchOnMount: "always",
  });
  const save = useMutation({
    mutationFn: (input: OntologyAgentConfig) => api.saveAgentOntology(agentId, input),
    onSuccess: (saved) => {
      queryClient.setQueryData(key, saved);
      setDraft(undefined);
    },
  });

  if (!current) return null;
  const selection = "w-full min-w-0 rounded-md border bg-background px-2 py-1 text-body";
  return (
    <fieldset className="min-w-0 space-y-3 rounded-lg border p-4" disabled={!canEdit || save.isPending}>
      <legend className="px-1 text-label font-medium">{t(($) => $.ontology.title)}</legend>
      <label className="flex items-center gap-2 text-body">
        <input
          type="checkbox"
          checked={current.extraction_enabled}
          onChange={(event) => setDraft({ ...current, extraction_enabled: event.target.checked })}
        />
        {t(($) => $.ontology.enable_extraction)}
      </label>
      <label className="block space-y-1 text-label">
        <span>{t(($) => $.ontology.project)}</span>
        <select
          className={selection}
          value={projectId}
          onChange={(event) => setDraft({
            ...current,
            binding: { project_id: event.target.value || undefined, tools: {} },
          })}
        >
          <option value="">{t(($) => $.ontology.choose_project)}</option>
          {projects.data?.map((project) => <option key={project.id} value={project.id}>{project.title}</option>)}
        </select>
      </label>
      {projectId && (
        <label className="block space-y-1 text-label">
          <span>{t(($) => $.ontology.version)}</span>
          <select
            className={selection}
            value={versionId}
            onChange={(event) => setDraft({
              ...current,
              binding: { project_id: projectId, version_id: event.target.value || undefined, tools: {} },
            })}
          >
            <option value="">{t(($) => $.ontology.unbound)}</option>
            {versions.data?.map((item) => (
              <option key={item.id} value={item.id}>{item.domain} · {new Date(item.published_at).toLocaleString()}</option>
            ))}
          </select>
        </label>
      )}
      {version.data?.catalog.behaviors.map((behavior) => {
        const remote = current.binding.remote_tools?.[behavior.name];
        const updateRemote = (serverId: string, name: string) => {
          const remoteTools = { ...current.binding.remote_tools, [behavior.name]: { server_id: serverId, name } };
          setDraft({ ...current, binding: { ...current.binding, remote_tools: remoteTools } });
        };
        const servers = mcpServers.data?.filter((item) => item.enabled && item.transport === "http") ?? [];
        return <fieldset className="space-y-1 text-label" key={behavior.name}>
          <legend>{behavior.label}</legend>
          {behavior.description && <span className="block text-caption text-muted-foreground">{behavior.description}</span>}
          <select
            className={selection}
            aria-label={behavior.label}
            value={remote ? "mcp" : current.binding.tools[behavior.name] ?? ""}
            onChange={(event) => {
              const next = { ...current.binding.tools };
              const remoteTools = { ...current.binding.remote_tools };
              if (event.target.value === "mcp") {
                delete next[behavior.name];
                remoteTools[behavior.name] = { server_id: "", name: "" };
              } else if (event.target.value) next[behavior.name] = event.target.value;
              else delete next[behavior.name];
              if (event.target.value !== "mcp") delete remoteTools[behavior.name];
              setDraft({ ...current, binding: { ...current.binding, tools: next, remote_tools: remoteTools } });
            }}
          >
            <option value="">{t(($) => $.ontology.missing_tool)}</option>
            {tools.map((tool) => (
              <option
                key={tool}
                value={tool}
                disabled={Object.entries(current.binding.tools).some(([name, assigned]) => name !== behavior.name && assigned === tool)}
              >
                {t(($) => $.ontology.tools[tool])}
              </option>
            ))}
            <option value="mcp" disabled={!remote && servers.length === 0}>{t(($) => $.ontology.remote_mcp)}</option>
          </select>
          {remote && <div className="grid gap-2 sm:grid-cols-2">
            <label className="block space-y-1">
              {t(($) => $.ontology.mcp_server)}
              <select className={selection} value={remote.server_id} onChange={(event) => updateRemote(event.target.value, remote.name)}>
                <option value="">{t(($) => $.ontology.choose_mcp_server)}</option>
                {remote.server_id && !servers.some((server) => server.id === remote.server_id) &&
                  <option value={remote.server_id}>{t(($) => $.ontology.mcp_unavailable)}</option>}
                {servers.map((server) => <option key={server.id} value={server.id}>{server.name}</option>)}
              </select>
            </label>
            <label className="block space-y-1">
              {t(($) => $.ontology.mcp_tool)}
              <Input value={remote.name} onChange={(event) => updateRemote(remote.server_id, event.target.value)} />
            </label>
          </div>}
        </fieldset>;
      })}
      {save.error && <p role="alert" className="text-caption text-destructive">{save.error.message}</p>}
      {(versions.isError || version.isError) && <p role="alert" className="text-caption text-destructive">{t(($) => $.ontology.load_failed)}</p>}
      {canEdit && <Button
        disabled={!draft || Object.values(current.binding.remote_tools ?? {}).some((item) => !item.server_id || !item.name.trim())}
        onClick={() => save.mutate({
          ...current,
          binding: versionId ? current.binding : { tools: {} },
        })}
      >{t(($) => $.ontology.save)}</Button>}
    </fieldset>
  );
}
