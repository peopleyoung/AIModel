"use client";

import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, CheckCircle2, Loader2, RefreshCw, ShieldCheck } from "lucide-react";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import {
  annotationKeys,
  workspaceMcpPinnedToolsOptions,
  type DiscoveredWorkspaceMcpToolStatus,
  type WorkspaceMcpToolPin,
  type WorkspaceMcpToolRisk,
} from "@multica/core/annotations";
import type { WorkspaceMcpServer } from "@multica/core/types";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { useT } from "../../i18n";

interface EditableToolRow {
  tool_name: string;
  description: string;
  input_schema: Record<string, unknown>;
  schema_digest: string;
  risk: WorkspaceMcpToolRisk;
  approved: boolean;
  status?: DiscoveredWorkspaceMcpToolStatus;
  previous_schema_digest?: string;
}

export function McpToolPinDialog({
  wsId,
  server,
  open,
  onOpenChange,
}: {
  wsId: string;
  server: WorkspaceMcpServer | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("settings");
  const queryClient = useQueryClient();
  const serverId = server?.id ?? "";

  const pinnedQuery = useQuery({
    ...workspaceMcpPinnedToolsOptions(wsId, serverId),
    enabled: Boolean(open && wsId && serverId),
  });

  const [rows, setRows] = useState<EditableToolRow[]>([]);
  const [removedPins, setRemovedPins] = useState<WorkspaceMcpToolPin[]>([]);
  const [protocolVersion, setProtocolVersion] = useState("");
  const [hasDiscovered, setHasDiscovered] = useState(false);

  useEffect(() => {
    if (!open) {
      setRows([]);
      setRemovedPins([]);
      setProtocolVersion("");
      setHasDiscovered(false);
      return;
    }
    if (pinnedQuery.data && !hasDiscovered) {
      setRows(
        pinnedQuery.data.map((pin) => ({
          tool_name: pin.tool_name,
          description: pin.description,
          input_schema: pin.input_schema,
          schema_digest: pin.schema_digest,
          risk: pin.risk,
          approved: pin.approved,
        })),
      );
    }
  }, [open, pinnedQuery.data, hasDiscovered]);

  const discoverMutation = useMutation({
    mutationFn: () => api.discoverWorkspaceMcpTools(wsId, serverId),
    onSuccess: (result) => {
      setHasDiscovered(true);
      setProtocolVersion(result.protocol_version);
      setRemovedPins(result.removed_pins);
      setRows(
        result.tools.map((tool) => ({
          tool_name: tool.tool_name,
          description: tool.description,
          input_schema: tool.input_schema,
          schema_digest: tool.schema_digest,
          risk: tool.risk,
          // Drifted tools always require explicit re-approval.
          approved: tool.status === "unchanged" ? tool.previously_approved : false,
          status: tool.status,
          previous_schema_digest: tool.previous_schema_digest,
        })),
      );
    },
    onError: (err) => {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.mcp_pins.discover_failed),
      );
    },
  });

  const saveMutation = useMutation({
    mutationFn: () =>
      api.saveWorkspaceMcpPinnedTools(
        wsId,
        serverId,
        rows.map((row) => ({
          tool_name: row.tool_name,
          description: row.description,
          input_schema: row.input_schema,
          schema_digest: row.schema_digest,
          risk: row.risk,
          approved: row.approved,
        })),
      ),
    onSuccess: (saved) => {
      queryClient.setQueryData(annotationKeys.mcpPinnedTools(wsId, serverId), saved);
      toast.success(t(($) => $.mcp_pins.saved_toast));
      onOpenChange(false);
    },
    onError: (err) => {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.mcp_pins.save_failed),
      );
    },
  });

  const approvedCount = rows.filter((r) => r.approved).length;

  const updateRow = (toolName: string, patch: Partial<EditableToolRow>) => {
    setRows((prev) =>
      prev.map((row) => (row.tool_name === toolName ? { ...row, ...patch } : row)),
    );
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="flex max-h-[85vh] flex-col sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ShieldCheck className="size-4 text-primary" aria-hidden="true" />
            {t(($) => $.mcp_pins.title, { name: server?.name ?? "" })}
          </DialogTitle>
          <DialogDescription>{t(($) => $.mcp_pins.description)}</DialogDescription>
        </DialogHeader>

        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-surface-border pb-3">
          <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
            <span>
              {t(($) => $.mcp_pins.approved_summary, {
                approved: approvedCount,
                total: rows.length,
              })}
            </span>
            {protocolVersion ? (
              <Badge variant="outline">MCP {protocolVersion}</Badge>
            ) : null}
          </div>
          <Button
            type="button"
            variant="secondary"
            size="sm"
            disabled={!serverId || discoverMutation.isPending || saveMutation.isPending}
            aria-busy={discoverMutation.isPending || undefined}
            onClick={() => discoverMutation.mutate()}
          >
            {discoverMutation.isPending ? (
              <Loader2 className="size-4 animate-spin" aria-hidden="true" />
            ) : (
              <RefreshCw className="size-4" aria-hidden="true" />
            )}
            {t(($) => $.mcp_pins.discover_action)}
          </Button>
        </div>

        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto py-2">
          {pinnedQuery.isLoading && !hasDiscovered ? (
            <div className="flex items-center justify-center py-8 text-muted-foreground">
              <Loader2 className="size-4 animate-spin" aria-hidden="true" />
            </div>
          ) : rows.length === 0 ? (
            <div className="rounded-lg border border-dashed border-surface-border px-4 py-8 text-center text-caption text-muted-foreground">
              {t(($) => $.mcp_pins.empty)}
            </div>
          ) : (
            <ul className="space-y-2">
              {rows.map((row) => (
                <li
                  key={row.tool_name}
                  className="rounded-lg border border-surface-border bg-surface p-3"
                >
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <label className="flex min-w-0 flex-1 cursor-pointer items-start gap-2.5">
                      <input
                        type="checkbox"
                        className="mt-1 size-4 accent-primary"
                        checked={row.approved}
                        disabled={saveMutation.isPending}
                        onChange={(e) =>
                          updateRow(row.tool_name, { approved: e.target.checked })
                        }
                      />
                      <span className="min-w-0 flex-1 space-y-1">
                        <span className="flex flex-wrap items-center gap-2">
                          <code className="font-mono text-body font-medium text-foreground">
                            {row.tool_name}
                          </code>
                          {row.status === "new" ? (
                            <Badge variant="secondary">{t(($) => $.mcp_pins.status_new)}</Badge>
                          ) : null}
                          {row.status === "drifted" ? (
                            <Badge variant="destructive" className="gap-1">
                              <AlertTriangle className="size-3" aria-hidden="true" />
                              {t(($) => $.mcp_pins.status_drifted)}
                            </Badge>
                          ) : null}
                          {row.status === "unchanged" ? (
                            <Badge variant="outline" className="gap-1">
                              <CheckCircle2 className="size-3" aria-hidden="true" />
                              {t(($) => $.mcp_pins.status_unchanged)}
                            </Badge>
                          ) : null}
                        </span>
                        {row.description ? (
                          <span className="block text-caption text-muted-foreground">
                            {row.description}
                          </span>
                        ) : null}
                        <span className="block break-all font-mono text-micro text-muted-foreground">
                          {t(($) => $.mcp_pins.schema_digest, {
                            digest: row.schema_digest.slice(0, 24),
                          })}
                        </span>
                      </span>
                    </label>

                    <label className="flex shrink-0 items-center gap-1.5 text-caption text-muted-foreground">
                      <span>{t(($) => $.mcp_pins.risk_label)}</span>
                      <select
                        className="rounded-md border border-input bg-background px-2 py-1 text-caption text-foreground"
                        value={row.risk}
                        disabled={saveMutation.isPending}
                        onChange={(e) =>
                          updateRow(row.tool_name, {
                            risk: e.target.value as WorkspaceMcpToolRisk,
                          })
                        }
                      >
                        <option value="read">{t(($) => $.mcp_pins.risk_read)}</option>
                        <option value="write">{t(($) => $.mcp_pins.risk_write)}</option>
                        <option value="compute">{t(($) => $.mcp_pins.risk_compute)}</option>
                      </select>
                    </label>
                  </div>

                  <details className="mt-2">
                    <summary className="cursor-pointer text-caption text-muted-foreground hover:text-foreground">
                      {t(($) => $.mcp_pins.view_schema)}
                    </summary>
                    <pre className="mt-1.5 max-h-40 overflow-auto rounded-md bg-muted/40 p-2 font-mono text-micro text-foreground">
                      {JSON.stringify(row.input_schema, null, 2)}
                    </pre>
                  </details>
                </li>
              ))}
            </ul>
          )}

          {removedPins.length > 0 ? (
            <div
              role="status"
              className="rounded-lg border border-destructive/30 bg-destructive/5 p-3 text-caption text-destructive"
            >
              {t(($) => $.mcp_pins.removed_notice, {
                names: removedPins.map((p) => p.tool_name).join(", "),
              })}
            </div>
          ) : null}
        </div>

        <DialogFooter>
          <DialogClose render={<Button type="button" variant="outline" disabled={saveMutation.isPending} />}>
            {t(($) => $.mcp.cancel)}
          </DialogClose>
          <Button
            type="button"
            variant="default"
            disabled={saveMutation.isPending || rows.length === 0}
            aria-busy={saveMutation.isPending || undefined}
            onClick={() => saveMutation.mutate()}
          >
            {saveMutation.isPending ? (
              <Loader2 className="size-4 animate-spin" aria-hidden="true" />
            ) : null}
            {t(($) => $.mcp_pins.save_action)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
