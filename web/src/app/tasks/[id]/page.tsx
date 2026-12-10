"use client";

import { use, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { ChevronLeft, Download, FileText, Loader2, Play, RotateCw, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { api, type Artifact, type Task, type TaskAttempt, type TaskEvent } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { PriorityBadge, RiskBadge, StatusBadge, isDone } from "@/components/StatusBadge";
import { EmptyState, ErrorNote, PageContainer, formatBytes, timeAgo } from "@/components/page";
import { ResponsiveDialog } from "@/components/responsive-dialog";
import { TaskRow } from "@/components/task-row";
import { Kinetic } from "@/components/fx/kinetic";
import { ResultView } from "@/components/result-view";
import { Thread } from "@/components/thread";
import { isEmptyAnswerFailure } from "@/lib/result-text";
import { deriveNow } from "@/lib/task-now";
import { capabilityLabel, displayWorker, requiredCapabilities, waitingForDevice } from "@/lib/hosts";
import { usePolling } from "@/lib/use-polling";
import { canDelete, canResume, canRunAgain, isPlan, runAgain } from "@/lib/task-actions";

/**
 * Refresh cadence follows what the task is doing. Terminal tasks are not polled at all. A task that is
 * only waiting (queued, retrying, awaiting approval) cannot change on its own faster than the worker
 * picks it up, so it is polled slowly: every request is billed API Gateway + Lambda + DB time.
 */
const BUSY = new Set(["RUNNING", "VERIFYING"]);
const summaryEvery = (status?: string) => (status && BUSY.has(status) ? 5000 : 20000);
const detailEvery = (status?: string) => (status && BUSY.has(status) ? 15000 : 40000);

const hasJSON = (v: unknown) => v != null && !(typeof v === "object" && Object.keys(v as object).length === 0);

const outcomeLabel: Record<NonNullable<Task["outcome"]>, string> = {
  verified: "Verified result",
  confirmed_empty: "Confirmed empty",
  partial: "Partial result",
  blocked: "Blocked",
  failed: "Failed",
  externally_unknown: "External action unconfirmed",
};

const waitingReasonLabel = (reason: string) =>
  reason.replaceAll("_", " ").replace(/^./, (letter) => letter.toUpperCase());

function Json({ value }: { value: unknown }) {
  return (
    <pre className="whitespace-pre-wrap break-words rounded-lg border bg-muted/50 p-3 font-mono text-xs leading-relaxed">
      {typeof value === "string" ? value : JSON.stringify(value, null, 2)}
    </pre>
  );
}

export default function TaskDetailPage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  const [task, setTask] = useState<Task | null>(null);
  const [attempts, setAttempts] = useState<TaskAttempt[]>([]);
  const [events, setEvents] = useState<TaskEvent[]>([]);
  const [eventsHaveMore, setEventsHaveMore] = useState(false);
  const [loadingEarlierEvents, setLoadingEarlierEvents] = useState(false);
  const latestEventSeq = useRef(0);
  const earliestEventSeq = useRef(0);
  const [files, setFiles] = useState<Artifact[]>([]);
  const [children, setChildren] = useState<Task[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [cancelOpen, setCancelOpen] = useState(false);
  const [cancelling, setCancelling] = useState(false);

  const [tab, setTab] = useState("overview");

  useEffect(() => {
    latestEventSeq.current = 0;
    earliestEventSeq.current = 0;
    setEvents([]);
    setEventsHaveMore(false);
  }, [id]);

  const appendEventPage = (page: { events: TaskEvent[]; next: number; before?: number; has_more?: boolean }) => {
    if (page.events.length > 0) {
      latestEventSeq.current = Math.max(latestEventSeq.current, page.next);
      earliestEventSeq.current = earliestEventSeq.current === 0
        ? (page.before ?? page.events[0].seq ?? 0)
        : Math.min(earliestEventSeq.current, page.before ?? page.events[0].seq ?? earliestEventSeq.current);
      const ids = new Set(page.events.map((event) => event.id));
      setEvents((previous) => [...previous.filter((event) => !ids.has(event.id)), ...page.events].sort((a, b) => (a.seq ?? 0) - (b.seq ?? 0)));
    }
    if (page.has_more !== undefined) setEventsHaveMore(page.has_more);
  };

  const loadEarlierEvents = async () => {
    if (earliestEventSeq.current <= 0 || loadingEarlierEvents) return;
    setLoadingEarlierEvents(true);
    try {
      const page = await api.getEarlierTaskEvents(id, earliestEventSeq.current);
      appendEventPage(page);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Could not load earlier activity.");
    } finally {
      setLoadingEarlierEvents(false);
    }
  };

  const terminal = task !== null && isDone(task.status);
  const status = task?.status;

  // Three bounded loops, each created once per (task id, active/terminal) and never restarted by
  // the data they fetch. Each stops by itself when the task reaches a terminal state.

  // 1. Summary: the task and its subtasks.
  const { refresh: refreshSummary } = usePolling(
    async (signal) => {
      const t = await api.getTask(id, { signal });
      // Only a plan has subtasks; skip the second request for everything else.
      const kids = isPlan(t) ? await api.listTasks({ parent_id: id, limit: 200 }, { signal }) : [];
      setTask(t);
      setChildren(kids);
      setError(null);
    },
    {
      intervalMs: summaryEvery(status),
      enabled: !terminal,
      onError: (err) => setError(err instanceof Error ? err.message : "Could not load this task."),
    },
  );

  // 2. Attempts and events (the "Now" card and Activity/Attempts tabs): slower while active.
  const { refresh: refreshDetail } = usePolling(
    async (signal) => {
      // Apply each result independently: one failing endpoint must not hide the other's data.
      const eventRequest = latestEventSeq.current === 0
        ? api.getRecentTaskEvents(id, 200, { signal })
        : api.streamTaskEvents(id, latestEventSeq.current, 0, { signal });
      const [a, e] = await Promise.allSettled([api.getTaskAttempts(id, { signal }), eventRequest]);
      if (a.status === "fulfilled") setAttempts(a.value);
      if (e.status === "fulfilled") appendEventPage(e.value);
      if (a.status === "rejected" && e.status === "rejected") throw a.reason; // let the poller back off
    },
    { intervalMs: detailEvery(status), enabled: !terminal },
  );
  useEffect(() => {
    if (status) refreshDetail(); // a status change is the moment new events/attempts exist
  }, [status, refreshDetail]);

  // 3. Files: only while that tab is open on an active task.
  usePolling(
    async (signal) => {
      setFiles(await api.listArtifacts(id, { signal }));
    },
    { intervalMs: detailEvery(status), enabled: tab === "files" && !terminal },
  );

  // Once the task is terminal nothing polls; fetch the final attempts, events and files exactly once.
  useEffect(() => {
    if (!terminal) return;
    const c = new AbortController();
    Promise.allSettled([
      api.getTaskAttempts(id, { signal: c.signal }),
      api.getRecentTaskEvents(id, 200, { signal: c.signal }),
      api.listArtifacts(id, { signal: c.signal }),
    ]).then(([a, e, f]) => {
      // Each result stands alone: a failure in one must never blank the others.
      if (a.status === "fulfilled") setAttempts(a.value);
      if (e.status === "fulfilled") appendEventPage(e.value);
      if (f.status === "fulfilled") setFiles(f.value);
    });
    return () => c.abort();
  }, [id, terminal]);

  const cancel = async () => {
    setCancelling(true);
    try {
      await api.cancelTask(id);
      toast.success("Task cancelled");
      setCancelOpen(false);
      refreshSummary();
      refreshDetail();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Could not cancel the task.");
    } finally {
      setCancelling(false);
    }
  };

  const router = useRouter();
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [acting, setActing] = useState(false);
  const act = async (fn: () => Promise<void>, fail: string) => {
    setActing(true);
    try {
      await fn();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : fail);
    } finally {
      setActing(false);
    }
  };
  const resume = () =>
    act(async () => {
      await api.resumeTask(id);
      toast.success("Task resumed");
      refreshSummary();
      refreshDetail();
    }, "Could not resume the task.");
  const again = (t: Task) =>
    act(async () => {
      const created = await runAgain(t);
      toast.success("Started again");
      router.push(created ? `/tasks/${created.id}` : "/tasks");
    }, "Could not start it again.");
  const remove = () =>
    act(async () => {
      await api.deleteTask(id);
      toast.success("Task deleted");
      router.replace("/tasks");
    }, "Could not delete the task.");

  const download = async (a: Artifact) => {
    try {
      const { url } = await api.getPresignedUrl(a.id);
      window.open(url, "_blank", "noopener");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Could not create a download link.");
    }
  };

  if (error && !task) {
    return (
      <PageContainer>
        <ErrorNote message={error} />
        <Button asChild variant="outline" className="mt-4">
          <Link href="/tasks">Back to tasks</Link>
        </Button>
      </PageContainer>
    );
  }
  if (!task) {
    return (
      <PageContainer className="space-y-4">
        <Skeleton className="h-6 w-20" />
        <Skeleton className="h-10 w-3/4" />
        <Skeleton className="h-40 w-full rounded-xl" />
      </PageContainer>
    );
  }

  const now = deriveNow(task, events, attempts, children);

  return (
    <PageContainer>
      <Link href="/tasks" className="-ml-1 mb-3 inline-flex min-h-10 items-center gap-1 text-sm text-muted-foreground">
        <ChevronLeft className="size-4" /> Tasks
      </Link>

      <header className="mb-5 space-y-3">
        <Kinetic as="h1" text={task.title || task.goal} className="font-display text-2xl font-bold leading-[1.05] tracking-[-0.035em] text-balance md:text-4xl" />
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <StatusBadge status={task.status} />
          <PriorityBadge priority={task.priority} />
          <RiskBadge tier={task.risk} />
          <span className="text-xs text-muted-foreground">
            {task.manager_domain} · started {timeAgo(task.started_at ?? task.created_at)}
            {task.retry_count > 0 ? ` · retry ${task.retry_count}/${task.max_retries}` : ""}
          </span>
        </div>
        <div className="flex flex-wrap gap-2">
          {!isDone(task.status) && (
            <Button variant="outline" className="h-11 text-destructive" onClick={() => setCancelOpen(true)}>
              Cancel task
            </Button>
          )}
          {canResume(task) && (
            <Button className="h-11" disabled={acting} onClick={resume}>
              <Play /> Resume
            </Button>
          )}
          {canRunAgain(task) && (
            <Button variant="outline" className="h-11" disabled={acting} onClick={() => again(task)}>
              <RotateCw /> Run again
            </Button>
          )}
          {canDelete(task) && (
            <Button variant="outline" className="h-11 text-destructive" disabled={acting} onClick={() => setDeleteOpen(true)}>
              <Trash2 /> Delete
            </Button>
          )}
        </div>
      </header>

      <section data-testid="task-now" aria-label="Now" className="mb-5 rounded-xl border bg-card p-4">
        <h2 className="text-xs font-medium text-muted-foreground">Now</h2>
        <p className="mt-1 text-base font-medium">{now.stage}</p>
        {(task.outcome || task.waiting_reason) && (
          <dl className="mt-3 flex flex-wrap gap-x-5 gap-y-2 rounded-lg border bg-muted/30 px-3 py-2 text-sm">
            {task.outcome && (
              <div>
                <dt className="text-xs text-muted-foreground">Outcome</dt>
                <dd className={task.outcome === "externally_unknown" ? "font-medium text-amber-700 dark:text-amber-300" : "font-medium"}>
                  {outcomeLabel[task.outcome]}
                </dd>
              </div>
            )}
            {task.waiting_reason && (
              <div>
                <dt className="text-xs text-muted-foreground">Waiting for</dt>
                <dd className="font-medium">{waitingReasonLabel(task.waiting_reason)}</dd>
              </div>
            )}
          </dl>
        )}
        <dl className="mt-3 grid grid-cols-2 gap-x-4 gap-y-2 text-sm">
          {task.deadline_at && !isDone(task.status) && (
            <div>
              <dt className="text-xs text-muted-foreground">Expires</dt>
              <dd><time dateTime={task.deadline_at}>{new Date(task.deadline_at).toLocaleTimeString()}</time></dd>
            </div>
          )}
          <div>
            <dt className="text-xs text-muted-foreground">Last activity</dt>
            <dd>{timeAgo(now.lastActivityAt)}</dd>
          </div>
          <div>
            <dt className="text-xs text-muted-foreground">Manager</dt>
            <dd className="break-words">{now.manager}</dd>
          </div>
          <div>
            <dt className="text-xs text-muted-foreground">Worker</dt>
            <dd className="break-words">{now.worker ?? "Not assigned yet"}</dd>
          </div>
          <div>
            <dt className="text-xs text-muted-foreground">Retries</dt>
            <dd className="tabular-nums">{now.retry ? `${now.retry.count} of ${now.retry.max}` : `None (up to ${task.max_retries})`}</dd>
          </div>
          {requiredCapabilities(task).length > 0 && (
            <div className="col-span-2">
              <dt className="text-xs text-muted-foreground">Device needed</dt>
              <dd className="text-sm">
                Needs {requiredCapabilities(task).map(capabilityLabel).join(", ")} on {waitingForDevice(task) ?? "your device"}.{" "}
                <Link href="/devices" className="text-primary underline">
                  See Devices
                </Link>
              </dd>
            </div>
          )}
          {isPlan(task) && children.some((c) => requiredCapabilities(c).length > 0) && (
            <div className="col-span-2">
              <dt className="text-xs text-muted-foreground">Device needed</dt>
              <dd className="text-sm">
                Step requires{" "}
                {Array.from(new Set(children.flatMap(requiredCapabilities)))
                  .map(capabilityLabel)
                  .join(", ")}
                .{" "}
                <Link href="/devices" className="text-primary underline">
                  See Devices
                </Link>
              </dd>
            </div>
          )}
        </dl>
        {now.failureReason && (
          <p className="mt-3 break-words rounded-lg bg-destructive/10 px-3 py-2 text-sm text-destructive">{now.failureReason}</p>
        )}
      </section>

      <Tabs value={tab} onValueChange={setTab}>
        <TabsList
          className={`grid h-auto group-data-[orientation=horizontal]/tabs:h-auto w-full gap-0.5 bg-muted/60 p-1 ${isPlan(task) ? "grid-cols-3" : "grid-cols-4"}`}
        >
          {(
            // Each tab has one job. A plan (a manager's work) shows what it handed out; a worker task shows what
            // it produced and how the run went. A plan has no attempts or files of its own.
            (isPlan(task)
              ? [
                  ["overview", "Overview", 0],
                  ["subtasks", "Plan", children.length],
                  ["activity", "Activity", events.length],
                ]
              : [
                  ["overview", "Result", 0],
                  ["activity", "Activity", events.length],
                  ["attempts", "Attempts", attempts.length],
                  ["files", "Files", files.length],
                ]) as ReadonlyArray<readonly [string, string, number]>
          ).map(([v, label, n]) => (
            <TabsTrigger
              key={v}
              value={v}
              className="h-11 min-w-0 flex-row gap-1 rounded-lg px-0.5 text-[11px] leading-tight sm:gap-1.5 sm:px-3 sm:text-sm data-[state=active]:bg-background data-[state=active]:shadow-sm"
            >
              <span className="truncate">{label}</span>
              {n > 0 && <span className="text-[10px] tabular-nums text-muted-foreground sm:text-xs">{n}</span>}
            </TabsTrigger>
          ))}
        </TabsList>

        <TabsContent value="overview" className="mt-4 space-y-5">
          <section>
            <h2 className="mb-1.5 text-sm font-semibold">Goal</h2>
            <p className="whitespace-pre-wrap text-sm leading-relaxed text-muted-foreground">{task.goal}</p>
          </section>
          {task.failure_reason &&
            (isEmptyAnswerFailure(task.failure_reason) ? (
              <p className="rounded-xl border bg-card px-4 py-3 text-sm text-muted-foreground">No information was found for this request. Try rephrasing it or adding more detail.</p>
            ) : (
              <ErrorNote message={task.failure_reason} />
            ))}
          {hasJSON(task.output_payload) && (
            <ResultView payload={task.output_payload} title={task.title || task.goal} />
          )}
          <Thread task={task} />
          {hasJSON(task.input_payload) && (
            <section>
              <h2 className="mb-1.5 text-sm font-semibold">Input</h2>
              <Json value={task.input_payload} />
            </section>
          )}
        </TabsContent>

        <TabsContent value="activity" className="mt-4">
          {eventsHaveMore && events.length > 0 && <div className="mb-3 flex justify-center"><Button variant="outline" disabled={loadingEarlierEvents} onClick={loadEarlierEvents}>{loadingEarlierEvents && <Loader2 className="animate-spin" />}Load earlier activity</Button></div>}
          {events.length === 0 ? (
            <EmptyState icon={<FileText />} title="No activity yet" description="Status changes and tool calls appear here." />
          ) : (
            <ol className="divide-y rounded-xl border bg-card px-4">
              {events.map((e) => (
                <li key={e.id} className="flex gap-3 py-3">
                  <span className="mt-1.5 size-2 shrink-0 rounded-full bg-primary" aria-hidden />
                  <div className="min-w-0">
                    <p className="text-sm">{e.message}</p>
                    <p className="text-xs text-muted-foreground">
                      {(e.event_type ?? e.kind ?? "event").replaceAll("_", " ").toLowerCase()} · {timeAgo(e.created_at)}
                    </p>
                  </div>
                </li>
              ))}
            </ol>
          )}
        </TabsContent>

        <TabsContent value="attempts" className="mt-4">
          {attempts.length === 0 ? (
            <EmptyState icon={<Loader2 />} title="No attempts yet" description="A worker records each run here." />
          ) : (
            <ul className="divide-y rounded-xl border bg-card">
              {attempts.map((a) => (
                <li key={a.id} className="space-y-1 px-4 py-3">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-sm font-medium">Attempt {a.attempt_number}</span>
                    <StatusBadge status={a.status} />
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {(a.duration_ms / 1000).toFixed(1)}s · {(a.prompt_tokens + a.completion_tokens).toLocaleString()} tokens · {displayWorker(a.worker_id)}
                  </p>
                  {(a.planned_provider || a.actual_provider || a.model) && (
                    <p className="text-xs text-muted-foreground">
                      Provider: <span className="font-medium text-foreground">{a.actual_provider || a.planned_provider || "unknown"}</span>
                      {a.planned_provider && a.actual_provider && a.planned_provider !== a.actual_provider && (
                        <span> (planned: {a.planned_provider})</span>
                      )}
                      {a.model && <span> · Model: <span className="font-medium text-foreground">{a.model}</span></span>}
                      {a.exit_code !== undefined && a.exit_code !== null && <span> · Exit: {a.exit_code}</span>}
                    </p>
                  )}
                  {a.fallback_reason && (
                    <p className="text-xs text-amber-600 dark:text-amber-400">
                      Fallback ({a.fallback_stage || "stage"}): {a.fallback_reason}
                    </p>
                  )}
                  {a.error_message && <p className="text-xs text-destructive">{a.error_message}</p>}
                </li>
              ))}
            </ul>
          )}
        </TabsContent>

        <TabsContent value="files" className="mt-4">
          {files.length === 0 ? (
            <EmptyState icon={<FileText />} title="No files" description="Anything this task produces is saved here." />
          ) : (
            <ul className="divide-y rounded-xl border bg-card">
              {files.map((f) => (
                <li key={f.id} className="flex items-center gap-3 px-4 py-3">
                  <div className="min-w-0 flex-1">
                    <Link href={`/artifacts/${f.id}`} className="block truncate text-sm font-medium hover:underline">
                      {f.title}
                    </Link>
                    <p className="text-xs text-muted-foreground">
                      {f.artifact_type.toLowerCase()} · {formatBytes(f.file_size_bytes)}
                    </p>
                  </div>
                  <Button variant="outline" size="icon" className="size-10" aria-label={`Download ${f.title}`} onClick={() => download(f)}>
                    <Download />
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </TabsContent>

        <TabsContent value="subtasks" className="mt-4">
          {children.length === 0 ? (
            <EmptyState icon={<FileText />} title="No steps yet" description="When JJ splits this work up, each step and who is on it shows here." />
          ) : (
            <div className="divide-y overflow-hidden rounded-xl border bg-card">
              {children.map((c) => (
                <TaskRow key={c.id} task={c} />
              ))}
            </div>
          )}
        </TabsContent>
      </Tabs>

      <ResponsiveDialog open={cancelOpen} onOpenChange={setCancelOpen} title="Cancel this task?" description="Work in progress stops.">
        <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
          <Button variant="outline" className="h-11" onClick={() => setCancelOpen(false)}>
            Keep running
          </Button>
          <Button variant="destructive" className="h-11" onClick={cancel} disabled={cancelling}>
            {cancelling && <Loader2 className="animate-spin" />}
            Cancel task
          </Button>
        </div>
      </ResponsiveDialog>

      <ResponsiveDialog
        open={deleteOpen}
        onOpenChange={(o) => !acting && setDeleteOpen(o)}
        title="Delete this task?"
        description="This permanently removes the task with its subtasks, activity and attempts. Files already saved stay in storage."
      >
        <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
          <Button variant="outline" className="h-11" disabled={acting} onClick={() => setDeleteOpen(false)}>
            Keep
          </Button>
          <Button variant="destructive" className="h-11" disabled={acting} onClick={remove}>
            {acting && <Loader2 className="animate-spin" />}
            Delete
          </Button>
        </div>
      </ResponsiveDialog>
    </PageContainer>
  );
}
