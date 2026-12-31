"use client";

import { displayText } from "../common/display-text";
import { useMemo } from "react";
import { Info, Plus, User } from "lucide-react";
import type { AssetLinkedIssueSummary, AssetRecord } from "@multica/core/assets";
import { useWorkspacePaths } from "@multica/core/paths";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { useAssetLabels } from "./asset-controls";
import { deriveAssetReadiness, getAssetReadinessBadgeClass } from "./asset-readiness";

export type FlowColumnKey =
  | "unlinked"
  | "unstarted"
  | "in_progress"
  | "in_review"
  | "blocked"
  | "done"
  | "closed";

const MAIN_COLUMNS: FlowColumnKey[] = [
  "unlinked",
  "unstarted",
  "in_progress",
  "in_review",
  "blocked",
  "done",
];

const BUILT_IN_STATUS_KEYS = new Set([
  "backlog",
  "todo",
  "in_progress",
  "in_review",
  "blocked",
  "done",
  "cancelled",
]);

export function resolveFlowBucket(summary: AssetLinkedIssueSummary | null | undefined): FlowColumnKey {
  const primary = summary?.primaryIssue;
  if (!primary) return "unlinked";
  if (primary.status === "blocked") return "blocked";
  if (primary.status === "in_review") return "in_review";
  if (primary.status === "in_progress") return "in_progress";
  if (primary.status === "done" || primary.statusCategory === "done") return "done";
  if (primary.status === "cancelled" || primary.statusCategory === "closed") return "closed";
  if (primary.statusCategory === "started") return "in_progress";
  return "unstarted";
}

