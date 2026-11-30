import { z } from "zod";
import { parseWithFallback } from "../api/schema";

const nativeConfigSchema = z.object({
  write_files: z.boolean().optional().default(false),
  shell: z.boolean().optional().default(false),
});
export type NativeRuntimeConfig = z.infer<typeof nativeConfigSchema>;
export type NativeRuntimeLimits = NativeRuntimeConfig;
export const emptyNativeRuntimeConfig: NativeRuntimeConfig = {
  write_files: false,
  shell: false,
};
export function parseNativeRuntimeConfig(raw: unknown): NativeRuntimeConfig {
  return parseWithFallback(raw, nativeConfigSchema, emptyNativeRuntimeConfig, {
    endpoint: "agent.runtime_config.native",
  });
}
export function nativeRuntimeConfigRetired(raw: unknown): boolean {
  if (raw === null || raw === undefined) return false;
  if (typeof raw !== "object" || Array.isArray(raw)) return true;
  return Object.keys(raw).some((key) => key !== "write_files" && key !== "shell");
}
export function parseNativeRuntimeLimits(raw: unknown): NativeRuntimeLimits {
  return parseWithFallback(raw, nativeConfigSchema, emptyNativeRuntimeConfig, {
    endpoint: "runtime.metadata.native_limits",
  });
}
export function nativeRuntimeConfigReady(
  config: NativeRuntimeConfig,
  limits: NativeRuntimeLimits,
): boolean {
  return (!config.write_files || limits.write_files) && (!config.shell || limits.shell);
}
