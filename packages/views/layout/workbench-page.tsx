"use client";

import { displayText } from "../common/display-text";
import { useQuery } from "@tanstack/react-query";
import { LayoutDashboard } from "lucide-react";
import { annotationTasksOptions } from "@multica/core/annotations";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { openCreateIssueWithPreference } from "@multica/core/issues/stores/create-mode-store";
import { useWorkspacePaths } from "@multica/core/paths";
import { workbenchSummaryOptions } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { useUnreadChatCount } from "./app-sidebar";
import { CollectionPageHeader } from "./collection-page";

export function WorkbenchPage() {
  const wsId = useWorkspaceId();
  const userId = useAuthStore(s => s.user?.id);
  const p = useWorkspacePaths();
  const { t } = useT("layout");
  const summary = useQuery(workbenchSummaryOptions(wsId, userId ?? ""));
  const unread = useUnreadChatCount(wsId);
  const active = useQuery(annotationTasksOptions(wsId, { status: "in_progress" }));
  const counts = summary.data;
  const groups = [
    [
      { label: t($ => $.board.mine), value: counts?.my_open_issues, href: p.myIssues() + "?open=1" },
      { label: t($ => $.board.open), value: counts?.open_issues, href: p.issues() + "?open=1" },
    ],
    [{ label: t($ => $.board.annotations), value: counts?.annotation_active_tasks, href: p.annotations() + "?status=in_progress" }],
    [
      { label: t($ => $.board.training), value: counts?.training_active_jobs, href: p.training() + "?status=active" },
      { label: t($ => $.board.proposals), value: counts?.training_proposed_jobs, href: p.training() + "?status=proposed" },
    ],
    [
      { label: t($ => $.board.inbox), value: counts?.unread_inbox, href: p.inbox() + "?unread=1" },
      { label: t($ => $.board.chat), value: unread, href: p.chat() },
    ],
  ];
  return <div className="flex min-h-0 min-w-0 flex-1 flex-col">
    <CollectionPageHeader icon={LayoutDashboard} title={t($ => $.nav.workbench)} />
    <div className="space-y-6 overflow-y-auto p-4 md:p-6">
      {summary.isError && <Button variant="outline" onClick={() => summary.refetch()}>{t($ => $.board.error)}</Button>}
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
        {groups.map(group => <section key={group[0]?.href} className="flex flex-col rounded-xl border p-3">
          {group.map(({ label, value, href }, i) => <AppLink key={href} href={href}
            className={i ? "flex items-center justify-between rounded-md p-2 text-caption text-muted-foreground hover:bg-accent" :
              "flex flex-1 flex-col gap-2 rounded-md p-2 text-body hover:bg-accent"}>
            {label}<strong className={i ? "tabular-nums" : "text-heading tabular-nums"}>{value ?? "—"}</strong>
          </AppLink>)}
        </section>)}
      </div>
      <div className="flex flex-wrap gap-2">
        <Button onClick={() => openCreateIssueWithPreference()}>{t($ => $.sidebar.new_issue)}</Button>
        {[{ href: p.chat(), label: t($ => $.board.talk) }, { href: p.assets(), label: t($ => $.nav.assets) },
          { href: p.annotations(), label: t($ => $.nav.annotations) }, { href: p.training(), label: t($ => $.nav.training) }].map(({ href, label }) =>
          <AppLink key={href} href={href} className="rounded-md border px-3 py-2 text-label hover:bg-accent">{label}</AppLink>)}
      </div>
      <section>
        <h2 className="mb-2 font-semibold">{t($ => $.board.now)}</h2>
        {active.data?.slice(0, 6).map(task => <AppLink key={task.id} href={p.annotationDetail(task.id)}
          className="flex items-center justify-between gap-3 rounded-lg border-b p-3 text-body hover:bg-accent">
          <span className="truncate">{displayText(task.title)}</span>
          <span className="text-muted-foreground tabular-nums">{task.completed_items}/{task.total_items}</span>
        </AppLink>)}
        {active.data?.length === 0 && <span>—</span>}
      </section>
    </div>
  </div>;
}
