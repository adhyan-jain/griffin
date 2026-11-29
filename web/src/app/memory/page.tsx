"use client";

import * as React from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { AlertTriangle, Eye, GitCompare, Pencil, RefreshCw, Save } from "lucide-react";
import { toast } from "sonner";
import { api, ApiError, type MemoryDoc, type MemoryDocVersion } from "@/lib/api";
import { diffSentences } from "@/lib/diff";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { ErrorNote, PageContainer, PageHeader } from "@/components/page";

type DocKind = MemoryDoc["kind"];
type ViewMode = "view" | "edit" | "diff";

const KIND_META: Record<DocKind, { label: string; subtitle: string }> = {
  soul: { label: "Soul", subtitle: "JJ's persona and tone (SOUL.md)" },
  user: { label: "User", subtitle: "Your owner profile and preferences (USER.md)" },
  memory: { label: "Memory", subtitle: "Long-term facts synced with agent_memory (MEMORY.md)" },
};

export default function MemoryPage() {
  const [kind, setKind] = React.useState<DocKind>("soul");
  const [mode, setMode] = React.useState<ViewMode>("view");
  const [doc, setDoc] = React.useState<MemoryDoc | null>(null);
  const [draft, setDraft] = React.useState("");
  const [versions, setVersions] = React.useState<MemoryDocVersion[]>([]);
  const [compareVer, setCompareVer] = React.useState<number | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);
  const [conflict, setConflict] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);

  const loadDoc = React.useCallback(async (targetKind: DocKind) => {
    setLoading(true);
    setError(null);
    setConflict(false);
    try {
      const [d, vers] = await Promise.all([
        api.getMemoryDoc(targetKind),
        api.listMemoryDocVersions(targetKind),
      ]);
      setDoc(d);
      setDraft(d.content);
      setVersions(vers);
      const older = vers.find((v) => v.version < d.version) ?? vers[0] ?? null;
      setCompareVer(older ? older.version : null);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not load memory document.");
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void loadDoc(kind);
  }, [kind, loadDoc]);

  const handleSave = async () => {
    if (!doc) return;
    setSaving(true);
    setError(null);
    try {
      const res = await api.saveMemoryDoc(kind, draft, doc.version);
      setDoc({ ...doc, content: draft, version: res.version, updated_at: res.updated_at });
      setConflict(false);
      toast.success(`Saved ${KIND_META[kind].label} (v${res.version})`);
      const vers = await api.listMemoryDocVersions(kind);
      setVersions(vers);
      setMode("view");
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        setConflict(true);
      } else {
        setError(e instanceof Error ? e.message : "Could not save changes.");
      }
    } finally {
      setSaving(false);
    }
  };

  const handleReloadAfterConflict = async () => {
    const latest = await api.getMemoryDoc(kind);
    setDoc(latest);
    setConflict(false);
    toast.info(`Loaded server v${latest.version}. Review your draft and save again.`);
  };

  const baseVersionDoc = React.useMemo(
    () => versions.find((v) => v.version === compareVer) ?? null,
    [versions, compareVer]
  );

  const diffChunks = React.useMemo(() => {
    if (!baseVersionDoc) return [];
    return diffSentences(baseVersionDoc.content, draft);
  }, [baseVersionDoc, draft]);

  const dirty = doc !== null && draft !== doc.content;

  return (
    <PageContainer className="max-w-4xl">
      <PageHeader
        title="Memory"
        description="Inspect, edit, and diff the three Markdown documents that shape JJ."
      />

      <div className="flex flex-wrap items-center justify-between gap-3">
        <Tabs value={kind} onValueChange={(v) => setKind(v as DocKind)}>
          <TabsList>
            <TabsTrigger value="soul">Soul</TabsTrigger>
            <TabsTrigger value="user">User</TabsTrigger>
            <TabsTrigger value="memory">Memory</TabsTrigger>
          </TabsList>
        </Tabs>

        <div className="flex items-center gap-1.5">
          <Button
            type="button"
            size="sm"
            variant={mode === "view" ? "default" : "outline"}
            onClick={() => setMode("view")}
          >
            <Eye className="size-3.5" /> View
          </Button>
          <Button
            type="button"
            size="sm"
            variant={mode === "edit" ? "default" : "outline"}
            onClick={() => setMode("edit")}
          >
            <Pencil className="size-3.5" /> Edit
          </Button>
          <Button
            type="button"
            size="sm"
            variant={mode === "diff" ? "default" : "outline"}
            onClick={() => setMode("diff")}
          >
            <GitCompare className="size-3.5" /> Diff
          </Button>
        </div>
      </div>

      {error && <ErrorNote message={error} />}

      {conflict && (
        <div
          role="alert"
          data-testid="memory-conflict-banner"
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/40 bg-amber-500/10 p-3.5 text-sm"
        >
          <div className="flex items-center gap-2 text-amber-800 dark:text-amber-200">
            <AlertTriangle className="size-4 shrink-0" />
            <span>
              Version conflict (409): this document was updated elsewhere. Reload the latest version to merge before saving.
            </span>
          </div>
          <Button type="button" size="sm" variant="outline" onClick={handleReloadAfterConflict}>
            <RefreshCw className="size-3.5" /> Load latest version
          </Button>
        </div>
      )}

      {loading || !doc ? (
        <Skeleton className="h-72 rounded-xl" />
      ) : (
        <div className="flex flex-col gap-3 rounded-xl border bg-card p-5">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-3">
            <div>
              <h2 className="text-sm font-medium">{KIND_META[kind].subtitle}</h2>
            </div>
            <div className="flex items-center gap-2">
              <Badge variant="secondary" className="font-mono text-xs">
                v{doc.version}
              </Badge>
              {dirty && (
                <Badge variant="outline" className="border-amber-500/40 text-xs text-amber-700 dark:text-amber-300">
                  Unsaved
                </Badge>
              )}
              {(mode === "edit" || dirty) && (
                <Button type="button" size="sm" onClick={handleSave} disabled={saving || !dirty}>
                  <Save className="size-3.5" /> {saving ? "Saving..." : "Save"}
                </Button>
              )}
            </div>
          </div>

          {mode === "view" && (
            <div className="prose prose-sm dark:prose-invert max-w-none leading-relaxed" data-testid="memory-markdown-view">
              <ReactMarkdown remarkPlugins={[remarkGfm]}>{draft}</ReactMarkdown>
            </div>
          )}

          {mode === "edit" && (
            <Textarea
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              rows={16}
              data-testid="memory-editor"
              className="font-mono text-xs leading-relaxed"
              placeholder="Write Markdown..."
            />
          )}

          {mode === "diff" && (
            <div className="flex flex-col gap-3" data-testid="memory-diff-view">
              <div className="flex items-center gap-2 text-xs text-muted-foreground">
                <label htmlFor="memory-version-select">Compare against version:</label>
                <select
                  id="memory-version-select"
                  className="rounded-md border bg-background px-2 py-1 text-xs text-foreground"
                  value={compareVer ?? ""}
                  onChange={(e) => setCompareVer(Number(e.target.value))}
                >
                  {versions.map((v) => (
                    <option key={v.version} value={v.version}>
                      v{v.version} ({v.edited_by})
                    </option>
                  ))}
                </select>
              </div>
              <div className="rounded-lg border bg-muted/20 p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap">
                {diffChunks.map((part, i) => (
                  <span
                    key={i}
                    className={
                      part.added
                        ? "bg-emerald-500/20 text-emerald-800 dark:text-emerald-200"
                        : part.removed
                          ? "bg-rose-500/20 text-rose-800 line-through dark:text-rose-200"
                          : "text-muted-foreground"
                    }
                  >
                    {part.value}
                  </span>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
    </PageContainer>
  );
}
