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

// Match historical stderr logs after the worker has stored them. Each frame
// must be fully covered by known progress or table fragments.
const ansiFormatting = new RegExp(String.fromCharCode(27) + "?\\[[0-9;]*[mK]", "g");
const trainingBar = /^(?:[\d.eE+GKM/\s-]+:\s*)?\d{1,3}%\|[^|]*\|\s*\d+\/\d+(?:\s*\[[^\]]*\])?/;
const trainingScanBar = /^(?:train|val):\s+Scanning\b.*?:\s*\d{1,3}%\|[^|]*\|\s*\d+\/\d+(?:\s*\[[^\]]*\])?/;
const validationHeader = /^Class\s+Images\s+Instances\s+Box\(P\s+R\s+mAP50\s+mAP50-95\)(\s+Mask\(P\s+R\s+mAP50\s+mAP50-95\))?:?\s*/;
const trainingTable = /^(Epoch\s+GPU_mem(\s+\w+_loss)+\s+Instances\s+Size|\S+\s+\d+\s+\d+(\s+[\d.eE+-]+){4,8}|[-=]{3,})/;
const trainingEpochRow = /^\d+\/\d+\s+\d+(?:\.\d+)?G(?:\s+[\d.eE+-]+){3}\s+\d+\s+\d+/;
const matplotlibFontWarning = /^.*UserWarning: Glyph \d+(?: \(\\N\{[^}]+\}\))? missing from font\(s\) [^:\r\n]+\.?$/i;
const matplotlibSaveFrame = /^\s*(?:plt|fig)\.savefig\([A-Za-z_]\w*,\s*dpi=\d+\)$/i;
const matplotlibCacheMkdirWarning = /^mkdir -p failed for path .*\/\.config\/matplotlib: \[errno 13\] permission denied: ['"].+['"]$/i;
const matplotlibCacheFallback = /^Matplotlib created a temporary cache directory at .+ because there was an issue with the default path \(.+\); it is highly recommended to set the MPLCONFIGDIR environment variable to a writable directory, in particular to speed up the import of Matplotlib and to better support multiprocessing\.$/i;
const trainingFatalError = /traceback|runtimeerror|valueerror|exception|fatal|cuda|oom|out of memory|i\/o error|cannot (open|read|write)|no such file or directory/i;
const trainingError = /error|exception|traceback|failed|fatal|cuda|oom|out of memory|permission denied|errno|i\/o error|cannot (open|read|write)|no such file or directory/i;

function isTrainingProgress(message: string) {
  const cleaned = message.replaceAll(ansiFormatting, "");
  if (isKnownNonFatalTrainingOutput(cleaned)) return true;
  if (trainingError.test(cleaned)) return false;
  const frames = cleaned.split("\r").map(frame => frame.trim()).filter(Boolean);
  return frames.length > 0 && frames.every(isTrainingProgressFrame);
}

function isKnownNonFatalTrainingOutput(message: string) {
  if (trainingFatalError.test(message)) return false;
  if (matplotlibCacheMkdirWarning.test(message)) return true;
  if (trainingError.test(message)) return false;
  return matplotlibFontWarning.test(message) || matplotlibCacheFallback.test(message) || matplotlibSaveFrame.test(message);
}

function isTrainingProgressFrame(input: string) {
  let frame = input;
  while (frame.length > 0) {
    frame = frame.trimStart();
    if (!frame) return true;
    let consumed = 0;
    for (const pattern of [trainingScanBar, validationHeader, trainingBar, trainingTable, trainingEpochRow]) {
      const match = pattern.exec(frame);
      if (match?.[0]) {
        consumed = match[0].length;
        break;
      }
    }
    if (consumed === 0) return false;
    frame = frame.slice(consumed);
  }
  return true;
}

export function displayLogLevel(line: TrainingLog) {
  return line.level === "error" && isTrainingProgress(line.message) ? "info" : line.level;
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
  return `[${line.sequence}] ${displayLogLevel(line)}${stage} ${line.message}`;
}

export function filterTrainingLogs(
  items: TrainingLog[],
  query: string,
  level: LogLevelFilter,
): TrainingLog[] {
  const trimmed = query.trim().toLowerCase();
  return items.filter(line => {
    if (level !== "all" && normalizeLogLevel(displayLogLevel(line)) !== level) return false;
    if (!trimmed) return true;
    return formatLogLine(line).toLowerCase().includes(trimmed);
  });
}

export function findFirstErrorLog(
  items: TrainingLog[],
  errorCode = "",
  errorMessage = "",
): TrainingLog | null {
  const byLevel = items.find(line => normalizeLogLevel(displayLogLevel(line)) === "error");
  if (byLevel) return byLevel;

  const code = errorCode.trim().toLowerCase();
  const message = errorMessage.trim().toLowerCase();
  if (code || message) {
    const byContext = items.find(line => {
      if (isTrainingProgress(line.message)) return false;
      const text = `${line.stage} ${line.message}`.toLowerCase();
      return (code && text.includes(code)) || (message && text.includes(message));
    });
    if (byContext) return byContext;
  }

  return items.find(line => !isTrainingProgress(line.message) && /\b(error|exception|traceback|failed|fatal)\b/i.test(line.message)) ?? null;
}
