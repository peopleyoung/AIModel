"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Database, Kanban, List, Plus, SlidersHorizontal, User } from "lucide-react";
import { assetListOptions, type AssetFilters, type AssetRecord } from "@multica/core/assets";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueStatusListOptions } from "@multica/core/issue-statuses/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { CollectionPageHeader, CollectionPageState } from "../layout/collection-page";
import { AppLink, useNavigation } from "../navigation";
import { useLocale, useT } from "../i18n";
import { AssetCollabIssueDialog } from "./asset-collab-issue-dialog";
import { AssetField, AssetSelect, useAssetLabels } from "./asset-controls";
import { AssetFlowBoard } from "./asset-flow-board";
import { deriveAssetReadiness, getAssetReadinessBadgeClass } from "./asset-readiness";
import { AssetUnifiedImportDialog } from "./asset-unified-import-dialog";
import { DataProcessingJobsBanner } from "./data-processing-dialogs";

const LEGACY_FILTER_KEYS = [
  "search",
  "kind",
  "publication",
  "format",
  "framework",
  "taskType",
  "verification",
  "review",
  "projectId",
  "tag",
  "sort",
] as const;

const NEW_FILTER_KEYS = [
  "issueId",
  "issueStatus",
  "issueStatusCategory",
  "assigneeId",
  "hasLinkedIssue",
] as const;

const ALL_FILTER_KEYS = [...LEGACY_FILTER_KEYS, ...NEW_FILTER_KEYS] as const;

const ADVANCED_FILTER_KEYS = [
  "publication",
  "verification",
  "review",
  "format",
  "framework",
  "taskType",
  "projectId",
  "tag",
] as const;

const BUILT_IN_STATUS_OPTIONS = [
  "backlog",
  "todo",
  "in_progress",
  "in_review",
  "blocked",
  "done",
  "cancelled",
] as const;

