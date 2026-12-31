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

// Match historical stderr logs with the same strict grammar as the worker parser.
const ansiFormatting = new RegExp(String.fromCharCode(27) + "?\\[[0-9;]*[mK]", "g");
const trainingError = /(error|exception|traceback|failed|fatal|cuda|oom|out of memory|permission denied|errno|i\/o error|cannot (open|read|write)|no such file or directory|killed|segfault|segmentation fault|aborted)/i;

const trainingClock = String.raw`(?:[0-9]+:)?[0-9]+:[0-9]{2}`;
const trainingRate = String.raw`(?:\?it/s|[0-9]+(?:\.[0-9]+)?(?:it/s|s/it))`;
const trainingTime = String.raw`(?: ?\[${trainingClock}(?:<(?:\?|${trainingClock}))?(?:, ?${trainingRate})?\])?`;
const barPattern = String.raw`(?:100|[0-9]{1,2})%\|[ #=█▏▎▍▌▋▊▉-]+\| ?[0-9]+/[0-9]+` + trainingTime;
const scanPrefix = String.raw`(?:train|val): Scanning (?:<view>)?/[A-Za-z0-9_./-]+\.\.\.:? (?:[0-9]+ images, [0-9]+ backgrounds, [0-9]+ corrupt: )?`;
const fontFamily = String.raw`(?:DejaVu Sans(?: Mono)?|DejaVu Serif|Arial|Liberation (?:Sans|Serif|Mono)|Noto Sans(?: CJK (?:SC|JP))?|Noto Serif CJK SC)`;
const bareTrainingBar = new RegExp("^" + barPattern);
const trainingBar = new RegExp(String.raw`^(?:[0-9]+: ?)?` + barPattern);
const trainingScanBar = new RegExp("^" + scanPrefix + barPattern);
const validationHeader = /^Class Images Instances Box\(P R mAP50 mAP50-95\)(?: (?:Mask|Pose)\(P R mAP50 mAP50-95\))?:?/;
const trainingTableHeader = /^Epoch GPU_mem(?: [A-Za-z0-9_]+_loss)+ Instances Size(?: metrics\/[A-Za-z0-9_/.()-]+)*/;
const trainingDivider = /^[-=]{3,}/;
const trainingMetricLabel = /^[A-Za-z][A-Za-z0-9_.-]*$/;
const trainingPath = /^\/[A-Za-z0-9_./-]+$/;
const matplotlibFontWarning = new RegExp(String.raw`^(?:/[A-Za-z0-9_./-]+\.py:[0-9]+: )?UserWarning: Glyph [0-9]+(?: \(\\N\{[A-Z0-9 -]+\}\))? missing from font\(s\) ${fontFamily}\.?$`);
const matplotlibFindFont = new RegExp(String.raw`^findfont: Font family '${fontFamily}' not found\.$`);
const matplotlibSaveFrame = /^(?:plt|fig)\.savefig\([A-Za-z_][A-Za-z0-9_]*, ?dpi=[0-9]+\)$/;

type Token = { value: string; end: number };

function tokenAt(value: string, position: number): Token {
  if (value[position] === " ") position += 1;
  const space = value.indexOf(" ", position);
  const end = space < 0 ? value.length : space;
  return { value: value.slice(position, end), end };
}

function digits(value: string) {
  return value.length > 0 && /^[0-9]+$/.test(value);
}

function numberToken(value: string) {
  return /^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$/.test(value);
}

function fraction(value: string) {
  const parts = value.split("/");
  return parts.length === 2 && digits(parts[0]!) && digits(parts[1]!);
}

function memoryToken(value: string) {
  return value.endsWith("G") && numberToken(value.slice(0, -1));
}

// Never search ahead for a bar. Any unrecognized fragment keeps the whole line at error.
function parseTrainingFrame(frame: string): boolean {
  while (frame.length) {
    let end = 0;
    for (const pattern of [trainingScanBar, validationHeader, trainingTableHeader, trainingDivider, trainingBar]) {
      const match = pattern.exec(frame);
      if (match) {
        end = match[0].length;
        break;
      }
    }
    end ||= parseEpochPrefix(frame) || parseMetricRow(frame);
    if (!end) return false;
    frame = frame.slice(frame[end] === " " ? end + 1 : end);
  }
  return true;
}

