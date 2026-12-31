"use client";

import { useId, type ReactNode } from "react";
import { ApiError } from "@multica/core/api";
import type { AssetVersion } from "@multica/core/assets";
import { Badge } from "@multica/ui/components/ui/badge";
import { Select, SelectTrigger, SelectValue, SelectContent, SelectItem } from "@multica/ui/components/ui/select";
import { useT } from "../i18n";

export function AssetField({ label, children }: { label: string; children: (id: string) => ReactNode }) {
  const id = useId();
  return <div className="flex min-w-0 flex-col gap-1.5"><label htmlFor={id} className="text-caption font-medium">{label}</label>{children(id)}</div>;
}
export function AssetSelect({ label, value, onChange, options }: {
  label: string; value: string; onChange: (value: string) => void; options: { value: string; label: string }[];
}) {
  return <AssetField label={label}>{(id) => <Select items={options} value={value} onValueChange={(v) => onChange(v ?? "")}>
    <SelectTrigger id={id} className="w-full"><SelectValue /></SelectTrigger>
    <SelectContent>{options.map((o) => <SelectItem key={o.value} value={o.value}>{o.label}</SelectItem>)}</SelectContent>
  </Select>}</AssetField>;
}
export function useAssetLabels() {
  const { t } = useT("assets");
  const labels: Record<string, string> = {
    unknown: t($ => $.unknown), dataset: t($ => $.dataset), model: t($ => $.model), draft: t($ => $.draft),
    published: t($ => $.published), archived: t($ => $.archived), pending: t($ => $.pending), verified: t($ => $.verified),
    failed: t($ => $.failed), approved: t($ => $.approved), rejected: t($ => $.rejected), available: t($ => $.available),
    unavailable: t($ => $.unavailable), external: t($ => $.external), issue: t($ => $.issue), preannotation: t($ => $.preannotation),
    project_resource: t($ => $.project_resource), derived_from: t($ => $.derived_from), fine_tuned_from: t($ => $.fine_tuned_from),
    converted_from: t($ => $.converted_from), evaluated_on: t($ => $.evaluated_on), updated_desc: t($ => $.updated_desc), name_asc: t($ => $.name_asc), all: t($ => $.all),
    readiness_archived: t($ => $.readiness_archived),
    readiness_verification_failed: t($ => $.readiness_verification_failed),
    readiness_review_rejected: t($ => $.readiness_review_rejected),
    readiness_draft: t($ => $.readiness_draft),
    readiness_approved: t($ => $.readiness_approved),
    readiness_published: t($ => $.readiness_published),
    import: t($ => $.activity_import),
    data_processing: t($ => $.activity_data_processing),
    annotation: t($ => $.activity_annotation),
    training: t($ => $.activity_training),
    evaluation: t($ => $.activity_evaluation),
    conversion: t($ => $.activity_conversion),
    audit: t($ => $.activity_audit),
    succeeded: t($ => $.status_succeeded),
    running: t($ => $.status_running),
    queued: t($ => $.status_queued),
    confirmed: t($ => $.status_confirmed),
    collaboration_issue_created: t($ => $.status_collaboration_issue_created),
  };
  return (value: string, dimension?: "review") => dimension === "review" && value === "pending" ? t($ => $.review_pending) : labels[value] ?? t($ => $.unknown);
}
export function AssetStatuses({ version, archived = false }: { version: AssetVersion; archived?: boolean }) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  return <div className="flex flex-wrap gap-2 text-caption">
    <Badge variant="outline">{t($ => $.publication)}: {label(archived ? "archived" : version.publicationStatus)}</Badge>
    <Badge variant="outline">{t($ => $.verification)}: {label(version.verificationStatus)}</Badge>
    <Badge variant="outline">{t($ => $.review)}: {label(version.reviewStatus, "review")}</Badge>
    <Badge variant="secondary">{version.filesManaged ? t($ => $.managed) : t($ => $.unmanaged)}</Badge>
  </div>;
}
export function useAssetError() {
  const { t } = useT("assets");
  return (error: unknown) => error instanceof ApiError && error.status === 409 ? t($ => $.conflict) : t($ => $.error);
}
