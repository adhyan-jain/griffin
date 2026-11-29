"use client";

import * as React from "react";
import { useRouter } from "next/navigation";
import { Cpu, Laptop, Plus, Smartphone, Sparkles } from "lucide-react";
import { api, type BoardCard, type WorkforceBoard } from "@/lib/api";
import { createPoller } from "@/lib/poll";
import {
  formatElapsed,
  formatLeaseHolder,
  groupBoardColumns,
  waitingReasonLabel,
} from "@/lib/workforce-board";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorNote, PageContainer, PageHeader } from "@/components/page";
import { NewTaskDialog } from "@/components/new-task-dialog";
import { RiskBadge } from "@/components/risk-badge";
import { LiveConsole } from "@/components/live-console";

function LeaseBadge({ leasedBy }: { leasedBy?: string | null }) {
  const label = formatLeaseHolder(leasedBy);
  if (!label) return null;
  const Icon = label === "Laptop" ? Laptop : label === "Phone" ? Smartphone : Cpu;
  return (
    <Badge variant="outline" className="gap-1 px-2 py-0.5 text-[11px] font-normal">
      <Icon className="size-3 text-muted-foreground" />
      {label}
    </Badge>
  );
}

function QualityChip({ quality }: { quality?: BoardCard["quality"] }) {
  if (!quality) return null;
  const ok = quality.verdict === "OK";
  return (
    <Badge
      variant="outline"
      className={
        ok
          ? "border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-normal text-emerald-700 dark:text-emerald-300"
          : "border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300"
      }
    >
      <Sparkles className="mr-1 size-3" />
      {ok ? `OK ${(quality.score * 100).toFixed(0)}%` : `Review ${(quality.score * 100).toFixed(0)}%`}
    </Badge>
  );
}

function KanbanCard({
  card,
  isRunning,
  nowMs,
  onSelect,
}: {
  card: BoardCard;
  isRunning: boolean;
  nowMs: number;
  onSelect: (card: BoardCard) => void;
}) {
  const elapsed = formatElapsed(card.started_at, nowMs);
  const waitReason = waitingReasonLabel(card.status);

  return (
    <button
      type="button"
      onClick={() => onSelect(card)}
      data-testid={`board-card-${card.task_id}`}
      className="flex w-full flex-col gap-2.5 rounded-xl border bg-card p-3.5 text-left shadow-xs transition-colors hover:border-primary/40 hover:bg-accent/30 focus-visible:outline-2 focus-visible:outline-ring"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="flex items-center gap-2">
          {isRunning && (
            <span className="relative flex size-2.5 shrink-0" aria-label="Running">
              <span className="absolute inline-flex size-full animate-ping rounded-full bg-emerald-400 opacity-75" />
              <span className="relative inline-flex size-2.5 rounded-full bg-emerald-500" />
            </span>
          )}
          <span className="line-clamp-2 text-sm font-medium leading-snug">{card.title}</span>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-1.5">
        <Badge variant="secondary" className="px-2 py-0.5 text-[11px] font-normal">
          {card.manager}
        </Badge>
        {waitReason && (
          <Badge variant="outline" className="border-amber-500/40 px-2 py-0.5 text-[11px] font-normal text-amber-700 dark:text-amber-300">
            {waitReason}
          </Badge>
        )}
        <LeaseBadge leasedBy={card.leased_by} />
        {elapsed && isRunning && (
          <span className="ml-auto text-[11px] text-muted-foreground tabular-nums">{elapsed}</span>
        )}
      </div>

      {card.current_step && (
        <p className="line-clamp-2 rounded-md bg-muted/50 px-2 py-1 font-mono text-[11px] text-muted-foreground">
          {card.current_step}
        </p>
      )}

      <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
        <RiskBadge tier={card.risk} />
        <QualityChip quality={card.quality} />
      </div>
    </button>
  );
}

export default function WorkforcePage() {
  const router = useRouter();
  const [board, setBoard] = React.useState<WorkforceBoard | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  const [newTaskOpen, setNewTaskOpen] = React.useState(false);
  const [selectedCard, setSelectedCard] = React.useState<BoardCard | null>(null);
  const [nowMs, setNowMs] = React.useState(() => Date.now());

  React.useEffect(() => {
    const poller = createPoller({
      intervalMs: 3000,
      pauseWhenHidden: true,
      run: async (signal) => {
        try {
          const next = await api.getWorkforceBoard({ signal });
          setBoard(next);
          setError(null);
        } catch (e) {
          if ((e as { name?: string })?.name === "AbortError") return;
          setError(e instanceof Error ? e.message : "Could not load workforce board.");
          throw e;
        }
      },
    });
    poller.start();
    return () => poller.stop();
  }, []);

  // Keep elapsed timers fresh while any task is running.
  const hasRunning = (board?.columns.running.length ?? 0) > 0;
  React.useEffect(() => {
    if (!hasRunning) return;
    const id = setInterval(() => setNowMs(Date.now()), 1000);
    return () => clearInterval(id);
  }, [hasRunning]);

  // Keep the open LiveConsole card metadata synchronized with latest board polls.
  const activeCard = React.useMemo(() => {
    if (!selectedCard || !board) return selectedCard;
    for (const col of Object.values(board.columns)) {
      const updated = col.find((c) => c.task_id === selectedCard.task_id);
      if (updated) return updated;
    }
    return selectedCard;
  }, [selectedCard, board]);

  const columns = React.useMemo(() => groupBoardColumns(board), [board]);

  return (
    <PageContainer className="max-w-7xl">
      <PageHeader
        title="Workforce"
        description="Live Kanban board across EC2, laptop, and phone. Click any task to open its live console."
        actions={
          <Button onClick={() => setNewTaskOpen(true)} className="h-9">
            <Plus /> Give a task
          </Button>
        }
      />
      {error && <ErrorNote message={error} />}

      {board === null ? (
        <div className="grid gap-4 md:grid-cols-3 xl:grid-cols-5">
          {[0, 1, 2, 3, 4].map((i) => (
            <Skeleton key={i} className="h-80 rounded-xl" />
          ))}
        </div>
      ) : (
        <div className="grid gap-4 md:grid-cols-3 xl:grid-cols-5" data-testid="workforce-kanban">
          {columns.map(({ meta, cards }) => (
            <section
              key={meta.key}
              data-testid={`kanban-col-${meta.key}`}
              className="flex min-h-64 flex-col gap-3 rounded-xl border bg-muted/20 p-3"
            >
              <header className="flex items-center justify-between px-1">
                <h2 className="text-sm font-semibold">{meta.label}</h2>
                <Badge variant="secondary" className="px-2 py-0 text-xs tabular-nums">
                  {cards.length}
                </Badge>
              </header>

              {cards.length === 0 ? (
                <p className="py-8 text-center text-xs text-muted-foreground">{meta.emptyText}</p>
              ) : (
                <div className="flex flex-col gap-2.5">
                  {cards.map((card) => (
                    <KanbanCard
                      key={card.task_id}
                      card={card}
                      isRunning={meta.key === "running"}
                      nowMs={nowMs}
                      onSelect={setSelectedCard}
                    />
                  ))}
                </div>
              )}
            </section>
          ))}
        </div>
      )}

      <LiveConsole card={activeCard} onClose={() => setSelectedCard(null)} />

      <NewTaskDialog
        open={newTaskOpen}
        onOpenChange={setNewTaskOpen}
        defaultManager="JJ"
        onCreated={(t) => router.push(`/tasks/${t.id}`)}
      />
    </PageContainer>
  );
}
