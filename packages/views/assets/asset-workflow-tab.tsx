"use client";

import { displayText } from "../common/display-text";
import { useState } from "react";
import { ArrowUpRight, Plus } from "lucide-react";
import type { AssetWorkflowResponse } from "@multica/core/assets";
import { useWorkspacePaths } from "@multica/core/paths";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { useLocale, useT } from "../i18n";
import { AppLink } from "../navigation";
import { useAssetLabels } from "./asset-controls";

type WorkflowFilter = "all" | "issues" | "activities";

export function AssetWorkflowTab({
  workflow,
  isPending,
  isError,
  onRetry,
  archived = false,
  onStartCollaboration,
}: {
  workflow: AssetWorkflowResponse | null | undefined;
  isPending: boolean;
  isError: boolean;
  onRetry: () => void;
  archived?: boolean;
  onStartCollaboration: () => void;
}) {
  const { t } = useT("assets");
  const locale = useLocale();
  const label = useAssetLabels();
  const paths = useWorkspacePaths();
  const [filter, setFilter] = useState<WorkflowFilter>("all");

  if (isPending) {
    return <p role="status" className="py-6 text-body text-muted-foreground">{t(($) => $.loading)}</p>;
  }
  if (isError) {
    return (
      <div role="alert" className="flex items-center gap-3 rounded-lg border p-4 text-body">
        <span>{t(($) => $.error)}</span>
        <Button size="sm" variant="outline" onClick={onRetry}>{t(($) => $.retry)}</Button>
      </div>
    );
  }

  const linkedIssues = workflow?.linkedIssues ?? [];
  const activities = workflow?.activities ?? [];
  const showIssues = filter === "all" || filter === "issues";
  const showActivities = filter === "all" || filter === "activities";

  return (
    <div className="space-y-5" data-testid="asset-workflow-tab">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          {(["all", "issues", "activities"] as const).map((key) => {
            const active = filter === key;
            const text =
              key === "all"
                ? t(($) => $.all)
                : key === "issues"
                  ? t(($) => $.workflow_filter_issues)
                  : t(($) => $.workflow_filter_activities);
            return (
              <Button
                key={key}
                size="sm"
                variant={active ? "default" : "outline"}
                onClick={() => setFilter(key)}
              >
                {text}
              </Button>
            );
          })}
        </div>
        {!archived && (
          <Button size="sm" variant="outline" onClick={onStartCollaboration}>
            <Plus className="mr-1.5 size-3.5" />
            {t(($) => $.collab_action)}
          </Button>
        )}
      </div>

      {showIssues && (
        <section className="space-y-2.5">
          <h3 className="text-body font-medium">
            {t(($) => $.workflow_linked_issues)} ({linkedIssues.length})
          </h3>
          {linkedIssues.length === 0 ? (
            <p className="rounded-lg border p-4 text-caption text-muted-foreground">
              {t(($) => $.workflow_no_issues)}
            </p>
          ) : (
            <ul className="divide-y rounded-lg border">
              {linkedIssues.map((issue) => (
                <li key={issue.id} className="flex flex-wrap items-center justify-between gap-3 p-3.5">
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <AppLink
                        href={paths.issueDetail(issue.id)}
                        className="font-mono text-caption font-medium text-primary hover:underline"
                      >
                        {displayText(issue.identifier || issue.id)}
                      </AppLink>
                      <Badge variant="outline">
                        {issue.statusName || issue.status}
                      </Badge>
                      <Badge variant="secondary">
                        {issue.relationRole === "output"
                          ? t(($) => $.workflow_role_output)
                          : t(($) => $.workflow_role_input)}
                      </Badge>
                      {issue.parentIdentifier && (
                        <span className="text-caption text-muted-foreground">
                          {issue.parentIdentifier}
                          {issue.stage
                            ? ` · ${t(($) => $.workflow_stage_badge, { stage: issue.stage })}`
                            : ""}
                        </span>
                      )}
                    </div>
                    <p className="truncate text-body font-medium">{issue.title}</p>
                    <div className="flex flex-wrap items-center gap-3 text-caption text-muted-foreground">
                      {issue.assigneeName && <span>{issue.assigneeName}</span>}
                      {issue.updatedAt && (
                        <time dateTime={issue.updatedAt}>
                          {new Date(issue.updatedAt).toLocaleString(locale)}
                        </time>
                      )}
                    </div>
                  </div>
                  <AppLink
                    href={paths.issueDetail(issue.id)}
                    className="inline-flex shrink-0 items-center gap-1 text-caption text-primary hover:underline"
                  >
                    <span>{t(($) => $.workflow_open_issue)}</span>
                    <ArrowUpRight className="size-3.5" />
                  </AppLink>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}

      {showActivities && (
        <section className="space-y-2.5">
          <h3 className="text-body font-medium">
            {t(($) => $.workflow_activities)} ({activities.length})
          </h3>
          {activities.length === 0 ? (
            <p className="rounded-lg border p-4 text-caption text-muted-foreground">
              {t(($) => $.workflow_no_activities)}
            </p>
          ) : (
            <ul className="divide-y rounded-lg border">
              {activities.map((act) => (
                <li key={act.id} className="space-y-1 p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge variant="outline">{label(act.kind)}</Badge>
                      <Badge variant="secondary">{label(act.status)}</Badge>
                      <span className="text-body font-medium">{act.title}</span>
                    </div>
                    {act.issueId && act.issueIdentifier && (
                      <AppLink
                        href={paths.issueDetail(act.issueId)}
                        className="font-mono text-caption text-primary hover:underline"
                      >
                        {act.issueIdentifier}
                      </AppLink>
                    )}
                  </div>
                  {act.summary && (
                    <p className="text-caption text-muted-foreground">{act.summary}</p>
                  )}
                  <div className="flex flex-wrap items-center gap-3 text-caption text-muted-foreground">
                    {act.actorName && <span>{act.actorName}</span>}
                    {act.occurredAt && (
                      <time dateTime={act.occurredAt}>
                        {new Date(act.occurredAt).toLocaleString(locale)}
                      </time>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}
    </div>
  );
}
