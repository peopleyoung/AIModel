"use client";

import { useMemo, useState } from "react";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";

export interface PageProps {
  page: number;
  size: number;
  pages: number;
  total?: number;
  busy?: boolean;
  onPage: (page: number) => void;
  onSize: (size: number) => void;
}

export function Pagination({ page, size, pages, total, busy, onPage, onSize }: PageProps) {
  const { t } = useT("common");
  const start = Math.max(1, Math.min(page - 2, pages - 4));
  const numbers = Array.from({ length: Math.min(pages, 5) }, (_, i) => start + i);
  // The desktop launcher includes a label. Compact panels clear it below the controls.
  return <nav aria-label={t($ => $.pagination.label)} className="@container/pagination min-w-0 shrink-0 border-t bg-background text-caption tabular-nums">
    <div className="flex flex-wrap items-center justify-center gap-1 px-2 py-2 max-md:pe-chat-launcher md:@min-[26rem]/pagination:pe-[calc(var(--chat-launcher-clearance)+9rem)] md:@max-[26rem]/pagination:pb-chat-launcher">
      <span aria-live="polite" className="mr-auto min-w-0 text-muted-foreground">
        {t($ => $.pagination.page, { page })}{total !== undefined && " · " + t($ => $.pagination.total, { total })}
      </span>
      <div className="flex max-w-full flex-wrap items-center justify-center gap-0.5">
        <Button size="sm" variant="ghost" aria-label={t($ => $.pagination.previous)} disabled={busy || page <= 1} onClick={() => onPage(page - 1)}><ChevronLeft /></Button>
        {numbers.map(n => <Button key={n} size="sm" className="min-w-6 px-1" variant={page === n ? "secondary" : "ghost"}
          disabled={busy} aria-current={page === n ? "page" : undefined} aria-label={t($ => $.pagination.page, { page: n })} onClick={() => onPage(n)}>{n}</Button>)}
        <Button size="sm" variant="ghost" aria-label={t($ => $.pagination.next)} disabled={busy || page >= pages} onClick={() => onPage(page + 1)}><ChevronRight /></Button>
      </div>
      <select aria-label={t($ => $.pagination.size)} className="max-w-full rounded-md border bg-background p-1" value={size} onChange={e => onSize(Number(e.target.value))}>
        {[10,20,50].map(value => <option key={value} value={value}>{t($ => $.pagination.per_page, { size: value })}</option>)}
      </select>
    </div>
  </nav>;
}

export function usePage(total: number, scope = "") {
  const [state, set] = useState({ scope, page: 1, size: 10 });
  const { size } = state;
  const pages = Math.max(1, Math.ceil(total / size));
  const page = state.scope === scope ? Math.min(pages, state.page) : 1;
  if (page !== state.page || scope !== state.scope) set({ scope, page, size });
  const offset = (page - 1) * size;
  return { offset, size, page, controls: <Pagination page={page} size={size} pages={pages} total={total}
    onPage={page => set({ scope, page, size })} onSize={size => set({ scope, page: 1, size })} /> };
}

export function usePagedRows<T>(rows: readonly T[], scope = "") {
  const pagination = usePage(rows.length, scope);
  const { offset, size } = pagination;
  const items = useMemo(() => rows.slice(offset, offset + size), [rows, offset, size]);
  return { ...pagination, items };
}

// Keep previously visited starts for random access. If a refetch changes the
// next cursor, discard the stale tail before allowing forward navigation.
export function useCursorPage(scope: string, first = "") {
  const [state, set] = useState({ scope, size: 10, index: 0, starts: [first] });
  const { size } = state;
  const current = scope === state.scope ? state : { scope, size, index: 0, starts: [first] };
  if (current !== state) set(current);
  const { index, starts } = current;
  function controls(next?: string | null, busy = false) {
    const history = starts.slice(0, index + 1);
    const pages = busy || next === starts[index + 1] ? starts :
      next && !history.includes(next) ? [...history, next] : history;
    return <Pagination page={index + 1} size={size} pages={pages.length} busy={busy}
      onPage={page => set({scope, size, starts: pages, index: page - 1})}
      onSize={size => set({scope, size, starts: [first], index: 0})} />;
  }
  return { previous: starts[index - 1] || undefined, cursor: starts[index] || undefined, size, controls, index };
}

// Some surfaces already cache multiple cursor pages for selection and live
// updates. Only request another cursor on demand and render one window.
export interface PageTail {
  hasMore?: boolean;
  busy?: boolean;
  failed?: boolean;
  load?: () => void;
}

export interface WindowPosition {
  page: number;
  size: number;
  // Short server pages can occur after filtering. Remember their boundaries.
  breaks: number[];
}

export function pageWindow(count: number, state: WindowPosition | undefined, tail: PageTail,
  change: (next: WindowPosition) => void) {
  const { size, breaks, page: requested } = state ?? { size: 10, breaks: [], page: 1 };
  const starts = [0];
  for (const end of [...breaks.filter(n => n < count), count]) {
    for (let start = starts[starts.length - 1]! + size; start < end; start += size) starts.push(start);
    if (end < count && end > 0) starts.push(end);
  }
  const page = Math.min(requested, starts.length);
  const offset = starts[page - 1]!;
  const end = starts[page] ?? count;
  const pagination: PageProps = {
    page, size, pages: starts.length + Number(!!tail.hasMore),
    total: tail.hasMore ? undefined : count,
    busy: tail.busy && requested > starts.length,
    onPage(next) {
      const load = next > starts.length;
      change({ page: next, size, breaks: load && count > offset && count - offset < size
        ? [...breaks.filter(n => n < count), count] : breaks });
      if (load) tail.load?.();
    },
    onSize: size => change({ size, page: 1, breaks: [] }),
  };
  return { offset, end, pagination };
}

export function useWindowPage<T>(rows: readonly T[], scope: string, tail: PageTail = {}) {
  const [state, set] = useState<{ scope: string; position?: WindowPosition }>({ scope });
  if (scope !== state.scope) set({ scope });
  const { offset, end, pagination } = pageWindow(rows.length, state.scope === scope ? state.position : undefined,
    tail, position => set({ scope, position }));
  const items = useMemo(() => rows.slice(offset, end), [rows, offset, end]);
  return { items, controls: <Pagination {...pagination} /> };
}
