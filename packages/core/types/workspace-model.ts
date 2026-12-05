export interface ModelCapabilities {
	api?: "chat_completions" | "responses";
  streaming_tool_calls: boolean;
  json_object: boolean;
  context_tokens: number;
  max_output_tokens: number;
  max_tool_argument_bytes: number;
  max_tools: number;
  image_input: boolean;
}

export type ModelPurpose = "chat" | "embedding" | "unknown";

export interface WorkspaceModel {
  id: string;
  name: string;
  base_url: string;
  model: string;
  purpose: ModelPurpose;
  has_api_key: boolean;
  capabilities: ModelCapabilities;
  is_default: boolean;
  enabled: boolean;
}

export type ModelConnectionInput = Pick<WorkspaceModel, "base_url" | "model" | "capabilities"> & {
  purpose?: ModelPurpose;
  api_key?: string;
};

export interface ModelConnectionResult {
  ok: boolean;
  stage: "runtime" | "text" | "tool_call" | "tool_result" | "image_input" | "image_result" | "embedding" | "complete" | "unknown";
  code: string;
  duration_ms: number;
  checks?: { ok: boolean; stage: ModelConnectionResult["stage"]; code: string; duration_ms: number }[];
  runtime_version?: string;
  dimensions?: number;
}

export type WorkspaceModelInput = Omit<WorkspaceModel, "id" | "has_api_key" | "purpose"> & {
  purpose?: Exclude<ModelPurpose, "unknown">;
  api_key?: string;
};
