import { AgentHub } from "@multica/views/agents";

export default function AgentsRoute() {
  return <AgentHub cloudRuntimeEnabled={process.env.NEXT_PUBLIC_ENABLE_CLOUD_RUNTIME === "true"} />;
}
