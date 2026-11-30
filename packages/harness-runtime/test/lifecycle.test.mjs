import assert from "node:assert/strict";
import test from "node:test";
import { apply } from "../plugins/lifecycle.mjs";

test("managed lifecycle reapplies policy and flushes the official session", async () => {
  const handlers = new Map();
  let registration;
  let flushed;
  apply({
    shellEnv: { register(value) { registration = value; } },
    sandboxPolicy: { defaultMode: "read-only" },
    sessions: { flush: async (session) => { flushed = session; } },
    on(name, handler) { handlers.set(name, handler); },
  });
  const events = [];
  const session = { id: "test", append: (...args) => events.push(args) };
  handlers.get("agent/created")({ agent: { session } });
  assert.deepEqual(events, [["sandbox/mode", { mode: "read-only" }]]);
  handlers.get("session/event")(session, { type: "assistant/message", seq: 1 });
  assert.equal(flushed, undefined);
  const originalWrite = process.stdout.write;
  const frames = [];
  process.stdout.write = function(value, ...args) { if (typeof value === "string" && value.startsWith("{\"jsonrpc\"")) { frames.push(JSON.parse(value)); return true; } return originalWrite.call(this, value, ...args); };
  try {
    handlers.get("session/event")(session, { type: "turn/end", seq: 2 });
    await new Promise((resolve) => setImmediate(resolve));
  } finally { process.stdout.write = originalWrite; }
  assert.equal(flushed, session);
  assert.deepEqual(frames[0].params, { sessionId: "test", seq: 2, committed: true });
  assert.deepEqual(Object.keys(registration.variables), ["DSH_MULTICA_TOKEN"]);
});

test("flush failure is reported without acknowledging persistence", async () => {
  const handlers = new Map();
  apply({
    shellEnv: { register() {} }, sandboxPolicy: { defaultMode: "read-only" },
    sessions: { flush: async () => { throw new Error("disk full"); } },
    on(name, handler) { handlers.set(name, handler); },
  });
  const originalWrite = process.stdout.write;
  const frames = [];
  process.stdout.write = function(value, ...args) { if (typeof value === "string" && value.startsWith("{\"jsonrpc\"")) { frames.push(JSON.parse(value)); return true; } return originalWrite.call(this, value, ...args); };
  try {
    handlers.get("session/event")({ id: "test" }, { type: "turn/end", seq: 3 });
    await new Promise((resolve) => setImmediate(resolve));
  } finally { process.stdout.write = originalWrite; }
  assert.equal(frames[0].params.committed, false);
});

test("restricted runs apply the official per-agent tool allowlist", () => {
  const handlers = new Map();
  let restriction;
  apply({ shellEnv: { register() {} }, sandboxPolicy: { defaultMode: "read-only" }, sessions: {}, on(name, handler) { handlers.set(name, handler); } }, { allowedTools: ["mcp__multica__submit"] });
  handlers.get("agent/created")({ agent: { session: { append() {} }, ctx: { tools: { restrict(value) { restriction = value; } } } } });
  assert.deepEqual(restriction, { allow: ["mcp__multica__submit"] });
});