// Detection, segmentation and pose have 3–5 losses, then integer instances and size.
function parseEpochPrefix(value: string): number {
  const epoch = tokenAt(value, 0);
  if (!fraction(epoch.value)) return 0;
  const memory = tokenAt(value, epoch.end);
  if (!memoryToken(memory.value)) return 0;
  let end = memory.end;
  let previousInteger = false;
  const validColumns: number[] = [];
  let count = 0;
  while (true) {
    const token = tokenAt(value, end);
    const number = token.value.replace(/:$/, "");
    if (!numberToken(number)) break;
    count += 1;
    const integer = digits(number);
    if (count >= 5 && count <= 7 && previousInteger && integer) validColumns.push(count);
    if (number !== token.value) {
      if (!validColumns.includes(count)) return 0;
      const bar = bareTrainingBar.exec(value.slice(token.end + 1));
      return bar ? token.end + 1 + bar[0].length : 0;
    }
    previousInteger = integer;
    end = token.end;
  }
  return validColumns.some(columns => [0, 4, 8].includes(count - columns)) ? end : 0;
}

function parseMetricRow(value: string): number {
  const label = tokenAt(value, 0);
  if (!trainingMetricLabel.test(label.value)) return 0;
  const images = tokenAt(value, label.end);
  const instances = tokenAt(value, images.end);
  if (!digits(images.value) || !digits(instances.value)) return 0;
  let end = instances.end;
  let count = 0;
  while (true) {
    const token = tokenAt(value, end);
    if (!numberToken(token.value)) break;
    count += 1;
    end = token.end;
  }
  return count === 4 || count === 8 ? end : 0;
}

function isBenignTrainingWarning(frame: string) {
  return matplotlibFontWarning.test(frame) || matplotlibFindFont.test(frame)
    || matplotlibSaveFrame.test(frame) || isCacheFallback(frame);
}

function isCacheMkdirWarning(frame: string) {
  const prefix = "mkdir -p failed for path ";
  const marker = "/.config/matplotlib: [Errno 13] Permission denied: '";
  if (!frame.startsWith(prefix)) return false;
  const rest = frame.slice(prefix.length);
  const markerAt = rest.indexOf(marker);
  if (markerAt < 1) return false;
  const configuredPath = rest.slice(0, markerAt);
  if (!trainingPath.test(configuredPath) || trainingError.test(configuredPath)) return false;
  const quotedRoot = rest.slice(markerAt + marker.length);
  return quotedRoot === configuredPath + "'";
}

function isCacheFallback(frame: string) {
  const prefix = "Matplotlib created a temporary cache directory at ";
  const middle = " because there was an issue with the default path (";
  const suffix = "); it is highly recommended to set the MPLCONFIGDIR environment variable to a writable directory, in particular to speed up the import of Matplotlib and to better support multiprocessing.";
  if (!frame.startsWith(prefix) || !frame.endsWith(suffix)) return false;
  const rest = frame.slice(prefix.length, -suffix.length);
  const middleAt = rest.indexOf(middle);
  if (middleAt < 1) return false;
  return trainingPath.test(rest.slice(0, middleAt)) && trainingPath.test(rest.slice(middleAt + middle.length));
}

function isTrainingProgress(message: string) {
  const cleaned = message.replaceAll(ansiFormatting, "");
  let seen = false;
  for (const rawFrame of cleaned.split("\r")) {
    const frame = rawFrame.replace(/[ \t\n]+/g, " ").replace(/^ | $/g, "");
    if (!frame) continue;
    seen = true;
    // Only the exact cache warning may contain "failed", "Errno" and "Permission denied".
    if (isCacheMkdirWarning(frame)) continue;
    if (digits(frame) || trainingError.test(frame)) return false;
    if (!isBenignTrainingWarning(frame) && !parseTrainingFrame(frame)) return false;
  }
  return seen;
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
