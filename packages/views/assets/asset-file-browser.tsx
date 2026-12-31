"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { Eye, File as FileIcon, Image as ImageIcon, LayoutGrid, List } from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  assetFilesPageOptions,
  assetFilesSummaryOptions,
  assetKeys,
  type AssetDetail,
  type AssetFile,
  type AssetFileFilters,
  type AssetStorage,
} from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@multica/ui/components/ui/sheet";
import { useNavigation } from "../navigation";
import { useT } from "../i18n";
import { AssetSelect, useAssetLabels } from "./asset-controls";
import { AssetAttachmentImportDialog } from "./asset-attachment-import";
import { AssetDownloadButton, AssetUploadDialog } from "./asset-transfer";
import { AssetZipImportDialog } from "./asset-zip-import";
import { formatAssetBytes } from "./asset-version-summary";

const LIST_PAGE_SIZE = 50;
const GRID_PAGE_SIZE = 60;
const DEFAULT_ROLES = ["data", "annotation", "mask", "receipt", "weights", "metadata"];

function isPreviewableImage(file: AssetFile): boolean {
  const ct = file.contentType.split(";")[0]?.trim().toLowerCase() ?? "";
  if (ct === "image/jpeg" || ct === "image/jpg" || ct === "image/png" || ct === "image/webp") {
    return true;
  }
  const lower = file.relativePath.toLowerCase();
  return lower.endsWith(".jpg") || lower.endsWith(".jpeg") || lower.endsWith(".png") || lower.endsWith(".webp");
}

function AssetFileThumbnail({
  wsId,
  assetId,
  versionId,
  file,
}: {
  wsId: string;
  assetId: string;
  versionId: string;
  file: AssetFile;
}) {
  const canThumb = file.managed && isPreviewableImage(file);
  const query = useQuery({
    queryKey: [...assetKeys.detail(wsId, assetId, versionId), "thumb", file.id, 256],
    queryFn: ({ signal }) => api.fetchAssetFileThumbnail(wsId, assetId, versionId, file.id, 256, signal),
    enabled: canThumb,
    staleTime: Infinity,
    retry: false,
  });

  const [objectUrl, setObjectUrl] = useState<string | null>(null);
  useEffect(() => {
    if (!query.data) {
      setObjectUrl(null);
      return;
    }
    const url = URL.createObjectURL(query.data);
    setObjectUrl(url);
    return () => {
      URL.revokeObjectURL(url);
    };
  }, [query.data]);

  if (!canThumb) {
    return (
      <div className="flex h-28 w-full items-center justify-center rounded bg-muted/50 text-muted-foreground">
        <FileIcon className="size-6" />
      </div>
    );
  }
  if (query.isPending || !objectUrl) {
    return (
      <div className="flex h-28 w-full items-center justify-center rounded bg-muted/40 text-muted-foreground">
        <ImageIcon className="size-6 opacity-50" />
      </div>
    );
  }
  return (
    <img
      src={objectUrl}
      alt={file.relativePath}
      loading="lazy"
      className="h-28 w-full rounded bg-muted/30 object-contain"
    />
  );
}

