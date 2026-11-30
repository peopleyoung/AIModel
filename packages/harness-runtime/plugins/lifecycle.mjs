export const name = "multica-runtime-lifecycle";
export const inject = ["sessions", "shellEnv", "sandboxPolicy", "tools"];

// This is a durability notification, not a second session store or executor.
export function apply(ctx, config = {}) {
  // Resume cannot retain a permission override from an earlier deployment.
  ctx.on("agent/created", ({ agent }) => {
    agent.session.append("sandbox/mode", { mode: ctx.sandboxPolicy.defaultMode });
    if (config.allowedTools) agent.ctx.tools.restrict({ allow: config.allowedTools });
  });
  ctx.shellEnv.register({
    name: "multica-task-credential",
    variables: { DSH_MULTICA_TOKEN: { description: "Task-scoped Multica business credential for the multica CLI." } },
    resolve: () => process.env.MULTICA_TOKEN ? { DSH_MULTICA_TOKEN: process.env.MULTICA_TOKEN } : {},
  });
  // The official registry accepts DSH_* keys only. Values remain in the parent
  // environment; configuration and tool descriptions carry no credentials.
  const names = config.shellEnvNames ?? [];
  if (names.length) {
    for (const key of names) {
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(key) || /^(DSH_|MULTICA_|NODE_OPTIONS$)/i.test(key)) {
        throw new Error("Invalid task business environment name");
      }
    }
    ctx.shellEnv.register({
      name: "multica-task-business-environment",
      variables: { DSH_MULTICA_ENV: { description: "JSON object of this agent's configured business environment. In Python use os.environ.update(json.loads(os.environ['DSH_MULTICA_ENV'])) before running a skill script. Never print its contents." } },
      resolve: () => ({ DSH_MULTICA_ENV: JSON.stringify(Object.fromEntries(names.filter(key => process.env[key] !== undefined).map(key => [key, process.env[key]]))) }),
    });
  }
  ctx.on("session/event", (session, event) => {
    if (event.type !== "turn/end") return;
    void ctx.sessions.flush(session).then(
      () => notify(session.id, event.seq, true),
      () => notify(session.id, event.seq, false),
    );
  });
}

function notify(sessionId, seq, committed) {
  process.stdout.write(JSON.stringify({
    jsonrpc: "2.0",
    method: "multica.session-flushed",
    params: { sessionId: String(sessionId), seq, committed },
  }) + "\n");
}