export function AssetsPage() {
  const { t } = useT("assets");
  const locale = useLocale();
  const label = useAssetLabels();
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const nav = useNavigation();
  const userId = useAuthStore((s) => s.user?.id);

  const projects = useQuery(projectListOptions(wsId));
  const members = useQuery(memberListOptions(wsId));
  const agents = useQuery(agentListOptions(wsId));
  const statuses = useQuery(issueStatusListOptions(wsId));

  const role = members.data?.find((m) => m.user_id === userId)?.role;
  const admin = role === "owner" || role === "admin";

  const view = nav.searchParams.get("view") === "flow" ? "flow" : "table";
  const cursor = nav.searchParams.get("cursor") ?? "";
  const limit = view === "flow" ? 60 : 20;

  const urlFilters: AssetFilters = {};
  for (const key of ALL_FILTER_KEYS) {
    const value = nav.searchParams.get(key);
    if (value) urlFilters[key] = value;
  }

  // UI default publication strategy is "all" (shows drafts + published) unless user explicitly chose one.
  const apiFilters: AssetFilters = {
    ...urlFilters,
    publication: urlFilters.publication ?? "all",
  };

  const result = useQuery(assetListOptions(wsId, apiFilters, cursor, limit));
  const [collabTarget, setCollabTarget] = useState<AssetRecord | null>(null);

  const hasLegacyAdvancedParam = ADVANCED_FILTER_KEYS.some((k) => Boolean(urlFilters[k]));
  const [showMoreFilters, setShowMoreFilters] = useState(hasLegacyAdvancedParam);
  const [searchDraft, setSearchDraft] = useState(urlFilters.search ?? "");
  const [formatDraft, setFormatDraft] = useState(urlFilters.format ?? "");
  const [frameworkDraft, setFrameworkDraft] = useState(urlFilters.framework ?? "");
  const [taskTypeDraft, setTaskTypeDraft] = useState(urlFilters.taskType ?? "");
  const [tagDraft, setTagDraft] = useState(urlFilters.tag ?? "");

  useEffect(() => {
    setSearchDraft(urlFilters.search ?? "");
    setFormatDraft(urlFilters.format ?? "");
    setFrameworkDraft(urlFilters.framework ?? "");
    setTaskTypeDraft(urlFilters.taskType ?? "");
    setTagDraft(urlFilters.tag ?? "");
  }, [urlFilters.search, urlFilters.format, urlFilters.framework, urlFilters.taskType, urlFilters.tag]);

  const advancedCount = ADVANCED_FILTER_KEYS.filter((k) => Boolean(urlFilters[k])).length;

  const navigate = (nextFilters: AssetFilters, nextView: "table" | "flow" = view, nextCursor = "") => {
    const params = new URLSearchParams();
    if (nextView === "flow") params.set("view", "flow");
    for (const [key, value] of Object.entries(nextFilters)) {
      if (value) params.set(key, value);
    }
    if (nextCursor) params.set("cursor", nextCursor);
    nav.push(`${paths.assets()}${params.size ? `?${params}` : ""}`);
  };

  const updateFilter = (patch: Partial<AssetFilters>) => {
    const merged: AssetFilters = { ...urlFilters, ...patch };
    for (const [k, v] of Object.entries(merged)) {
      if (!v) delete merged[k as keyof AssetFilters];
    }
    // Always clear cursor when filters change.
    navigate(merged, view, "");
  };

  const issueStatusOptions = useMemo(() => {
    const activeCatalog = (statuses.data ?? []).filter((s) => !s.archived_at);
    const seen = new Set<string>();
    const opts: { value: string; label: string }[] = [
      { value: "", label: t(($) => $.all) },
      { value: "none", label: t(($) => $.flow_col_unlinked) },
    ];
    if (activeCatalog.length > 0) {
      for (const s of activeCatalog) {
        if (seen.has(s.key)) continue;
        seen.add(s.key);
        opts.push({ value: s.key, label: s.name || s.key });
      }
    } else {
      for (const key of BUILT_IN_STATUS_OPTIONS) {
        opts.push({ value: key, label: key });
      }
    }
    return opts;
  }, [statuses.data, t]);

  const assigneeOptions = useMemo(() => {
    const opts: { value: string; label: string }[] = [{ value: "", label: t(($) => $.all) }];
    for (const a of (agents.data ?? []).filter((x) => !x.archived_at)) {
      opts.push({ value: a.id, label: a.name });
    }
    for (const m of members.data ?? []) {
      opts.push({ value: m.user_id, label: m.name || m.user_id });
    }
    return opts;
  }, [agents.data, members.data, t]);

  const showClosedColumn =
    urlFilters.issueStatus === "cancelled" || urlFilters.issueStatusCategory === "closed";

  const kindTabs = [
    { value: "", label: t(($) => $.all) },
    { value: "dataset", label: t(($) => $.dataset) },
    { value: "model", label: t(($) => $.model) },
  ] as const;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <CollectionPageHeader
        icon={Database}
        title={t(($) => $.title)}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <div
              role="group"
              aria-label={t(($) => $.view_switcher_label)}
              className="inline-flex rounded-md border bg-muted/40 p-0.5"
            >
              <Button
                size="sm"
                variant={view === "table" ? "default" : "ghost"}
                onClick={() => navigate(urlFilters, "table", "")}
                aria-pressed={view === "table"}
              >
                <List className="mr-1.5 size-3.5" />
                {t(($) => $.view_table)}
              </Button>
              <Button
                size="sm"
                variant={view === "flow" ? "default" : "ghost"}
                onClick={() => navigate(urlFilters, "flow", "")}
                aria-pressed={view === "flow"}
              >
                <Kanban className="mr-1.5 size-3.5" />
                {t(($) => $.view_flow)}
              </Button>
            </div>
            <AssetUnifiedImportDialog admin={admin} />
          </div>
        }
      />

      <div className="flex-1 space-y-4 overflow-auto p-4 md:p-6">
        <DataProcessingJobsBanner />

        <div role="tablist" aria-label={t(($) => $.kind)} className="flex flex-wrap items-center gap-1.5 border-b pb-2">
          {kindTabs.map((tab) => {
            const active = (urlFilters.kind ?? "") === tab.value;
            return (
              <button
                key={tab.value || "all"}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => updateFilter({ kind: tab.value })}
                className={`rounded-md px-3 py-1.5 text-body transition-colors ${
                  active
                    ? "bg-accent font-medium text-foreground"
                    : "text-muted-foreground hover:bg-surface-hover hover:text-foreground"
                }`}
              >
                {tab.label}
              </button>
            );
          })}
        </div>

        <div className="space-y-3">
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <AssetField label={t(($) => $.search)}>
              {(id) => (
                <Input
                  id={id}
                  value={searchDraft}
                  placeholder={t(($) => $.search_placeholder)}
                  onChange={(e) => {
                    setSearchDraft(e.target.value);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") {
                      e.preventDefault();
                      updateFilter({ search: searchDraft.trim() });
                    }
                  }}
                  onBlur={() => {
                    if ((urlFilters.search ?? "") !== searchDraft.trim()) {
                      updateFilter({ search: searchDraft.trim() });
                    }
                  }}
                />
              )}
            </AssetField>

            <AssetSelect
              label={t(($) => $.issue_status_filter)}
              value={urlFilters.issueStatus ?? ""}
              onChange={(v) => updateFilter({ issueStatus: v })}
              options={issueStatusOptions}
            />

            <AssetSelect
              label={t(($) => $.assignee_filter)}
              value={urlFilters.assigneeId ?? ""}
              onChange={(v) => updateFilter({ assigneeId: v })}
              options={assigneeOptions}
            />

            <AssetSelect
              label={t(($) => $.sort)}
              value={urlFilters.sort ?? "updated_desc"}
              onChange={(v) => updateFilter({ sort: v })}
              options={[
                { value: "updated_desc", label: label("updated_desc") },
                { value: "name_asc", label: label("name_asc") },
              ]}
            />
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              aria-expanded={showMoreFilters}
              onClick={() => setShowMoreFilters((v) => !v)}
            >
              <SlidersHorizontal className="mr-1.5 size-3.5" />
              {t(($) => $.more_filters)}
              {advancedCount > 0 && (
                <Badge variant="secondary" className="ml-1.5">
                  {advancedCount}
                </Badge>
              )}
            </Button>

            {Object.keys(urlFilters).length > 0 && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={() => {
                  setSearchDraft("");
                  setFormatDraft("");
                  setFrameworkDraft("");
                  setTaskTypeDraft("");
                  setTagDraft("");
                  navigate({}, view, "");
                }}
              >
                {t(($) => $.reset)}
              </Button>
            )}
          </div>

          {showMoreFilters && (
            <div
              data-testid="asset-more-filters"
              className="grid gap-3 rounded-lg border bg-muted/20 p-3 sm:grid-cols-2 lg:grid-cols-4"
            >
              <AssetSelect
                label={t(($) => $.publication)}
                value={urlFilters.publication ?? "all"}
                onChange={(v) => updateFilter({ publication: v })}
                options={["all", "published", "draft", "archived"].map((v) => ({
                  value: v,
                  label: label(v),
                }))}
              />
              <AssetSelect
                label={t(($) => $.verification)}
                value={urlFilters.verification ?? ""}
                onChange={(v) => updateFilter({ verification: v })}
                options={["", "pending", "verified", "failed"].map((v) => ({
                  value: v,
                  label: v ? label(v) : t(($) => $.all),
                }))}
              />
              <AssetSelect
                label={t(($) => $.review)}
                value={urlFilters.review ?? ""}
                onChange={(v) => updateFilter({ review: v })}
                options={["", "unknown", "pending", "approved", "rejected"].map((v) => ({
                  value: v,
                  label: v ? label(v, "review") : t(($) => $.all),
                }))}
              />
              <AssetSelect
                label={t(($) => $.project)}
                value={urlFilters.projectId ?? ""}
                onChange={(v) => updateFilter({ projectId: v })}
                options={[
                  { value: "", label: t(($) => $.all) },
                  ...(projects.data ?? []).map((p) => ({ value: p.id, label: p.title })),
                ]}
              />
              <AssetField label={t(($) => $.format)}>
                {(id) => (
                  <Input
                    id={id}
                    value={formatDraft}
                    onChange={(e) => setFormatDraft(e.target.value)}
                    onBlur={() => {
                      const next = formatDraft.trim();
                      if ((urlFilters.format ?? "") !== next) updateFilter({ format: next });
                    }}
                  />
                )}
              </AssetField>
              <AssetField label={t(($) => $.framework)}>
                {(id) => (
                  <Input
                    id={id}
                    value={frameworkDraft}
                    onChange={(e) => setFrameworkDraft(e.target.value)}
                    onBlur={() => {
                      const next = frameworkDraft.trim();
                      if ((urlFilters.framework ?? "") !== next) updateFilter({ framework: next });
                    }}
                  />
                )}
              </AssetField>
              <AssetField label={t(($) => $.task_type)}>
                {(id) => (
                  <Input
                    id={id}
                    value={taskTypeDraft}
                    onChange={(e) => setTaskTypeDraft(e.target.value)}
                    onBlur={() => {
                      const next = taskTypeDraft.trim();
                      if ((urlFilters.taskType ?? "") !== next) updateFilter({ taskType: next });
                    }}
                  />
                )}
              </AssetField>
              <AssetField label={t(($) => $.tag)}>
                {(id) => (
                  <Input
                    id={id}
                    value={tagDraft}
                    onChange={(e) => setTagDraft(e.target.value)}
                    onBlur={() => {
                      const next = tagDraft.trim();
                      if ((urlFilters.tag ?? "") !== next) updateFilter({ tag: next });
                    }}
                  />
                )}
              </AssetField>
            </div>
          )}
        </div>

        {result.isPending ? (
          <p role="status" className="py-8 text-body text-muted-foreground">
            {t(($) => $.loading)}
          </p>
        ) : result.isError ? (
          <CollectionPageState
            icon={Database}
            title={t(($) => $.error)}
            role="alert"
            tone="destructive"
            actions={
              <Button variant="outline" onClick={() => result.refetch()}>
                {t(($) => $.retry)}
              </Button>
            }
          />
        ) : result.data.items.length === 0 ? (
          <CollectionPageState icon={Database} title={t(($) => $.empty)} />
        ) : view === "flow" ? (
          <AssetFlowBoard
            items={result.data.items}
            showClosedColumn={showClosedColumn}
            hasMore={Boolean(result.data.nextCursor)}
            onLoadMore={() => navigate(urlFilters, "flow", result.data.nextCursor)}
            onStartCollaboration={(record) => setCollabTarget(record)}
          />
        ) : (
          <>
            <div className="overflow-x-auto rounded-lg border">
              <table className="w-full border-collapse text-left text-body">
                <thead className="border-b bg-muted/40 text-caption text-muted-foreground">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">{t(($) => $.col_asset)}</th>
                    <th className="px-4 py-2.5 font-medium">{t(($) => $.col_issue)}</th>
                    <th className="hidden px-4 py-2.5 font-medium md:table-cell">{t(($) => $.col_assignee)}</th>
                    <th className="px-4 py-2.5 font-medium">{t(($) => $.col_readiness)}</th>
                    <th className="hidden px-4 py-2.5 font-medium lg:table-cell">{t(($) => $.updated_at)}</th>
                    <th className="px-4 py-2.5 text-right font-medium">{t(($) => $.col_actions)}</th>
                  </tr>
                </thead>
                <tbody className="divide-y">
                  {result.data.items.map((record) => {
                    const { asset, version, linkedIssueSummary } = record;
                    const primary = linkedIssueSummary?.primaryIssue ?? null;
                    const readiness = deriveAssetReadiness(asset, version);
                    return (
                      <tr key={asset.id} className="hover:bg-surface-hover/50">
                        <td className="px-4 py-3">
                          <div className="flex flex-col gap-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <AppLink
                                href={paths.assetDetail(asset.id, version.id)}
                                className="font-medium text-foreground hover:underline"
                              >
                                {asset.name}
                              </AppLink>
                              <span className="font-mono text-caption text-muted-foreground">
                                {version.label}
                              </span>
                              <Badge variant="outline">{label(asset.kind)}</Badge>
                            </div>
                            <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-caption text-muted-foreground">
                              {version.metadata.format && <span>{version.metadata.format}</span>}
                              {version.metadata.framework && <span>{version.metadata.framework}</span>}
                              {asset.kind === "dataset" && version.metadata.sampleCount !== null && (
                                <span>
                                  {t(($) => $.sample_count)}: {version.metadata.sampleCount.toLocaleString(locale)}
                                </span>
                              )}
                            </div>
                          </div>
                        </td>
                        <td className="px-4 py-3">
                          {primary ? (
                            <div className="flex flex-wrap items-center gap-1.5 text-caption">
                              <AppLink
                                href={paths.issueDetail(primary.id)}
                                className="inline-flex items-center gap-1 rounded border bg-muted/40 px-1.5 py-0.5 font-mono text-foreground hover:bg-surface-hover"
                              >
                                {primary.statusColor && (
                                  <span
                                    className="size-2 rounded-full"
                                    style={{ backgroundColor: primary.statusColor }}
                                  />
                                )}
                                <span>{primary.identifier}</span>
                              </AppLink>
                              <Badge variant="secondary">{primary.statusName || primary.status}</Badge>
                              {linkedIssueSummary && linkedIssueSummary.totalLinkedIssues > 1 && (
                                <span className="text-muted-foreground">
                                  +{linkedIssueSummary.totalLinkedIssues - 1}
                                </span>
                              )}
                            </div>
                          ) : (
                            <Badge variant="outline" className="text-muted-foreground">
                              {t(($) => $.flow_col_unlinked)}
                            </Badge>
                          )}
                        </td>
                        <td className="hidden px-4 py-3 text-caption text-muted-foreground md:table-cell">
                          {primary?.assigneeName ? (
                            <span className="inline-flex items-center gap-1">
                              <User className="size-3.5" />
                              <span>{primary.assigneeName}</span>
                            </span>
                          ) : (
                            "—"
                          )}
                        </td>
                        <td className="px-4 py-3">
                          <Badge
                            variant="outline"
                            className={getAssetReadinessBadgeClass(readiness)}
                            title={`${t(($) => $.publication)}: ${label(version.publicationStatus)} · ${t(($) => $.verification)}: ${label(version.verificationStatus)} · ${t(($) => $.review)}: ${label(version.reviewStatus, "review")}`}
                          >
                            {label(`readiness_${readiness}`)}
                          </Badge>
                        </td>
                        <td className="hidden px-4 py-3 text-caption text-muted-foreground lg:table-cell">
                          <time dateTime={asset.updatedAt}>
                            {new Date(asset.updatedAt).toLocaleString(locale)}
                          </time>
                        </td>
                        <td className="px-4 py-3 text-right">
                          {!asset.archivedAt && (
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() => setCollabTarget(record)}
                            >
                              <Plus className="mr-1 size-3.5" />
                              {t(($) => $.collab_short_action)}
                            </Button>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>

            <div className="flex gap-2">
              {cursor && (
                <Button variant="outline" onClick={() => navigate(urlFilters, view, "")}>
                  {t(($) => $.previous)}
                </Button>
              )}
              {result.data.nextCursor && (
                <Button
                  variant="outline"
                  onClick={() => navigate(urlFilters, view, result.data.nextCursor)}
                >
                  {t(($) => $.next)}
                </Button>
              )}
            </div>
          </>
        )}
      </div>

      {collabTarget && (
        <AssetCollabIssueDialog
          asset={collabTarget.asset}
          version={collabTarget.version}
          open={Boolean(collabTarget)}
          onOpenChange={(open) => {
            if (!open) setCollabTarget(null);
          }}
          hideTrigger
        />
      )}
    </div>
  );
}
