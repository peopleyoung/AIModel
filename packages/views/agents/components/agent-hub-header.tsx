"use client";

import type { ComponentProps } from "react";
import { Bot } from "lucide-react";
import { useWorkspacePaths } from "@multica/core/paths";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { CollectionPageHeader } from "../../layout/collection-page";

const tabs = ["agents", "squads", "skills", "runtimes"] as const;

export function AgentHubHeader(props: ComponentProps<typeof CollectionPageHeader>) {
  const { t } = useT("agents");
  const { t: layout } = useT("layout");
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const selected = tabs.find(key => key === navigation.searchParams.get("tab")) ?? "agents";
  return <>
    <CollectionPageHeader {...props} icon={Bot} title={t($ => $.page.title)} count={undefined} description={t($ => $.page.tagline)} />
    <Tabs className="shrink-0 overflow-x-auto border-b px-3" value={selected}
      onValueChange={key => navigation.push(paths.agents() + "?tab=" + key)}>
      <TabsList variant="line" aria-label={t($ => $.page.title)}>
        {tabs.map(tab => <TabsTrigger key={tab} value={tab}>{layout($ => $.nav[tab])}</TabsTrigger>)}
      </TabsList>
    </Tabs>
  </>;
}
