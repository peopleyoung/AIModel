"use client";

import { ArrowUpRight } from "lucide-react";
import { useWorkspacePaths } from "@multica/core/paths";
import { useT } from "../../i18n";
import { AppLink, currentPath, useNavigation } from "../../navigation";
import { withSource } from "../../navigation/source-link";

export function ChatPageLink({ sessionId }: { sessionId: string | null }) {
  const { t } = useT("chat");
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const target = sessionId ? paths.chatSession(sessionId) : paths.chat();
  const label = t($ => $.window.open_page);

  return (
    <AppLink
      href={withSource(target, currentPath(navigation))}
      title={label}
      aria-label={label}
      className="inline-flex size-8 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
    >
      <ArrowUpRight className="size-4" aria-hidden />
    </AppLink>
  );
}
