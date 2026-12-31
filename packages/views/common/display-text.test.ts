// @vitest-environment node
import { expect, it } from "vitest";
import { displayText, policyEditor } from "./display-text";

it("hides internal identifiers while retaining source for adjacent policy edits", () => {
  const source = "agent: 12345678-abcd-4321-8282-111122223333\nSHA-256: " + "a".repeat(64) + "\nmode: allow";
  const editor = policyEditor(source);
  const yaml = "  schema_digest: " + "f".repeat(64) + " # $&";
  const masked = policyEditor(yaml);
  expect(masked.text).not.toContain("schema_digest");
  expect(masked.restore(masked.text)).toBe(yaml);
  for (const text of [editor.text, displayText(source)]) {
    expect(text).not.toMatch(/SHA-256|12345678|[0-9a-f]{32}/i);
  }
  expect(editor.restore(editor.text.replace("allow", "deny"))).toBe(source.replace("allow", "deny"));
});
