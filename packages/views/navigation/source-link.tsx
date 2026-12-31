"use client";

import { ArrowLeft, MessageCircle } from "lucide-react";
import { useWorkspacePaths } from "@multica/core/paths";
import { useT } from "../i18n";
import { displayText } from "../common/display-text";
import { AppLink, useNavigation } from "./index";
import { currentPath } from "./current-path";

export function workspaceSource(value: string | null, pathname: string) {
  const workspace = pathname.split("/")[1];
  if (!workspace || !value?.startsWith("/" + workspace + "/") || /[\\\r\n\t]/.test(value)) return null;
  try {
    const url = new URL(value, "https://workspace.invalid");
    if (!url.pathname.startsWith("/" + workspace + "/") || /%2f|%5c/i.test(url.pathname)) return null;
    return url.pathname + url.search + url.hash;
  } catch {
    return null;
  }
}

export function withSource(target: string, from: string) {
  return target + (target.includes("?") ? "&" : "?") + "from=" + encodeURIComponent(from);
}

export function SourceLink({ fallback, label }: { fallback?: string; label?: string }) {
  const { t } = useT("layout");
  const { searchParams, pathname } = useNavigation();
  const source = workspaceSource(searchParams.get("from"), pathname);
  const href = source ?? fallback;
  if (!href) return null;
  return <AppLink href={href} className="inline-flex shrink-0 items-center gap-1 text-caption text-muted-foreground hover:underline">
    <ArrowLeft className="size-3.5" />{source ? t($ => $.board.back) : label ?? t($ => $.board.home)}
  </AppLink>;
}

export function AskAgent({ topic, name }: { topic: "training" | "annotations" | "assets"; name: string }) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const params = new URLSearchParams({ topic, context: displayText(name).slice(0, 200) });
  return <AppLink href={withSource(paths.chat() + "?" + params, currentPath(navigation))}
    className="inline-flex shrink-0 items-center gap-1 rounded-md border px-2 py-1 text-caption hover:bg-accent">
    <MessageCircle className="size-3.5" />{t($ => $.board.ask)}
  </AppLink>;
}
