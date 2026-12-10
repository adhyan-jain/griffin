"use client";

import { useCallback, useState } from "react";
import { RefreshCw, Sunrise } from "lucide-react";
import { api, type MorningShadowStatus } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { EmptyState, ErrorNote, PageContainer, PageHeader } from "@/components/page";
import { usePolling } from "@/lib/use-polling";

export default function BriefPage() {
  const [report, setReport] = useState<MorningShadowStatus | null>(null);
  const [error, setError] = useState<string | null>(null);
  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const next = await api.getMorningShadow({ signal });
      if (!signal?.aborted) { setReport(next); setError(null); }
    } catch (e) {
      if (!signal?.aborted) setError(e instanceof Error ? e.message : "Could not load the shadow brief.");
      throw e;
    }
  }, []);
  usePolling(load, { intervalMs: 60_000, enabled: true });
  const latest = report?.latest;
  const snapshot = latest?.result;

  return (
    <PageContainer>
      <PageHeader title="Morning brief" description="A read-only preview assembled from Griffin’s connected sources. It does not send notifications or trigger actions." actions={
        <Button variant="outline" size="sm" onClick={() => void load()}><RefreshCw className="mr-2 size-4" />Refresh</Button>
      } />
      {error && <ErrorNote message={error} />}
      {!report ? <div className="rounded-xl border p-6 text-sm text-muted-foreground">Loading brief status…</div> : !report.available ? (
        <EmptyState icon={<Sunrise />} title="No shadow brief recorded yet" description="The scheduler records a preview during the owner’s local daytime window. This page will update when a run is saved." />
      ) : (
        <section className="space-y-5">
          <div className="flex flex-wrap items-center gap-2 rounded-xl border bg-card p-4">
            <Badge variant={latest?.status === "succeeded" ? "default" : "secondary"}>{latest?.status}</Badge>
            <span className="text-sm text-muted-foreground">Local run date: {latest?.run_key}</span>
            {snapshot && <Badge variant="outline">{snapshot.outcome}</Badge>}
            {latest?.last_error && <p className="w-full text-sm text-destructive">{latest.last_error}</p>}
          </div>
          {report.history.length > 1 && <section className="space-y-2">
            <h2 className="text-sm font-semibold">Recent saved runs</h2>
            <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
              {report.history.map((run) => {
                const outcome = run.result?.outcome;
                return <div key={run.run_key} className="flex items-center justify-between gap-2 rounded-lg border bg-card px-3 py-2 text-sm">
                  <span className="tabular-nums">{run.run_key}</span>
                  <span className="text-right text-muted-foreground">{outcome ?? run.status}</span>
                </div>;
              })}
            </div>
            <p className="text-xs text-muted-foreground">Up to seven recorded occurrences. Missing dates are not counted as successful runs.</p>
          </section>}
          {snapshot?.sections?.length ? <div className="grid gap-3 md:grid-cols-2">
            {snapshot.sections.map((section) => (
              <article key={section.name} className="rounded-xl border bg-card p-4">
                <div className="flex items-start justify-between gap-3">
                  <h2 className="font-semibold">{section.name}</h2>
                  <Badge variant="outline">{section.state}</Badge>
                </div>
                <p className="mt-1 text-xs text-muted-foreground">{section.coverage}</p>
                {section.observed_at && <p className="mt-1 text-xs text-muted-foreground">Observed at {new Date(section.observed_at).toLocaleString()}.</p>}
                {section.last_verified_at && <p className="mt-1 text-xs text-muted-foreground">Coverage verified at {new Date(section.last_verified_at).toLocaleString()}.</p>}
                {section.unavailable_reason && <p className="mt-2 text-xs text-amber-700 dark:text-amber-300">Source note: {section.unavailable_reason.replaceAll("_", " ")}.</p>}
                {section.items.length ? <ul className="mt-3 space-y-2 text-sm">{section.items.map((item) => <li key={item.id} className="border-l-2 pl-3">{item.text}</li>)}</ul> : <p className="mt-3 text-sm text-muted-foreground">{section.state === "confirmed_empty" ? "Confirmed empty for the coverage shown above." : "No items were returned; this does not confirm the source is empty."}</p>}
              </article>
            ))}
          </div> : <EmptyState icon={<Sunrise />} title="Run saved without section details" description="The latest saved run did not include a section list." />}
        </section>
      )}
    </PageContainer>
  );
}