export function AssetFlowBoard({
  items,
  showClosedColumn = false,
  hasMore = false,
  onLoadMore,
  onStartCollaboration,
}: {
  items: AssetRecord[];
  showClosedColumn?: boolean;
  hasMore?: boolean;
  onLoadMore?: () => void;
  onStartCollaboration: (record: AssetRecord) => void;
}) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const paths = useWorkspacePaths();

  const buckets = useMemo(() => {
    const map: Record<FlowColumnKey, AssetRecord[]> = {
      unlinked: [],
      unstarted: [],
      in_progress: [],
      in_review: [],
      blocked: [],
      done: [],
      closed: [],
    };
    for (const item of items) {
      const key = resolveFlowBucket(item.linkedIssueSummary);
      map[key].push(item);
    }
    for (const key of Object.keys(map) as FlowColumnKey[]) {
      map[key].sort((a, b) => {
        const ta = a.linkedIssueSummary?.primaryIssue?.updatedAt || a.asset.updatedAt;
        const tb = b.linkedIssueSummary?.primaryIssue?.updatedAt || b.asset.updatedAt;
        return tb.localeCompare(ta);
      });
    }
    return map;
  }, [items]);

  const columnTitle = (key: FlowColumnKey) => {
    switch (key) {
      case "unlinked": return t(($) => $.flow_col_unlinked);
      case "unstarted": return t(($) => $.flow_col_unstarted);
      case "in_progress": return t(($) => $.flow_col_in_progress);
      case "in_review": return t(($) => $.flow_col_in_review);
      case "blocked": return t(($) => $.flow_col_blocked);
      case "done": return t(($) => $.flow_col_done);
      case "closed": return t(($) => $.flow_col_closed);
    }
  };

  const columns: FlowColumnKey[] = showClosedColumn ? [...MAIN_COLUMNS, "closed"] : MAIN_COLUMNS;
  const closedCount = buckets.closed.length;

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/30 px-3 py-2 text-caption text-muted-foreground">
        <div className="flex items-center gap-1.5">
          <Info className="size-3.5 shrink-0" />
          <span>{t(($) => $.flow_window_hint, { count: items.length })}</span>
        </div>
        <div className="flex items-center gap-2">
          {!showClosedColumn && closedCount > 0 && (
            <Badge variant="outline">
              {t(($) => $.flow_closed_collapsed, { count: closedCount })}
            </Badge>
          )}
          {hasMore && onLoadMore && (
            <Button size="sm" variant="outline" onClick={onLoadMore}>
              {t(($) => $.more)}
            </Button>
          )}
        </div>
      </div>

      <div className="flex gap-3 overflow-x-auto pb-2" data-testid="asset-flow-board">
        {columns.map((col) => {
          const colItems = buckets[col];
          return (
            <section
              key={col}
              data-flow-column={col}
              className="flex w-72 shrink-0 flex-col rounded-lg border bg-muted/20"
            >
              <header className="flex items-center justify-between border-b px-3 py-2">
                <h3 className="text-body font-medium">{columnTitle(col)}</h3>
                <Badge variant="secondary">{colItems.length}</Badge>
              </header>
              <div className="flex flex-1 flex-col gap-2 p-2">
                {colItems.length === 0 ? (
                  <p className="py-6 text-center text-caption text-muted-foreground">
                    {t(($) => $.flow_empty_column)}
                  </p>
                ) : (
                  colItems.map((record) => {
                    const { asset, version, linkedIssueSummary } = record;
                    const primary = linkedIssueSummary?.primaryIssue ?? null;
                    const readiness = deriveAssetReadiness(asset, version);
                    const isCustomStatus = primary ? !BUILT_IN_STATUS_KEYS.has(primary.status) : false;
                    return (
                      <article
                        key={asset.id}
                        className="flex flex-col gap-2 rounded-md border bg-background p-3 shadow-xs"
                      >
                        <div className="flex items-start justify-between gap-2">
                          <AppLink
                            href={paths.assetDetail(asset.id, version.id)}
                            className="min-w-0 flex-1 text-body font-medium hover:underline"
                          >
                            <span className="line-clamp-2 break-words">{displayText(asset.name)}</span>
                          </AppLink>
                          <span className="shrink-0 font-mono text-caption text-muted-foreground">
                            {displayText(version.label)}
                          </span>
                        </div>

                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge variant="outline">{label(asset.kind)}</Badge>
                          <Badge variant="outline" className={getAssetReadinessBadgeClass(readiness)}>
                            {label(`readiness_${readiness}`)}
                          </Badge>
                        </div>

                        {primary ? (
                          <div className="flex flex-wrap items-center gap-1.5 text-caption">
                            <AppLink
                              href={paths.issueDetail(primary.id)}
                              className="inline-flex items-center gap-1 rounded border bg-muted/50 px-1.5 py-0.5 font-mono text-foreground hover:bg-surface-hover"
                            >
                              {primary.statusColor && (
                                <span
                                  className="size-2 rounded-full"
                                  style={{ backgroundColor: primary.statusColor }}
                                />
                              )}
                              <span>{primary.identifier}</span>
                            </AppLink>
                            {isCustomStatus && primary.statusName && (
                              <Badge variant="outline" className="text-[11px]">
                                {primary.statusName}
                              </Badge>
                            )}
                            {linkedIssueSummary && linkedIssueSummary.totalLinkedIssues > 1 && (
                              <span className="text-muted-foreground">
                                +{linkedIssueSummary.totalLinkedIssues - 1}
                              </span>
                            )}
                          </div>
                        ) : (
                          <span className="text-caption text-muted-foreground">
                            {t(($) => $.flow_col_unlinked)}
                          </span>
                        )}

                        <div className="flex items-center justify-between gap-2 border-t pt-2 text-caption text-muted-foreground">
                          <span className="inline-flex min-w-0 items-center gap-1 truncate">
                            <User className="size-3 shrink-0" />
                            <span className="truncate">{primary?.assigneeName || "—"}</span>
                          </span>
                          {!asset.archivedAt && (
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-6 px-2 text-caption"
                              onClick={() => onStartCollaboration(record)}
                            >
                              <Plus className="mr-1 size-3" />
                              {t(($) => $.collab_short_action)}
                            </Button>
                          )}
                        </div>
                      </article>
                    );
                  })
                )}
              </div>
            </section>
          );
        })}
      </div>
    </div>
  );
}
