"use client";

import { useEffect, type ReactNode } from "react";
import { useWorkspacePaths } from "@multica/core/paths";
import { useNavigation } from "../../navigation";
import { RuntimesPage } from "../../runtimes/components/runtimes-page";
import SkillsPage from "../../skills/components/skills-page";
import { SquadsPage } from "../../squads/components/squads-page";
import { AgentsPage } from "./agents-page";

export function AgentHub({ runtimes, cloudRuntimeEnabled }: { runtimes?: ReactNode; cloudRuntimeEnabled?: boolean }) {
  const { searchParams } = useNavigation();
  switch (searchParams.get("tab")) {
    case "squads": return <SquadsPage />;
    case "skills": return <SkillsPage />;
    case "runtimes": return runtimes ?? <RuntimesPage cloudRuntimeEnabled={cloudRuntimeEnabled} />;
    default: return <AgentsPage />;
  }
}

export function AgentListRedirect({ tab }: { tab: "skills" | "squads" | "runtimes" }) {
  const paths = useWorkspacePaths();
  const { searchParams, replace } = useNavigation();
  const params = new URLSearchParams(searchParams);
  params.set("tab", tab);
  const target = paths.agents() + "?" + params;
  useEffect(() => { replace(target); }, [replace, target]);
  return null;
}
