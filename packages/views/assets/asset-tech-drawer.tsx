"use client";

import type { AssetDetail, AssetEvaluationSummary, AssetVersion } from "@multica/core/assets";
import { useWorkspacePaths } from "@multica/core/paths";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@multica/ui/components/ui/sheet";
import { useLocale, useT } from "../i18n";
import { AppLink } from "../navigation";
import { AssetStatuses, useAssetLabels } from "./asset-controls";
import { AssetVersionSummary } from "./asset-version-summary";

export function AssetTechDrawer({
  open,
  onOpenChange,
  detail,
  ownerName,
  versions,
  hasMoreVersions,
  loadingMoreVersions,
  onLoadMoreVersions,
  evaluations,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  detail: AssetDetail;
  ownerName: string;
  versions: AssetVersion[];
  hasMoreVersions: boolean;
  loadingMoreVersions: boolean;
  onLoadMoreVersions: () => void;
  evaluations: AssetEvaluationSummary[];
}) {
  const { t } = useT("assets");
  const locale = useLocale();
  const label = useAssetLabels();
  const paths = useWorkspacePaths();
  const { asset, version } = detail;

  const metadata: [string, string | number | null][] = [
    [t(($) => $.kind), label(asset.kind)],
    [t(($) => $.owner), ownerName],
    [t(($) => $.format), version.metadata.format],
    [t(($) => $.task_type), version.metadata.taskType],
    ...(asset.kind === "dataset"
      ? ([
          [t(($) => $.sample_count), version.metadata.sampleCount],
          [t(($) => $.class_names), version.metadata.classes.join(", ")],
          [t(($) => $.split), version.metadata.split],
        ] satisfies [string, string | number | null][])
      : []),
    ...(asset.kind === "model"
      ? ([
          [t(($) => $.framework), version.metadata.framework],
          [t(($) => $.base_model), version.metadata.baseModel],
        ] satisfies [string, string | number | null][])
      : []),
    [t(($) => $.evaluation_context), version.metadata.evaluationContext],
    [t(($) => $.manifest), version.manifestDigest],
    [t(($) => $.verified_at), version.verifiedAt],
  ];

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent className="w-full overflow-y-auto sm:max-w-xl" data-testid="asset-tech-drawer">
        <SheetHeader>
          <SheetTitle>{t(($) => $.tech_drawer_title)}</SheetTitle>
          <SheetDescription>
            {`${asset.name} · ${version.label} (#${version.revision})`}
          </SheetDescription>
        </SheetHeader>

        <div className="mt-4 space-y-6 pb-6">
          <section className="space-y-2">
            <h3 className="text-body font-medium">{t(($) => $.tech_governance)}</h3>
            <AssetStatuses version={version} archived={!!asset.archivedAt} />
            <dl className="grid grid-cols-2 gap-2 rounded-md border p-3 text-caption">
              <div>
                <dt className="text-muted-foreground">{t(($) => $.name)}</dt>
                <dd className="break-all font-mono">{asset.id}</dd>
              </div>
              <div>
                <dt className="text-muted-foreground">{t(($) => $.version)}</dt>
                <dd className="break-all font-mono">{version.id}</dd>
              </div>
            </dl>
          </section>

          <AssetVersionSummary detail={detail} />

          <section className="space-y-2">
            <h3 className="text-body font-medium">{t(($) => $.versions)}</h3>
            <div className="flex flex-wrap gap-2">
              {versions.map((v) => (
                <AppLink
                  key={v.id}
                  href={paths.assetDetail(asset.id, v.id)}
                  aria-current={v.id === version.id ? "page" : undefined}
                  className="rounded-md border px-2.5 py-1 text-caption hover:bg-surface-hover aria-[current=page]:bg-accent aria-[current=page]:font-medium"
                >
                  {v.label} · {label(v.publicationStatus)}
                </AppLink>
              ))}
            </div>
            {hasMoreVersions && (
              <Button
                size="sm"
                variant="outline"
                disabled={loadingMoreVersions}
                onClick={onLoadMoreVersions}
              >
                {t(($) => $.more)}
              </Button>
            )}
          </section>

          <section className="space-y-2">
            <h3 className="text-body font-medium">{t(($) => $.tech_metadata)}</h3>
            <dl className="grid gap-3 rounded-md border p-3 text-caption sm:grid-cols-2">
              {metadata.map(([title, value]) => (
                <div key={title} className="min-w-0">
                  <dt className="text-muted-foreground">{title}</dt>
                  <dd className="mt-0.5 break-words">
                    {value === null || value === "" ? t(($) => $.unknown) : value}
                  </dd>
                </div>
              ))}
            </dl>
          </section>

          {evaluations.length > 0 && (
            <section className="space-y-2">
              <h3 className="text-body font-medium">
                {t(($) => $.tech_evaluations)} ({evaluations.length})
              </h3>
              <div className="space-y-2">
                {evaluations.map((ev) => (
                  <div key={ev.id} className="space-y-1 rounded-md border p-3 text-caption">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <Badge variant="outline">{ev.split || ev.protocol || ev.source}</Badge>
                      {ev.createdAt && (
                        <time dateTime={ev.createdAt} className="text-muted-foreground">
                          {new Date(ev.createdAt).toLocaleString(locale)}
                        </time>
                      )}
                    </div>
                    {ev.device && <p className="text-muted-foreground">{ev.device}</p>}
                    {ev.contextDigest && (
                      <p className="break-all font-mono text-[11px] text-muted-foreground">
                        {ev.contextDigest}
                      </p>
                    )}
                  </div>
                ))}
              </div>
            </section>
          )}

          {detail.locations.length > 0 && (
            <section className="space-y-2">
              <h3 className="text-body font-medium">{t(($) => $.locations)}</h3>
              <div className="space-y-2">
                {detail.locations.map((l) => (
                  <div key={l.id} className="space-y-1 rounded-md border p-3 text-caption">
                    {!l.sourceReferenceExists && (
                      <p className="text-destructive">{t(($) => $.missing_source)}</p>
                    )}
                    <p>
                      {label(l.kind)} · {t(($) => $.availability)}: {label(l.availability)}
                    </p>
                    <p className="break-all font-mono">
                      {[l.node, l.path, l.referenceId].filter(Boolean).join(" · ")}
                    </p>
                    {l.description && (
                      <p className="whitespace-pre-wrap break-words text-muted-foreground">
                        {l.description}
                      </p>
                    )}
                  </div>
                ))}
              </div>
            </section>
          )}

          {detail.relations.length > 0 && (
            <section className="space-y-2">
              <h3 className="text-body font-medium">{t(($) => $.relations)}</h3>
              <ul className="space-y-1.5 text-caption">
                {detail.relations.map((r) => (
                  <li key={r.id}>
                    {label(r.kind)}:{" "}
                    <AppLink
                      href={paths.assetDetail(r.sourceAssetId, r.sourceVersionId)}
                      className="underline"
                    >
                      {r.sourceName} · {r.sourceLabel}
                    </AppLink>
                  </li>
                ))}
              </ul>
            </section>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}
