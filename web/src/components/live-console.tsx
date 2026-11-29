"use client";

import * as React from "react";
import Link from "next/link";
import { ArrowDown, ChevronDown, ChevronRight, ExternalLink, Pause, Terminal, Wrench } from "lucide-react";
import { api, type BoardCard, type TaskEvent } from "@/lib/api";
import { formatElapsed, formatLeaseHolder } from "@/lib/workforce-board";
import { RiskBadge } from "@/components/risk-badge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { cn } from "@/lib/utils";

export interface LiveConsoleProps {
  card: BoardCard | null;
  onClose: () => void;
}

const TERMINAL_STATUSES = new Set(["COMPLETED", "FAILED", "CANCELLED"]);

function eventText(ev: TaskEvent): string {
  if (ev.payload) {
    for (const k of ["text", "line", "message", "output", "step", "name"]) {
      const v = ev.payload[k];
      if (typeof v === "string" && v.length > 0) return v;
    }
  }
  if (ev.message) return ev.message;
  if (ev.payload && Object.keys(ev.payload).length > 0) {
    return JSON.stringify(ev.payload);
  }
  return ev.kind ?? ev.event_type ?? "";
}

function formatTime(iso: string): string {
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return "";
  return new Date(ms).toLocaleTimeString([], { hour12: false, hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function formatStepDuration(startIso?: string, endIso?: string): string | null {
  if (!startIso || !endIso) return null;
  const start = Date.parse(startIso);
  const end = Date.parse(endIso);
  if (Number.isNaN(start) || Number.isNaN(end) || end < start) return null;
  const ms = end - start;
  if (ms < 1000) return `${ms}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

function ToolCallRow({ ev }: { ev: TaskEvent }) {
  const [open, setOpen] = React.useState(false);
  const payload = ev.payload ?? {};
  const toolName =
    (typeof payload.tool === "string" && payload.tool) ||
    (typeof payload.name === "string" && payload.name) ||
    (ev.kind === "tool_result" ? "tool_result" : "tool_call");
  const isResult = ev.kind === "tool_result";
  const detail = isResult ? payload.result ?? payload.output ?? payload : payload.args ?? payload.arguments ?? payload;

  return (
    <div className="rounded-md border border-border/60 bg-muted/30 px-2.5 py-1.5 text-xs" data-testid="tool-call-row">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="flex w-full items-center gap-1.5 text-left font-medium text-foreground/90 hover:text-foreground"
      >
        {open ? <ChevronDown className="size-3.5 shrink-0" /> : <ChevronRight className="size-3.5 shrink-0" />}
        <Wrench className="size-3 shrink-0 text-muted-foreground" />
        <span className="font-mono">{toolName}</span>
        <Badge variant="outline" className="ml-auto px-1.5 py-0 text-[10px] font-normal">
          {isResult ? "result" : "call"}
        </Badge>
        <span className="text-[10px] text-muted-foreground tabular-nums">{formatTime(ev.created_at)}</span>
      </button>
      {open && (
        <pre className="mt-2 overflow-x-auto rounded bg-background/80 p-2 font-mono text-[11px] leading-relaxed text-muted-foreground">
          {JSON.stringify(detail, null, 2)}
        </pre>
      )}
    </div>
  );
}

export function LiveConsole({ card, onClose }: LiveConsoleProps) {
  const [events, setEvents] = React.useState<TaskEvent[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [autoScroll, setAutoScroll] = React.useState(true);
  const scrollRef = React.useRef<HTMLDivElement | null>(null);

  const taskId = card?.task_id ?? null;
  const status = card?.status ?? "";

  React.useEffect(() => {
    if (!taskId) {
      setEvents([]);
      setError(null);
      return;
    }

    let cancelled = false;
    const controller = new AbortController();
    let afterSeq = 0;

    setEvents([]);
    setError(null);
    setAutoScroll(true);
    setLoading(true);

    async function pollLoop() {
      let first = true;
      while (!cancelled && !controller.signal.aborted) {
        try {
          const wait = first ? 0 : 20;
          const res = await api.streamTaskEvents(taskId!, afterSeq, wait, { signal: controller.signal });
          if (cancelled) return;
          first = false;
          setLoading(false);
          setError(null);

          if (Array.isArray(res.events) && res.events.length > 0) {
            setEvents((prev) => {
              const seen = new Set(prev.map((e) => e.seq ?? e.id));
              const fresh = res.events.filter((e) => !seen.has(e.seq ?? e.id));
              return fresh.length > 0 ? [...prev, ...fresh] : prev;
            });
          }
          if (typeof res.next === "number" && res.next > afterSeq) {
            afterSeq = res.next;
          }

          if (TERMINAL_STATUSES.has(status) && (!res.events || res.events.length === 0)) {
            return;
          }
        } catch (err) {
          if (cancelled || controller.signal.aborted) return;
          if ((err as { name?: string })?.name === "AbortError") return;
          setLoading(false);
          setError(err instanceof Error ? err.message : "Failed to stream task events");
          await new Promise((r) => setTimeout(r, 2000));
        }
      }
    }

    void pollLoop();

    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [taskId, status]);

  React.useEffect(() => {
    if (!autoScroll) return;
    const el = scrollRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [events, autoScroll]);

  const handleScroll = () => {
    const el = scrollRef.current;
    if (!el) return;
    const distanceFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    const nearBottom = distanceFromBottom <= 24;
    if (nearBottom !== autoScroll) {
      setAutoScroll(nearBottom);
    }
  };

  // Track step_start timestamps for computing step_end durations.
  const stepStartTimes = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const ev of events) {
      if (ev.kind === "step_start") {
        const name = eventText(ev);
        if (name) map.set(name, ev.created_at);
      }
    }
    return map;
  }, [events]);

  const leaseLabel = formatLeaseHolder(card?.leased_by);
  const elapsed = formatElapsed(card?.started_at);

  return (
    <Sheet open={card !== null} onOpenChange={(open) => !open && onClose()}>
      <SheetContent side="right" className="flex w-full flex-col gap-0 p-0 sm:max-w-xl">
        {card && (
          <>
            <SheetHeader className="border-b px-5 py-4 pr-12">
              <div className="flex flex-wrap items-center gap-2">
                <Badge variant="secondary" className="font-normal">
                  {card.manager}
                </Badge>
                <Badge variant="outline" className="font-mono text-[11px]">
                  {card.status}
                </Badge>
                {leaseLabel && (
                  <Badge variant="outline" className="font-normal">
                    {leaseLabel}
                  </Badge>
                )}
                {elapsed && (
                  <span className="text-xs text-muted-foreground tabular-nums">{elapsed}</span>
                )}
                <RiskBadge tier={card.risk} />
              </div>
              <SheetTitle className="mt-1.5 text-base leading-snug">{card.title}</SheetTitle>
              <SheetDescription className="flex items-center justify-between gap-2 text-xs">
                <span className="truncate">
                  {card.current_step ? `Current step: ${card.current_step}` : "Live execution console"}
                </span>
                <Link
                  href={`/tasks/${card.task_id}`}
                  className="inline-flex shrink-0 items-center gap-1 text-primary hover:underline"
                >
                  Open task <ExternalLink className="size-3" />
                </Link>
              </SheetDescription>
            </SheetHeader>

            <div className="flex items-center justify-between border-b bg-muted/30 px-5 py-2 text-xs text-muted-foreground">
              <span className="inline-flex items-center gap-1.5 font-medium">
                <Terminal className="size-3.5" /> Console stream
              </span>
              {!autoScroll && (
                <Button
                  type="button"
                  size="sm"
                  variant="secondary"
                  className="h-6 gap-1 px-2 text-xs"
                  onClick={() => {
                    setAutoScroll(true);
                    if (scrollRef.current) {
                      scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
                    }
                  }}
                >
                  <ArrowDown className="size-3" /> Resume auto-scroll
                </Button>
              )}
              {autoScroll && events.length > 0 && !TERMINAL_STATUSES.has(card.status) && (
                <span className="inline-flex items-center gap-1.5 text-[11px]">
                  <span className="size-1.5 animate-pulse rounded-full bg-emerald-500" />
                  Following
                </span>
              )}
              {!autoScroll && (
                <span className="sr-only">
                  <Pause className="size-3" /> Auto-scroll paused
                </span>
              )}
            </div>

            <div
              ref={scrollRef}
              onScroll={handleScroll}
              data-testid="live-console-scroll"
              className="flex-1 space-y-2 overflow-y-auto bg-zinc-950/95 p-4 font-mono text-xs text-zinc-100 dark:bg-zinc-950"
            >
              {loading && events.length === 0 && (
                <div className="text-zinc-400">Connecting to task stream...</div>
              )}
              {error && (
                <div className="rounded border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-rose-300">
                  {error}
                </div>
              )}
              {!loading && !error && events.length === 0 && (
                <div className="text-zinc-500">No events recorded yet.</div>
              )}

              {events.map((ev) => {
                const key = ev.seq ?? ev.id;
                const kind = ev.kind ?? ev.event_type ?? "note";

                if (kind === "tool_call" || kind === "tool_result") {
                  return <ToolCallRow key={key} ev={ev} />;
                }

                if (kind === "step_start" || kind === "step_end") {
                  const label = eventText(ev);
                  const dur =
                    kind === "step_end" ? formatStepDuration(stepStartTimes.get(label), ev.created_at) : null;
                  return (
                    <div
                      key={key}
                      className="flex items-center justify-between gap-2 rounded border border-zinc-800 bg-zinc-900/80 px-2.5 py-1 text-[11px] text-zinc-300"
                    >
                      <span>
                        <span className={kind === "step_start" ? "text-sky-400" : "text-emerald-400"}>
                          {kind === "step_start" ? "▶" : "✓"}
                        </span>{" "}
                        {label}
                      </span>
                      <span className="shrink-0 text-zinc-500 tabular-nums">
                        {dur ? `${dur} · ` : ""}
                        {formatTime(ev.created_at)}
                      </span>
                    </div>
                  );
                }

                const isErr = kind === "stderr";
                return (
                  <div
                    key={key}
                    className={cn(
                      "flex gap-2 whitespace-pre-wrap break-words leading-relaxed",
                      isErr ? "text-rose-400" : "text-zinc-200"
                    )}
                  >
                    <span className="shrink-0 select-none text-zinc-500 tabular-nums">
                      {formatTime(ev.created_at)}
                    </span>
                    <span>{eventText(ev)}</span>
                  </div>
                );
              })}
            </div>
          </>
        )}
      </SheetContent>
    </Sheet>
  );
}
