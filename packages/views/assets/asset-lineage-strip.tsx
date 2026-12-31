"use client";

import { displayText } from "../common/display-text";

import { ArrowRight, GitBranch, Plus } from "lucide-react";
import type { AssetLineageGraph, AssetLineageNode } from "@multica/core/assets";
import { useWorkspacePaths } from "@multica/core/paths";
import { Badge } from "@multica/ui/components/ui/badge";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { useAssetLabels } from "./asset-controls";

export function AssetLineageStrip({
  lineage,
  isPublishedModel = false,
  archived = false,
  onStartDownstream,
}: {
  lineage: AssetLineageGraph | null | undefined;
  isPublishedModel?: boolean;
  archived?: boolean;
  onStartDownstream?: () => void;
}) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const paths = useWorkspacePaths();

  if (!lineage || lineage.nodes.length === 0) return null;

  const sortedNodes = [...lineage.nodes].sort((a, b) => a.depth - b.depth);
  const edgeByTarget = new Map<string, (typeof lineage.edges)[number]>();
  for (const edge of lineage.edges) {
    edgeByTarget.set(edge.targetVersionId, edge);
  }
  const hasDownstream = sortedNodes.some((n) => n.depth > 0);

  return (
    <section
      aria-label={t(($) => $.lineage_strip_title)}
      className="rounded-lg border bg-muted/20 p-3"
      data-testid="asset-lineage-strip"
    >
      <div className="mb-2 flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-caption font-medium text-muted-foreground">
          <GitBranch className="size-3.5" />
          <span>{t(($) => $.lineage_strip_title)}</span>
        </div>
      </div>

      <div className="flex items-center gap-2 overflow-x-auto pb-1">
        {lineage.truncatedUpstream && (
          <Badge variant="outline" className="shrink-0 border-dashed text-muted-foreground">
            {t(($) => $.lineage_truncated_upstream)}
          </Badge>
        )}

        {sortedNodes.map((node, index) => {
          const incomingEdge = index > 0 ? edgeByTarget.get(node.versionId) : undefined;
          return (
            <div key={node.versionId} className="flex shrink-0 items-center gap-2">
              {index > 0 && (
                <div className="flex flex-col items-center gap-0.5 px-1">
                  {incomingEdge?.issueId && incomingEdge.issueIdentifier && (
                    <AppLink
                      href={paths.issueDetail(incomingEdge.issueId)}
                      className="rounded border bg-background px-1.5 py-0.5 font-mono text-[11px] hover:bg-surface-hover"
                    >
                      {incomingEdge.issueIdentifier}
                    </AppLink>
                  )}
                  <ArrowRight className="size-4 text-muted-foreground" />
                  {incomingEdge && (
                    <span className="text-[11px] text-muted-foreground">
                      {label(incomingEdge.actionKind !== "unknown" ? incomingEdge.actionKind : incomingEdge.relationKind)}
                    </span>
                  )}
                </div>
              )}
              <LineageNodeCard node={node} />
            </div>
          );
        })}

        {lineage.truncatedDownstream && (
          <Badge variant="outline" className="shrink-0 border-dashed text-muted-foreground">
            {t(($) => $.lineage_truncated_downstream)}
          </Badge>
        )}

        {isPublishedModel && !hasDownstream && !archived && onStartDownstream && (
          <div className="flex shrink-0 items-center gap-2">
            <ArrowRight className="size-4 text-muted-foreground" />
            <button
              type="button"
              onClick={onStartDownstream}
              className="flex items-center gap-1.5 rounded-md border border-dashed px-3 py-2 text-caption text-muted-foreground transition-colors hover:border-primary hover:text-foreground"
            >
              <Plus className="size-3.5" />
              <span>{t(($) => $.lineage_downstream_cta)}</span>
            </button>
          </div>
        )}
      </div>
    </section>
  );
}

function LineageNodeCard({ node }: { node: AssetLineageNode }) {
  const label = useAssetLabels();
  const paths = useWorkspacePaths();
  const isPlanned = node.nodeKind === "planned_asset";

  const content = (
    <div
      className={`flex min-w-40 max-w-56 flex-col gap-1 rounded-md border px-3 py-2 text-caption transition-colors ${
        node.isCurrent
          ? "border-primary bg-primary/5 ring-1 ring-primary/30"
          : isPlanned
            ? "border-dashed bg-muted/30"
            : "bg-background hover:bg-surface-hover"
      }`}
    >
      <div className="flex items-center justify-between gap-2">
        <Badge variant="outline" className="text-[11px]">
          {label(node.kind)}
        </Badge>
        <span className="font-mono text-[11px] text-muted-foreground">{displayText(node.versionLabel)}</span>
      </div>
      <div className="truncate font-medium text-foreground">{displayText(node.assetName) || "—"}</div>
    </div>
  );

  if (node.isCurrent || !node.assetId || isPlanned) {
    return content;
  }
  return <AppLink href={paths.assetDetail(node.assetId, node.versionId)}>{content}</AppLink>;
}