function AssetFilePreviewDrawer({
  wsId,
  assetId,
  versionId,
  file,
  showHash,
  onClose,
}: {
  wsId: string;
  assetId: string;
  versionId: string;
  file: AssetFile | null;
  showHash: boolean;
  onClose: () => void;
}) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const canPreviewImage = !!file && file.managed && isPreviewableImage(file);

  const grantQuery = useQuery({
    queryKey: [...assetKeys.detail(wsId, assetId, versionId), "preview-grant", file?.id ?? ""],
    queryFn: () => api.mintAssetDownload(wsId, assetId, versionId, file!.id),
    enabled: canPreviewImage,
    staleTime: 60_000,
    gcTime: 0,
    retry: false,
  });

  const previewUrl = grantQuery.data ? resolvePublicFileUrl(grantQuery.data.downloadPath) : null;

  return (
    <Sheet open={!!file} onOpenChange={(open) => { if (!open) onClose(); }}>
      <SheetContent side="right" className="overflow-y-auto sm:max-w-lg">
        {file && (
          <>
            <SheetHeader>
              <SheetTitle className="break-all pr-6">{file.relativePath}</SheetTitle>
            </SheetHeader>
            <div className="space-y-4 px-4 pb-6">
              {canPreviewImage && (
                <div className="flex min-h-48 items-center justify-center rounded-lg border bg-muted/30 p-2">
                  {grantQuery.isPending && (
                    <p role="status" className="text-caption text-muted-foreground">{t($ => $.loading)}</p>
                  )}
                  {grantQuery.isError && (
                    <p role="alert" className="text-caption text-destructive">{t($ => $.file_browser.preview_unavailable)}</p>
                  )}
                  {previewUrl && (
                    <img
                      src={previewUrl}
                      alt={file.relativePath}
                      className="max-h-[50vh] w-full rounded object-contain"
                    />
                  )}
                </div>
              )}
              <dl className="space-y-3 text-body">
                <div>
                  <dt className="text-caption text-muted-foreground">{t($ => $.relative_path)}</dt>
                  <dd className="mt-0.5 break-all">{file.relativePath}</dd>
                </div>
                {file.mediaWidth != null && file.mediaHeight != null && (
                  <div>
                    <dt className="text-caption text-muted-foreground">{t($ => $.file_browser.dimensions)}</dt>
                    <dd className="mt-0.5 tabular-nums">{`${file.mediaWidth} × ${file.mediaHeight}`}</dd>
                  </div>
                )}
                <div className="grid grid-cols-2 gap-3">
                  <div>
                    <dt className="text-caption text-muted-foreground">{t($ => $.role)}</dt>
                    <dd className="mt-0.5">{file.role}</dd>
                  </div>
                  <div>
                    <dt className="text-caption text-muted-foreground">{t($ => $.size)}</dt>
                    <dd className="mt-0.5 tabular-nums">
                      {file.sizeBytes != null ? formatAssetBytes(file.sizeBytes) : t($ => $.unknown)}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-caption text-muted-foreground">{t($ => $.verification)}</dt>
                    <dd className="mt-0.5">{label(file.verificationStatus)}</dd>
                  </div>
                  <div>
                    <dt className="text-caption text-muted-foreground">{t($ => $.file_browser.content_type)}</dt>
                    <dd className="mt-0.5 break-all">{file.contentType || t($ => $.unknown)}</dd>
                  </div>
                </div>
                {showHash && (
                  <div>
                    <dt className="text-caption text-muted-foreground">{t($ => $.sha256)}</dt>
                    <dd className="mt-0.5 break-all font-mono text-caption">{file.sha256 ?? t($ => $.unknown)}</dd>
                  </div>
                )}
              </dl>
              {file.managed ? (
                <div className="pt-2">
                  <AssetDownloadButton assetId={assetId} versionId={versionId} fileId={file.id} />
                </div>
              ) : (
                <p className="text-caption text-muted-foreground">{t($ => $.unmanaged)}</p>
              )}
            </div>
          </>
        )}
      </SheetContent>
    </Sheet>
  );
}

