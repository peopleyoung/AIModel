// @vitest-environment node
import { expect, it } from "vitest";
import { nativeRuntimeConfigReady, nativeRuntimeConfigRetired, parseNativeRuntimeConfig, parseNativeRuntimeLimits } from "./native-runtime-config";

it("defaults absent and malformed permissions to disabled", () => {
  for (const raw of [undefined, null, [], { write_files: "true", shell: 1 }]) {
    expect(parseNativeRuntimeConfig(raw)).toEqual({ write_files: false, shell: false });
    expect(parseNativeRuntimeLimits(raw)).toEqual({ write_files: false, shell: false });
  }
});
it("identifies retired settings so the UI cannot silently switch their host", () => {
  for (const raw of [{ environment: "multica_jobs" }, { services: [] }, { future_setting: true }]) {
    expect(nativeRuntimeConfigRetired(raw)).toBe(true);
  }
  expect(nativeRuntimeConfigRetired({ shell: true })).toBe(false);
  expect(parseNativeRuntimeLimits({ shell: true, future: true })).toEqual({ write_files: false, shell: true });
});
it("requires both selected permissions to be granted by the host owner", () => {
  const config = { write_files: true, shell: true };
  expect(nativeRuntimeConfigReady(config, { write_files: true, shell: true })).toBe(true);
  expect(nativeRuntimeConfigReady(config, { write_files: false, shell: true })).toBe(false);
  expect(nativeRuntimeConfigReady(config, { write_files: true, shell: false })).toBe(false);
});
