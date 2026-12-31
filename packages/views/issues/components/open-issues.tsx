"use client";

import { useMemo } from "react";
import { useWorkspaceId } from "@multica/core/hooks";
import { createIssueStatusListStore, useIssueStatuses } from "@multica/core/issue-statuses";
import { baselineFromQuery } from "@multica/core/issue-views/baseline";
import { BUILT_IN_STATUS_ORDER } from "@multica/core/issues/config";
import { useWorkspacePaths } from "@multica/core/paths";
import { useT } from "../../i18n";
import { PageHeader } from "../../layout/page-header";
import { AppLink } from "../../navigation";
import { IssueSurfaceWithStore } from "../surface/issue-surface";

// Scope the dashboard filter to this visit without changing saved views.
export function OpenIssues({ userId }: { userId?: string }) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const catalog = useIssueStatuses(useWorkspaceId());
  const { statuses, categoryOf } = catalog;
  const { store, baseline } = useMemo(() => {
    const keys = new Set([...BUILT_IN_STATUS_ORDER, ...statuses.map(s => s.key)]);
    const statusFilters = [...keys].filter(key => !["done", "closed"].includes(categoryOf(key)));
    return { store: createIssueStatusListStore(statusFilters), baseline: baselineFromQuery({ statusFilters }) };
  }, [statuses, categoryOf]);
  return <div className="flex min-h-0 flex-1 flex-col">
    <PageHeader>
      <AppLink href={p.workbench()}>{t($ => $.board.home)}</AppLink>
      <h1>{userId ? t($ => $.board.mine) : t($ => $.board.open)}</h1>
    </PageHeader>
    {catalog.isError ? <button onClick={catalog.retry}>{t($ => $.board.error)}</button> :
      !catalog.isPending && <IssueSurfaceWithStore store={store} baseline={baseline}
        scope={userId ? { type: "my", userId, relation: "assigned" } : { type: "workspace", actorKind: "all" }}
        modes={["list"]} renderHeader={() => null} batchToolbar="always" />}
  </div>;
}
