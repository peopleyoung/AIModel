"use client";

import { useState } from "react";
import { Film, FolderArchive, Plus, Upload } from "lucide-react";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";
import { useT } from "../i18n";
import { AssetQuickImportDialog } from "./asset-quick-import";
import { VideoExtractDialog } from "./data-processing-dialogs";

type ImportTab = "local" | "zip" | "video";

export function AssetUnifiedImportDialog({ admin = false }: { admin?: boolean }) {
  const { t } = useT("assets");
  const [open, setOpen] = useState(false);
  const [tab, setTab] = useState<ImportTab>("local");

  const tabs: { key: ImportTab; label: string; icon: typeof Upload }[] = [
    { key: "local", label: t(($) => $.import_tab_local), icon: Upload },
    { key: "zip", label: t(($) => $.import_tab_zip), icon: FolderArchive },
    { key: "video", label: t(($) => $.import_tab_video), icon: Film },
  ];

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button size="sm" />}>
        <Plus className="mr-1.5 size-4" />
        {t(($) => $.import_asset)}
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.import_asset)}</DialogTitle>
          <DialogDescription>{t(($) => $.import_asset_desc)}</DialogDescription>
        </DialogHeader>

        <div role="tablist" className="grid grid-cols-3 gap-1.5 rounded-lg border bg-muted/40 p-1">
          {tabs.map(({ key, label, icon: Icon }) => {
            const active = tab === key;
            return (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setTab(key)}
                className={`flex items-center justify-center gap-1.5 rounded-md px-2.5 py-1.5 text-caption transition-colors ${
                  active
                    ? "bg-background font-medium text-foreground shadow-xs"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                <Icon className="size-3.5 shrink-0" />
                <span className="truncate">{label}</span>
              </button>
            );
          })}
        </div>

        <div className="space-y-4 py-2">
          {tab === "local" && (
            <div className="space-y-3 rounded-lg border p-4">
              <p className="text-body text-muted-foreground">{t(($) => $.import_local_help)}</p>
              {admin ? (
                <p className="text-caption text-muted-foreground">{t(($) => $.import_auto_publish_admin)}</p>
              ) : (
                <p className="text-caption text-muted-foreground">{t(($) => $.import_auto_publish_member)}</p>
              )}
              <AssetQuickImportDialog />
            </div>
          )}

          {tab === "zip" && (
            <div className="space-y-3 rounded-lg border p-4">
              <p className="text-body text-muted-foreground">{t(($) => $.import_zip_help)}</p>
              {admin ? (
                <p className="text-caption text-muted-foreground">{t(($) => $.import_auto_publish_admin)}</p>
              ) : (
                <p className="text-caption text-muted-foreground">{t(($) => $.import_auto_publish_member)}</p>
              )}
              <AssetQuickImportDialog />
            </div>
          )}

          {tab === "video" && (
            <div className="space-y-3 rounded-lg border p-4">
              <p className="text-body text-muted-foreground">{t(($) => $.import_video_help)}</p>
              <VideoExtractDialog />
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
