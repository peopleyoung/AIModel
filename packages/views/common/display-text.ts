const internalValue = /sha-?256|[0-9a-f]{32,}|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}/gi;
// Hide standalone digest fields in YAML and formatted JSON as one unit.
const policyValue = new RegExp(String.raw`^[ \t]*["']?[\w.-]*(?:digest|sha_?256)["']?[ \t]*:[^\r\n]*|` + internalValue.source, "gim");

// Presentation only. Never use this value in API payloads, digests or links.
export function displayText(value?: string | null): string {
  return value?.replace(internalValue, "…") ?? "";
}

// Retain opaque values in the source when a user edits adjacent policy text.
export function policyEditor(source: string) {
  const hidden = new Map<string, string>();
  const text = source.replace(policyValue, value => {
    let token = "⟦…" + hidden.size + "⟧";
    while (source.includes(token)) token = "⟦" + token + "⟧";
    hidden.set(token, value);
    return token;
  });
  return { text, restore(edited: string) {
    for (const [token, value] of hidden) edited = edited.replaceAll(token, () => value);
    return edited;
  } };
}
