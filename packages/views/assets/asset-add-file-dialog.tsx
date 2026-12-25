"use client";

import { useState } from "react";
import { FolderArchive, Paperclip, Plus, Upload } from "lucide-react";
import type { AssetDetail, AssetStorage } from "@multica/core/assets";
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
import { AssetAttachmentImportDialog } from "./asset-attachment-import";
import { AssetUploadDialog } from "./asset-transfer";
import { AssetZipImportDialog } from "./asset-zip-import";

type AddFileTab = "upload" | "zip" | "attachment";

export function AssetAddFileDialog({
  detail,
  storage,
}: {
  detail: AssetDetail;
  storage?: AssetStorage;
}) {
  const { t } = useT("assets");
  const [open, setOpen] = useState(false);
  const [tab, setTab] = useState<AddFileTab>("upload");

  if (detail.asset.archivedAt || detail.version.publicationStatus !== "draft") {
    return null;
  }

  const tabs: { key: AddFileTab; label: string; icon: typeof Upload }[] = [
    { key: "upload", label: t(($) => $.add_file_tab_upload), icon: Upload },
    { key: "zip", label: t(($) => $.add_file_tab_zip), icon: FolderArchive },
    { key: "attachment", label: t(($) => $.add_file_tab_attachment), icon: Paperclip },
  ];

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button size="sm" variant="outline" />}>
        <Plus className="mr-1.5 size-3.5" />
        {t(($) => $.add_file_action)}
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.add_file_action)}</DialogTitle>
          <DialogDescription>{t(($) => $.add_file_desc)}</DialogDescription>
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

        <div className="py-2">
          {tab === "upload" && (
            <div className="space-y-3 rounded-lg border p-4">
              <p className="text-body text-muted-foreground">{t(($) => $.add_file_upload_help)}</p>
              {storage ? (
                <AssetUploadDialog detail={detail} storage={storage} />
              ) : (
                <p className="text-caption text-muted-foreground">{t(($) => $.loading)}</p>
              )}
            </div>
          )}
          {tab === "zip" && (
            <div className="space-y-3 rounded-lg border p-4">
              <p className="text-body text-muted-foreground">{t(($) => $.add_file_zip_help)}</p>
              <AssetZipImportDialog detail={detail} />
            </div>
          )}
          {tab === "attachment" && (
            <div className="space-y-3 rounded-lg border p-4">
              <p className="text-body text-muted-foreground">{t(($) => $.add_file_attachment_help)}</p>
              {storage ? (
                <AssetAttachmentImportDialog detail={detail} storage={storage} />
              ) : (
                <p className="text-caption text-muted-foreground">{t(($) => $.loading)}</p>
              )}
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