export function AssetFileBrowser({
  detail,
  storage,
  storageSuccess,
  storageError,
  onRetryStorage,
}: {
  detail: AssetDetail;
  storage?: AssetStorage;
  storageSuccess: boolean;
  storageError: boolean;
  onRetryStorage: () => void;
}) {
  const { t } = useT("assets");
  const label = useAssetLabels();
  const wsId = useWorkspaceId();
  const nav = useNavigation();
  const { asset, version } = detail;
  const showHash = !(asset.kind === "model" && asset.tags.includes("trained"));

  const urlView = nav.searchParams.get("file_view") === "grid" ? "grid" : "list";
  const urlRole = nav.searchParams.get("file_role") ?? "";
  const urlPrefix = nav.searchParams.get("file_prefix") ?? "";
  const urlQuery = nav.searchParams.get("file_q") ?? "";

  const [viewMode, setViewMode] = useState<"list" | "grid">(urlView);
  const [roleFilter, setRoleFilter] = useState(urlRole);
  const [prefixInput, setPrefixInput] = useState(urlPrefix);
  const [searchInput, setSearchInput] = useState(urlQuery);
  const [debouncedPrefix, setDebouncedPrefix] = useState(urlPrefix);
  const [debouncedQuery, setDebouncedQuery] = useState(urlQuery);
  const [cursorStack, setCursorStack] = useState<string[]>([""]);
  const [pageIndex, setPageIndex] = useState(0);
  const [previewFile, setPreviewFile] = useState<AssetFile | null>(null);

  const navRef = useRef(nav);
  navRef.current = nav;

  const syncUrlParams = (patch: Record<string, string>) => {
    const current = navRef.current;
    const next = new URLSearchParams(current.searchParams.toString());
    for (const [k, v] of Object.entries(patch)) {
      if (v) next.set(k, v);
      else next.delete(k);
    }
    const qs = next.toString();
    current.replace(qs ? `${current.pathname}?${qs}` : current.pathname);
  };

  useEffect(() => {
    const timer = setTimeout(() => {
      const trimmedPrefix = prefixInput.trim();
      const trimmedQuery = searchInput.trim();
      if (trimmedPrefix !== debouncedPrefix || trimmedQuery !== debouncedQuery) {
        setDebouncedPrefix(trimmedPrefix);
        setDebouncedQuery(trimmedQuery);
        setCursorStack([""]);
        setPageIndex(0);
        syncUrlParams({ file_prefix: trimmedPrefix, file_q: trimmedQuery });
      }
    }, 300);
    return () => clearTimeout(timer);
  }, [prefixInput, searchInput, debouncedPrefix, debouncedQuery]);

  const filters: AssetFileFilters = useMemo(
    () => ({
      ...(roleFilter ? { role: roleFilter } : {}),
      ...(debouncedPrefix ? { pathPrefix: debouncedPrefix } : {}),
      ...(debouncedQuery ? { q: debouncedQuery } : {}),
    }),
    [roleFilter, debouncedPrefix, debouncedQuery],
  );

  const pageSize = viewMode === "grid" ? GRID_PAGE_SIZE : LIST_PAGE_SIZE;
  const currentCursor = cursorStack[pageIndex] ?? "";

  const summaryQuery = useQuery(assetFilesSummaryOptions(wsId, asset.id, version.id));
  const filesQuery = useQuery(
    assetFilesPageOptions(wsId, asset.id, version.id, filters, currentCursor, pageSize),
  );

  const roleOptions = useMemo(() => {
    const seen = new Set<string>(DEFAULT_ROLES);
    for (const bucket of summaryQuery.data?.byRole ?? []) {
      if (bucket.key) seen.add(bucket.key);
    }
    if (roleFilter) seen.add(roleFilter);
    return [
      { value: "", label: t($ => $.file_browser.role_all) },
      ...[...seen].map((r) => ({ value: r, label: r })),
    ];
  }, [summaryQuery.data?.byRole, roleFilter, t]);

  const hasFilters = !!(roleFilter || debouncedPrefix || debouncedQuery);

  const handleViewChange = (nextView: "list" | "grid") => {
    if (nextView === viewMode) return;
    setViewMode(nextView);
    setCursorStack([""]);
    setPageIndex(0);
    syncUrlParams({ file_view: nextView === "grid" ? "grid" : "" });
  };

  const handleRoleChange = (nextRole: string) => {
    setRoleFilter(nextRole);
    setCursorStack([""]);
    setPageIndex(0);
    syncUrlParams({ file_role: nextRole });
  };

  const handleClearFilters = () => {
    setRoleFilter("");
    setPrefixInput("");
    setSearchInput("");
    setDebouncedPrefix("");
    setDebouncedQuery("");
    setCursorStack([""]);
    setPageIndex(0);
    syncUrlParams({ file_role: "", file_prefix: "", file_q: "" });
  };

  const handleNextPage = () => {
    const nextCursor = filesQuery.data?.nextCursor;
    if (!nextCursor) return;
    setCursorStack((prev) => {
      const next = prev.slice(0, pageIndex + 1);
      next.push(nextCursor);
      return next;
    });
    setPageIndex((i) => i + 1);
  };

  const handlePrevPage = () => {
    if (pageIndex <= 0) return;
    setPageIndex((i) => i - 1);
  };

  const items = filesQuery.data?.items ?? [];

  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <h2 className="text-title-sm font-medium">{t($ => $.files)}</h2>
          {version.publicationStatus === "draft" && !asset.archivedAt && storage?.enabled && (
            <>
              <AssetUploadDialog detail={detail} storage={storage} />
              <AssetZipImportDialog detail={detail} />
              <AssetAttachmentImportDialog detail={detail} storage={storage} />
            </>
          )}
        </div>
        <div className="flex items-center gap-1 rounded-md border p-0.5">
          <Button
            size="sm"
            variant={viewMode === "list" ? "secondary" : "ghost"}
            aria-pressed={viewMode === "list"}
            onClick={() => handleViewChange("list")}
          >
            <List className="size-4" />
            {t($ => $.file_browser.view_list)}
          </Button>
          <Button
            size="sm"
            variant={viewMode === "grid" ? "secondary" : "ghost"}
            aria-pressed={viewMode === "grid"}
            onClick={() => handleViewChange("grid")}
          >
            <LayoutGrid className="size-4" />
            {t($ => $.file_browser.view_grid)}
          </Button>
        </div>
      </div>

      {version.publicationStatus === "draft" && !asset.archivedAt && storageSuccess && !storage?.enabled && (
        <p className="text-caption text-muted-foreground">{t($ => $.storage_disabled)}</p>
      )}
      {storageError && (
        <p role="alert">
          {t($ => $.error)}{" "}
          <Button variant="outline" onClick={onRetryStorage}>{t($ => $.retry)}</Button>
        </p>
      )}

      <div className="flex flex-wrap items-end gap-3">
        <div className="w-40">
          <AssetSelect
            label={t($ => $.role)}
            value={roleFilter}
            onChange={handleRoleChange}
            options={roleOptions}
          />
        </div>
        <div className="min-w-48 flex-1">
          <Input
            value={prefixInput}
            onChange={(e) => setPrefixInput(e.target.value)}
            placeholder={t($ => $.file_browser.path_prefix_placeholder)}
            aria-label={t($ => $.file_browser.path_prefix_placeholder)}
          />
        </div>
        <div className="min-w-48 flex-1">
          <Input
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
            placeholder={t($ => $.file_browser.search_placeholder)}
            aria-label={t($ => $.file_browser.search_placeholder)}
          />
        </div>
        {hasFilters && (
          <Button size="sm" variant="outline" onClick={handleClearFilters}>
            {t($ => $.file_browser.clear_filters)}
          </Button>
        )}
      </div>

      {filesQuery.isPending && <p role="status">{t($ => $.loading)}</p>}
      {filesQuery.isError && (
        <p role="alert">
          {t($ => $.error)}{" "}
          <Button variant="outline" onClick={() => filesQuery.refetch()}>{t($ => $.retry)}</Button>
        </p>
      )}

      {filesQuery.isSuccess && items.length === 0 && (
        <p className="text-body text-muted-foreground">
          {hasFilters ? t($ => $.file_browser.empty_filtered) : t($ => $.unknown)}
        </p>
      )}

      {items.length > 0 && viewMode === "list" && (
        <div className="overflow-x-auto rounded-lg border">
          <table className="w-full text-left text-body">
            <thead>
              <tr className="border-b">
                {[
                  t($ => $.relative_path),
                  t($ => $.role),
                  t($ => $.size),
                  ...(showHash ? [t($ => $.sha256)] : []),
                  t($ => $.verification),
                  t($ => $.download),
                ].map((title) => (
                  <th className="px-3 py-2 font-medium" key={title} scope="col">{title}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {items.map((f) => (
                <tr key={f.id} className="border-b last:border-0">
                  <td className="max-w-80 break-all px-3 py-2">
                    <button
                      type="button"
                      onClick={() => setPreviewFile(f)}
                      className="text-left underline-offset-4 hover:underline"
                    >
                      {f.relativePath}
                    </button>
                  </td>
                  <td className="px-3 py-2">{f.role}</td>
                  <td className="px-3 py-2 tabular-nums">
                    {f.sizeBytes != null ? formatAssetBytes(f.sizeBytes) : t($ => $.unknown)}
                  </td>
                  {showHash && (
                    <td className="max-w-64 break-all px-3 py-2 font-mono text-caption">
                      {f.sha256 ?? t($ => $.unknown)}
                    </td>
                  )}
                  <td className="px-3 py-2">{label(f.verificationStatus)}</td>
                  <td className="px-3 py-2">
                    <div className="flex flex-wrap items-center gap-2">
                      {isPreviewableImage(f) && (
                        <Button size="sm" variant="ghost" onClick={() => setPreviewFile(f)}>
                          <Eye className="size-4" />
                          {t($ => $.file_browser.preview)}
                        </Button>
                      )}
                      {f.managed ? (
                        <AssetDownloadButton assetId={asset.id} versionId={version.id} fileId={f.id} />
                      ) : (
                        <span className="text-caption text-muted-foreground">{t($ => $.unmanaged)}</span>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {items.length > 0 && viewMode === "grid" && (
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-6">
          {items.map((f) => (
            <button
              key={f.id}
              type="button"
              onClick={() => setPreviewFile(f)}
              className="flex flex-col gap-2 rounded-lg border p-2 text-left transition hover:bg-surface-hover"
            >
              <AssetFileThumbnail wsId={wsId} assetId={asset.id} versionId={version.id} file={f} />
              <div className="min-w-0 space-y-0.5">
                <p className="truncate text-caption font-medium" title={f.relativePath}>
                  {f.relativePath}
                </p>
                <p className="text-caption text-muted-foreground tabular-nums">
                  {f.role} · {f.sizeBytes != null ? formatAssetBytes(f.sizeBytes) : t($ => $.unknown)}
                </p>
              </div>
            </button>
          ))}
        </div>
      )}

      {(pageIndex > 0 || !!filesQuery.data?.nextCursor) && (
        <div className="flex items-center justify-between pt-2">
          <Button
            size="sm"
            variant="outline"
            disabled={pageIndex === 0 || filesQuery.isFetching}
            onClick={handlePrevPage}
          >
            {t($ => $.file_browser.prev_page)}
          </Button>
          <span className="text-caption text-muted-foreground tabular-nums">
            {t($ => $.file_browser.page_indicator, { page: pageIndex + 1 })}
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={!filesQuery.data?.nextCursor || filesQuery.isFetching}
            onClick={handleNextPage}
          >
            {t($ => $.file_browser.next_page)}
          </Button>
        </div>
      )}

      <AssetFilePreviewDrawer
        wsId={wsId}
        assetId={asset.id}
        versionId={version.id}
        file={previewFile}
        showHash={showHash}
        onClose={() => setPreviewFile(null)}
      />
    </section>
  );
}
