"use client";

import { displayText } from "../common/display-text";
import { useEffect, useMemo, useRef, useState } from "react";
import { Check, Copy, Search } from "lucide-react";
import type { TrainingLog } from "@multica/core/api/training-schemas";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { trainingStage } from "./training-display";
import { useT } from "../i18n";
import {
  displayLogLevel,
  filterTrainingLogs,
  findFirstErrorLog,
  formatLogLine,
  normalizeLogLevel,
  sliceRetainedLogs,
  type LogLevelFilter,
} from "./training-logs-helper";

type LogsTabProps = {
  logs: TrainingLog[];
  isLoading?: boolean;
  serverTruncated?: boolean;
  errorCode?: string;
  errorMessage?: string;
  focusErrorToken: number;
  onErrorFocusHandled?: () => void;
};

const LOG_LEVEL_FILTERS: ReadonlySet<string> = new Set<LogLevelFilter>([
  "all",
  "error",
  "warning",
  "info",
  "debug",
]);

function isLogLevelFilter(value: string): value is LogLevelFilter {
  return LOG_LEVEL_FILTERS.has(value);
}

const selectStyle =
  "h-9 min-w-0 rounded-md border bg-background px-2 text-label focus-visible:ring-2 focus-visible:ring-ring";

export function TrainingJobLogsTab({
  logs,
  isLoading = false,
  serverTruncated = false,
  errorCode = "",
  errorMessage = "",
  focusErrorToken,
  onErrorFocusHandled,
}: LogsTabProps) {
  const { t } = useT("training");
  const [query, setQuery] = useState("");
  const [level, setLevel] = useState<LogLevelFilter>("all");
  const [copyState, setCopyState] = useState<"idle" | "copied" | "failed">("idle");
  const [highlightedSeq, setHighlightedSeq] = useState<number | null>(null);
  const [errorNotFound, setErrorNotFound] = useState(false);
  const handledTokenRef = useRef(0);
  const lineRefs = useRef<Map<number, HTMLDivElement>>(new Map());

  const { items, truncated } = useMemo(
    () => sliceRetainedLogs(logs, serverTruncated),
    [logs, serverTruncated],
  );

  const retainedLogs = useMemo(
    () => items.map(line => ({ ...line, level: displayLogLevel(line), stage: trainingStage(t, line.stage) })),
    [items, t],
  );
  const filteredLogs = useMemo(
    () => filterTrainingLogs(retainedLogs, query, level),
    [retainedLogs, query, level],
  );

  // When triggered from failure diagnosis, wait for logs to finish loading, clear blocking filters, and focus the first matching error line.
  useEffect(() => {
    if (!focusErrorToken) {
      handledTokenRef.current = 0;
      return;
    }
    if (isLoading || focusErrorToken === handledTokenRef.current) return;
    handledTokenRef.current = focusErrorToken;
    const match = findFirstErrorLog(retainedLogs, errorCode, errorMessage);
    if (!match) {
      setHighlightedSeq(null);
      setErrorNotFound(true);
    } else {
      setErrorNotFound(false);
      setQuery("");
      setLevel("all");
      setHighlightedSeq(match.sequence);
    }
    onErrorFocusHandled?.();
  }, [focusErrorToken, isLoading, retainedLogs, errorCode, errorMessage, onErrorFocusHandled]);

  useEffect(() => {
    if (highlightedSeq === null) return;
    const element = lineRefs.current.get(highlightedSeq);
    if (!element) return;
    element.scrollIntoView?.({ block: "center" });
    element.focus();
  }, [highlightedSeq, filteredLogs]);

  const handleCopy = async () => {
    const text = filteredLogs.map(formatLogLine).join("\n");
    try {
      await navigator.clipboard.writeText(text);
      setCopyState("copied");
    } catch {
      setCopyState("failed");
    }
  };

  const hasFilter = query.trim().length > 0 || level !== "all";

  return (
    <section className="space-y-3" aria-label={t($ => $.logs)}>
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-0 flex-1 basis-56">
          <Search
            aria-hidden
            className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
          />
          <Input
            type="search"
            className="pl-9"
            aria-label={t($ => $.log_viewer.search)}
            placeholder={t($ => $.log_viewer.search)}
            value={query}
            onChange={event => {
              setQuery(event.target.value);
              setCopyState("idle");
            }}
          />
        </div>
        <select
          className={selectStyle}
          aria-label={t($ => $.log_viewer.level)}
          value={level}
          onChange={event => {
            const next = event.target.value;
            if (isLogLevelFilter(next)) {
              setLevel(next);
              setCopyState("idle");
            }
          }}
        >
          <option value="all">{t($ => $.log_viewer.level_all)}</option>
          <option value="error">{t($ => $.log_viewer.level_error)}</option>
          <option value="warning">{t($ => $.log_viewer.level_warning)}</option>
          <option value="info">{t($ => $.log_viewer.level_info)}</option>
          <option value="debug">{t($ => $.log_viewer.level_debug)}</option>
        </select>
        {hasFilter && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => {
              setQuery("");
              setLevel("all");
              setCopyState("idle");
            }}
          >
            {t($ => $.center.clear)}
          </Button>
        )}
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={filteredLogs.length === 0}
          onClick={() => void handleCopy()}
        >
          {copyState === "copied" ? <Check aria-hidden className="size-4" /> : <Copy aria-hidden className="size-4" />}
          {copyState === "copied" ? t($ => $.copied) : t($ => $.log_viewer.copy)}
        </Button>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 text-caption text-muted-foreground">
        <p role="status">
          {truncated ? t($ => $.log_viewer.truncated_note) : t($ => $.log_viewer.retention_note)}
        </p>
        <span className="tabular-nums">
          {t($ => $.log_viewer.count, { shown: filteredLogs.length, total: retainedLogs.length })}
        </span>
      </div>

      {copyState === "failed" && (
        <p role="alert" className="text-caption text-destructive">
          {t($ => $.log_viewer.copy_failed)}
        </p>
      )}
      {errorNotFound && (
        <p role="status" className="text-caption text-muted-foreground">
          {t($ => $.log_viewer.error_not_found)}
        </p>
      )}

      {retainedLogs.length === 0 ? (
        <p role="status" className="rounded-md border border-dashed p-6 text-center text-caption text-muted-foreground">
          {t($ => $.log_viewer.empty)}
        </p>
      ) : filteredLogs.length === 0 ? (
        <p role="status" className="rounded-md border border-dashed p-6 text-center text-caption text-muted-foreground">
          {t($ => $.log_viewer.no_matches)}
        </p>
      ) : (
        <div className="max-h-96 overflow-auto rounded-md border bg-muted/40 p-2 font-mono text-caption">
          <pre className="m-0 whitespace-pre-wrap break-words">
            {filteredLogs.map(line => {
              const normalized = normalizeLogLevel(line.level);
              const isHighlighted = highlightedSeq === line.sequence;
              return (
                <div
                  key={line.sequence}
                  ref={node => {
                    if (node) lineRefs.current.set(line.sequence, node);
                    else lineRefs.current.delete(line.sequence);
                  }}
                  tabIndex={-1}
                  data-log-sequence={line.sequence}
                  data-log-level={normalized}
                  className={`rounded px-2 py-0.5 outline-none focus-visible:ring-2 focus-visible:ring-ring ${
                    isHighlighted
                      ? "bg-destructive/15 ring-1 ring-destructive"
                      : normalized === "error"
                        ? "text-destructive"
                        : ""
                  }`}
                >
                  {displayText(formatLogLine(line))}
                </div>
              );
            })}
          </pre>
        </div>
      )}
    </section>
  );
}
