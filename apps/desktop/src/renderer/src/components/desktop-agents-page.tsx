import { AgentHub } from "@multica/views/agents";
import { DesktopRuntimesPage } from "./desktop-runtimes-page";

export function DesktopAgentsPage() {
  return <AgentHub runtimes={<DesktopRuntimesPage />} />;
}
