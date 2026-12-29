import type { TrainingLog } from "@multica/core/api/training-schemas";

export const TRAINING_LOG_RETAIN_LIMIT = 2000;

export type NormalizedLogLevel = "debug" | "info" | "warning" | "error";
export type LogLevelFilter = "all" | NormalizedLogLevel;

export function normalizeLogLevel(level: string): NormalizedLogLevel {
  const lowered = level.trim().toLowerCase();
  if (lowered === "error") return "error";
  if (lowered === "warn" || lowered === "warning") return "warning";
  if (lowered === "debug") return "debug";
  return "info";
}

export function sliceRetainedLogs(
  items: TrainingLog[],
  serverTruncated = false,
): { items: TrainingLog[]; truncated: boolean } {
  const retained = items.length > TRAINING_LOG_RETAIN_LIMIT
    ? items.slice(-TRAINING_LOG_RETAIN_LIMIT)
    : items;
  return {
    items: retained,
    truncated: Boolean(serverTruncated) || items.length > TRAINING_LOG_RETAIN_LIMIT,
  };
}

export function formatLogLine(line: TrainingLog): string {
  const stage = line.stage ? ` ${line.stage}` : "";
  return `[${line.sequence}] ${line.level}${stage} ${line.message}`;
}

export function filterTrainingLogs(
  items: TrainingLog[],
  query: string,
  level: LogLevelFilter,
): TrainingLog[] {
  const trimmed = query.trim().toLowerCase();
  return items.filter(line => {
    if (level !== "all" && normalizeLogLevel(line.level) !== level) return false;
    if (!trimmed) return true;
    const haystack = `[${line.sequence}] ${line.level} ${line.stage} ${line.message}`.toLowerCase();
    return haystack.includes(trimmed);
  });
}

export function findFirstErrorLog(
  items: TrainingLog[],
  errorCode = "",
  errorMessage = "",
): TrainingLog | null {
  const byLevel = items.find(line => normalizeLogLevel(line.level) === "error");
  if (byLevel) return byLevel;

  const code = errorCode.trim().toLowerCase();
  const message = errorMessage.trim().toLowerCase();
  if (code || message) {
    const byContext = items.find(line => {
      const text = `${line.stage} ${line.message}`.toLowerCase();
      return (code && text.includes(code)) || (message && text.includes(message));
    });
    if (byContext) return byContext;
  }

  return items.find(line => /\b(error|exception|traceback|failed|fatal)\b/i.test(line.message)) ?? null;
}
