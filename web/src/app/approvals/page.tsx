"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { usePolling } from "@/lib/use-polling";
import { Check, CheckCheck, CheckSquare, Copy, ExternalLink, FileText, HelpCircle, Keyboard, Loader2, Mail, MessageSquareDiff, Paperclip, Pencil, ShieldCheck, Sparkles, Square, X } from "lucide-react";
import { toast } from "sonner";
import { api, type Approval, type AttachmentMeta, type PermissionSuggestion } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { StatusBadge } from "@/components/StatusBadge";
import { RiskBadge } from "@/components/risk-badge";
import { PackageDialog } from "@/components/application-package";
import { packageApprovalInfo, packageIdOfApproval, resumeName } from "@/lib/application-package";
import { EmptyState, ErrorNote, PageContainer, PageHeader, timeAgo } from "@/components/page";
import { diffSentences } from "@/lib/diff";
import { parseHotkey } from "@/lib/approvals-hotkeys";

interface ReferralDraftInfo {
  contact: string;
  text: string;
  template_text?: string;
  subject?: string;
  handle?: string;
  company?: string;
  role?: string;
  priority?: string;
  affiliation?: string;
  description?: string;
  resume_path?: string;
  portal_url?: string;
  attachments?: AttachmentMeta[];
}

function formatBytes(b: number): string {
  if (b < 1024) return `${b} B`;
  if (b < 1024 * 1024) return `${(b / 1024).toFixed(1)} KB`;
  return `${(b / (1024 * 1024)).toFixed(1)} MB`;
}

/** The message a send approval is about, when it has one (other approvals carry no draft). */
function draftOf(a: Approval): ReferralDraftInfo | null {
  if (a.action_type === "apply_draft" || a.action_type === PACKAGE_ACTION || isProposalApproval(a.action_type)) return null; // shown by their own blocks
  const p = a.action_payload;
  if (!p || typeof p !== "object") return null;
  const raw = p as Record<string, unknown>;
  const text = typeof raw.text === "string" ? raw.text : (typeof raw.body === "string" ? raw.body : "");
  if (!text) return null;
  const rawAtts = Array.isArray(raw.attachments) ? raw.attachments : [];
  const attachments: AttachmentMeta[] = rawAtts
    .filter((x): x is Record<string, unknown> => Boolean(x && typeof x === "object"))
    .map((x) => ({
      name: typeof x.name === "string" ? x.name : "attachment",
      content_type: typeof x.content_type === "string" ? x.content_type : "application/octet-stream",
      sha256: typeof x.sha256 === "string" ? x.sha256 : undefined,
      size: typeof x.size === "number" ? x.size : 0,
      url: typeof x.url === "string" ? x.url : undefined,
    }));
  return {
    text,
    template_text: typeof raw.template_text === "string" ? raw.template_text : undefined,
    subject: typeof raw.subject === "string" ? raw.subject : undefined,
    contact: typeof raw.contact === "string" ? raw.contact : (typeof raw.to === "string" ? raw.to : ""),
    handle: typeof raw.handle === "string" ? raw.handle : undefined,
    company: typeof raw.company === "string" ? raw.company : undefined,
    role: typeof raw.role === "string" ? raw.role : undefined,
    priority: typeof raw.priority === "string" ? raw.priority : undefined,
    affiliation: typeof raw.affiliation === "string" ? raw.affiliation : undefined,
    description: typeof raw.description === "string" ? raw.description : undefined,
    resume_path: typeof raw.resume_path === "string" ? raw.resume_path : undefined,
    portal_url: typeof raw.portal_url === "string" ? raw.portal_url : undefined,
    attachments: attachments.length > 0 ? attachments : undefined,
  };
}

/** An application package Griffin prepared for a listing: approving it accepts it as written and sends nothing. */
const PACKAGE_ACTION = "application_package";

/** A finished application draft ("apply_draft"), a prepared package, or a job application the team wants to submit ("JOB_APPLY"). */
function isApplicationApproval(actionType: string): boolean {
  return actionType === "JOB_APPLY" || actionType === "apply_draft" || actionType === PACKAGE_ACTION;
}

/** A task Griffin proposed on its own ("task_proposal"): the owner approves it to let it run. */
function isProposalApproval(actionType: string): boolean {
  return actionType === "task_proposal";
}

/** What the owner is deciding on, so the card says so instead of treating everything as an outgoing message. */
function approvalKind(actionType: string): { badge: string; approve: string } {
  if (actionType === "JOB_APPLY") return { badge: "Phase 1: Apply to Portal First", approve: "Approve & Auto-Apply" };
  if (actionType === "apply_draft") return { badge: "Application draft", approve: "Approve and submit" };
  if (actionType === PACKAGE_ACTION) return { badge: "Application package", approve: "Approve package" };
  if (isProposalApproval(actionType)) return { badge: "Proposed by JJ", approve: "Approve & run" };
  if (actionType.startsWith("host_action:email") || actionType === "send_email") {
    return { badge: "Email Outreach", approve: "Approve & Send Email" };
  }
  return { badge: "Phase 2: Referral Follow-Up", approve: "Approve & Send" };
}

interface TailoringInfo {
  company: string;
  role: string;
  tier: string;
  job_link: string;
  source_url: string;
  base_resume: string;
  bullet_diff: string;
  cover_note: string;
  screening_answers: Record<string, string>;
  location?: string;
  stipend?: string;
}

function tailoringOf(a: Approval): TailoringInfo | null {
  if (a.action_type === PACKAGE_ACTION) return null; // shown by its own block
  const p = a.action_payload;
  if (!p || typeof p !== "object") return null;
  const payload = (p as { payload?: unknown }).payload || p;
  if (!payload || typeof payload !== "object") return null;
  const t = payload as Record<string, unknown>;
  const company = typeof t.company === "string" ? t.company : "";
  const portalUrl = typeof t.portal_url === "string" ? t.portal_url : (typeof t.job_link === "string" ? t.job_link : (typeof t.source_url === "string" ? t.source_url : ""));
  const resume = typeof t.resume_sent === "string" ? t.resume_sent : (typeof t.base_resume === "string" ? t.base_resume : (typeof t.resume_path === "string" ? t.resume_path : ""));
  if (company && (portalUrl || resume || typeof t.bullet_diff === "string" || typeof t.cover_note === "string" || typeof t.text === "string")) {
    return {
      company,
      role: typeof t.role === "string" ? t.role : "",
      tier: typeof t.tier === "string" ? t.tier : "",
      job_link: portalUrl,
      source_url: typeof t.source_url === "string" ? t.source_url : portalUrl,
      base_resume: resume,
      bullet_diff: typeof t.bullet_diff === "string" ? t.bullet_diff : "",
      cover_note: typeof t.cover_note === "string" ? t.cover_note : (typeof t.text === "string" ? t.text : ""),
      screening_answers:
        t.screening_answers && typeof t.screening_answers === "object"
          ? (t.screening_answers as Record<string, string>)
          : {},
      location: typeof t.location === "string" ? t.location : undefined,
      stipend: typeof t.stipend === "string" ? t.stipend : undefined,
    };
  }
  return null;
}

export default function ApprovalsPage() {
  const [tab, setTab] = useState<"pending" | "all">("pending");
  const [items, setItems] = useState<Approval[] | null>(null);
  const [hasMore, setHasMore] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notes, setNotes] = useState<Record<string, string>>({});
  const [busyId, setBusyId] = useState<string | null>(null);
  const [bulkBusy, setBulkBusy] = useState(false);
  const [editing, setEditing] = useState<Record<string, string>>({});
  const [revising, setRevising] = useState<Record<string, string>>({});
  const [reviseOpen, setReviseOpen] = useState<Record<string, boolean>>({});
  const [revisingBusyId, setRevisingBusyId] = useState<string | null>(null);
  // A notification opens /approvals?id=<id>: scroll to that approval and mark it.
  const [focusId, setFocusId] = useState<string | null>(null);
  const focused = useRef(false);
  // The application package whose full view is open.
  const [packageOpen, setPackageOpen] = useState<{ id: string; title: string } | null>(null);

  // Step 1.5: Suggestions banner, batch bar, and keyboard shortcuts
  const [suggestions, setSuggestions] = useState<PermissionSuggestion[]>([]);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [batchRunning, setBatchRunning] = useState(false);
  const [batchProgress, setBatchProgress] = useState<{ current: number; total: number } | null>(null);
  const [groupReviseOpen, setGroupReviseOpen] = useState(false);
  const [groupReviseInstruction, setGroupReviseInstruction] = useState("");
  const [groupReviseBusy, setGroupReviseBusy] = useState(false);
  const [helpOpen, setHelpOpen] = useState(false);

  const { refresh } = usePolling(
    async (signal) => {
      const [appList, suggList] = await Promise.allSettled([
        api.listApprovalPage(tab === "pending" ? "PENDING" : undefined, 50, undefined, { signal }),
        api.listPermissionSuggestions({ signal }),
      ]);
      if (appList.status === "fulfilled") {
        setHasMore(appList.value.length === 50);
        setItems((previous) => {
          if (!previous) return appList.value;
          const freshIDs = new Set(appList.value.map((a) => a.id));
          return [...appList.value, ...previous.filter((a) => !freshIDs.has(a.id))];
        });
        setError(null);
      } else {
        throw appList.reason;
      }
      if (suggList.status === "fulfilled") {
        setSuggestions(suggList.value);
      }
    },
    {
      intervalMs: 30000,
      onError: (e) => {
        setError(e instanceof Error ? e.message : "Could not load approvals.");
        setItems((prev) => prev ?? []);
      },
    },
  );

  // Switching the tab changes what to fetch: show the skeleton and fetch now. The loop itself
  // keeps running; it is not restarted.
  useEffect(() => {
    setItems(null);
    setHasMore(true);
    setSelectedIds(new Set());
    refresh();
  }, [tab, refresh]);

  const loadOlder = async () => {
    if (!items?.length || !hasMore || loadingMore) return;
    const last = items[items.length - 1];
    setLoadingMore(true);
    try {
      const page = await api.listApprovalPage(tab === "pending" ? "PENDING" : undefined, 50, {
        createdAt: last.created_at,
        id: last.id,
      });
      setItems((previous) => {
        const existing = new Set((previous ?? []).map((a) => a.id));
        return [...(previous ?? []), ...page.filter((a) => !existing.has(a.id))];
      });
      setHasMore(page.length === 50);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Could not load older approvals.");
    } finally {
      setLoadingMore(false);
    }
  };

  useEffect(() => {
    setFocusId(new URLSearchParams(window.location.search).get("id"));
  }, []);

  useEffect(() => {
    if (!focusId || !items || focused.current) return;
    const el = document.getElementById(`approval-${focusId}`);
    if (el) {
      focused.current = true;
      el.scrollIntoView({ behavior: "smooth", block: "center" });
    } else if (tab === "pending") {
      setTab("all"); // already decided: it is listed under All
    } else {
      focused.current = true;
    }
  }, [focusId, items, tab]);

  const respond = async (a: Approval, approve: boolean) => {
    setBusyId(a.id);
    try {
      await api.respondApproval(a.id, approve, notes[a.id]);
      if (tab === "pending") setItems((current) => current?.filter((item) => item.id !== a.id) ?? current);
      toast.success(approve ? "Approved" : "Rejected");
      refresh();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Could not record your decision.");
    } finally {
      setBusyId(null);
    }
  };

  const askJJRevise = async (a: Approval) => {
    const instruction = revising[a.id]?.trim();
    if (!instruction) return;
    setRevisingBusyId(a.id);
    try {
      await api.chatReviseApproval(a.id, instruction);
      setRevising((m) => ({ ...m, [a.id]: "" }));
      setReviseOpen((m) => ({ ...m, [a.id]: false }));
      toast.success("JJ revised the content! Review the updated pitch below.");
      refresh();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Could not revise with JJ.");
    } finally {
      setRevisingBusyId(null);
    }
  };

  const saveEdit = async (a: Approval) => {
    setBusyId(a.id);
    try {
      await api.editApproval(a.id, editing[a.id] ?? "");
      setEditing(({ [a.id]: _gone, ...rest }) => rest);
      toast.success("Draft updated. Approve it when you are happy.");
      refresh();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Could not save your edit.");
    } finally {
      setBusyId(null);
    }
  };

  const respondAll = async (approve: boolean) => {
    if (!items || items.length === 0 || bulkBusy) return;
    setBulkBusy(true);
    try {
      const res = await api.batchRespondApprovals(approve);
      toast.success(approve ? `Approved all ${res.approved} actions` : `Rejected all ${res.rejected} actions`);
      refresh();
    } catch {
      try {
        const pending = items.filter((a) => a.status === "PENDING");
        await Promise.allSettled(pending.map((a) => api.respondApproval(a.id, approve, "Bulk " + (approve ? "approved" : "rejected"))));
        toast.success(approve ? `Approved ${pending.length} actions` : `Rejected ${pending.length} actions`);
        refresh();
      } catch (err) {
        toast.error(err instanceof Error ? err.message : "Could not complete bulk decision.");
      }
    } finally {
      setBulkBusy(false);
    }
  };

  // Step 1.5: Batch selection
  const toggleSelect = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const selectHighConfidence = () => {
    if (!items) return;
    const pending = items.filter((a) => a.status === "PENDING");
    const high = pending.filter((a) => {
      const p = a.action_payload as Record<string, unknown> | undefined;
      const score = typeof p?.confidence === "number" ? p.confidence : (typeof p?.score === "number" ? p.score : 0);
      return a.risk_level === "LOW" || score >= 0.85;
    });
    setSelectedIds(new Set(high.map((a) => a.id)));
    toast.info(`Selected ${high.length} high-confidence approvals`);
  };

  const runBatchApprove = async () => {
    if (selectedIds.size === 0 || batchRunning) return;
    setBatchRunning(true);
    const ids = Array.from(selectedIds);
    let done = 0;
    setBatchProgress({ current: 0, total: ids.length });
    for (const id of ids) {
      try {
        await api.respondApproval(id, true);
        done++;
        setBatchProgress({ current: done, total: ids.length });
        setSelectedIds((prev) => {
          const next = new Set(prev);
          next.delete(id);
          return next;
        });
      } catch (err) {
        toast.error(`Stopped on error: ${err instanceof Error ? err.message : "Approval failed"}`);
        break; // RFC: stop on the first error
      }
    }
    setBatchRunning(false);
    setBatchProgress(null);
    refresh();
  };

  const selectSimilar = (actionType: string) => {
    if (!items) return;
    const matching = items.filter((a) => a.status === "PENDING" && a.action_type === actionType);
    setSelectedIds(new Set(matching.map((a) => a.id)));
    toast.info(`Selected ${matching.length} similar items`);
  };

  const runGroupRevise = async () => {
    const instruction = groupReviseInstruction.trim();
    if (!instruction || selectedIds.size === 0 || groupReviseBusy) return;
    setGroupReviseBusy(true);
    try {
      const res = await api.batchReviseApprovals(Array.from(selectedIds), instruction);
      if (res.failed === 0) {
        toast.success(`JJ revised all ${res.revised} selected drafts!`);
      } else {
        toast.warning(`Revised ${res.revised} of ${res.total} drafts (${res.failed} failed).`);
      }
      setGroupReviseInstruction("");
      setGroupReviseOpen(false);
      setSelectedIds(new Set());
      refresh();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Could not revise selected drafts.");
    } finally {
      setGroupReviseBusy(false);
    }
  };

  // Step 1.5: Suggestions
  const acceptSuggestion = async (key: string) => {
    try {
      await api.acceptPermissionSuggestion(key);
      setSuggestions((prev) => prev.filter((s) => s.key !== key));
      toast.success("Auto-approval rule accepted. Future matching actions will run automatically.");
      refresh();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Could not accept suggestion.");
    }
  };

  const dismissSuggestion = async (key: string) => {
    try {
      await api.dismissPermissionSuggestion(key, false);
      setSuggestions((prev) => prev.filter((s) => s.key !== key));
      toast.success("Suggestion dismissed for 14 days.");
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Could not dismiss suggestion.");
    }
  };

  // Step 1.5: Keyboard shortcuts
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const activeEl = document.activeElement;
      const isInput =
        activeEl instanceof HTMLInputElement ||
        activeEl instanceof HTMLTextAreaElement ||
        Boolean((activeEl as HTMLElement)?.isContentEditable);

      const action = parseHotkey(e.key, {
        ctrl: e.ctrlKey,
        meta: e.metaKey,
        alt: e.altKey,
        isInput,
      });

      if (!action) return;

      const visible = items
        ? [...items].sort((a, b) => {
            const aIsJob = isApplicationApproval(a.action_type) ? 0 : 1;
            const bIsJob = isApplicationApproval(b.action_type) ? 0 : 1;
            if (aIsJob !== bIsJob) return aIsJob - bIsJob;
            return new Date(b.created_at).getTime() - new Date(a.created_at).getTime();
          })
        : [];
      const itemIds = visible.map((a) => a.id);

      if (action.type === "TOGGLE_HELP") {
        e.preventDefault();
        setHelpOpen((o) => !o);
        return;
      }
      if (action.type === "CANCEL_EDIT") {
        if (helpOpen) {
          e.preventDefault();
          setHelpOpen(false);
        }
        return;
      }

      if (itemIds.length === 0) return;

      switch (action.type) {
        case "MOVE_NEXT": {
          e.preventDefault();
          const curr = focusId ? itemIds.indexOf(focusId) : -1;
          const nextIdx = curr < itemIds.length - 1 ? curr + 1 : 0;
          const nextId = itemIds[nextIdx];
          setFocusId(nextId);
          document.getElementById(`approval-${nextId}`)?.scrollIntoView({ behavior: "smooth", block: "nearest" });
          break;
        }
        case "MOVE_PREV": {
          e.preventDefault();
          const curr = focusId ? itemIds.indexOf(focusId) : -1;
          const prevIdx = curr > 0 ? curr - 1 : itemIds.length - 1;
          const prevId = itemIds[prevIdx];
          setFocusId(prevId);
          document.getElementById(`approval-${prevId}`)?.scrollIntoView({ behavior: "smooth", block: "nearest" });
          break;
        }
        case "APPROVE_CURRENT": {
          e.preventDefault();
          const curr = visible.find((a) => a.id === focusId) ?? (visible[0]?.status === "PENDING" ? visible[0] : null);
          if (curr && curr.status === "PENDING" && busyId !== curr.id) {
            const currIdx = itemIds.indexOf(curr.id);
            const nextId = currIdx < itemIds.length - 1 ? itemIds[currIdx + 1] : null;
            void respond(curr, true);
            if (nextId) {
              setFocusId(nextId);
              document.getElementById(`approval-${nextId}`)?.scrollIntoView({ behavior: "smooth", block: "nearest" });
            }
          }
          break;
        }
        case "DECLINE_CURRENT": {
          e.preventDefault();
          const curr = visible.find((a) => a.id === focusId) ?? (visible[0]?.status === "PENDING" ? visible[0] : null);
          if (curr && curr.status === "PENDING" && busyId !== curr.id) {
            const currIdx = itemIds.indexOf(curr.id);
            const nextId = currIdx < itemIds.length - 1 ? itemIds[currIdx + 1] : null;
            void respond(curr, false);
            if (nextId) {
              setFocusId(nextId);
              document.getElementById(`approval-${nextId}`)?.scrollIntoView({ behavior: "smooth", block: "nearest" });
            }
          }
          break;
        }
        case "EDIT_CURRENT": {
          e.preventDefault();
          const curr = visible.find((a) => a.id === focusId) ?? visible[0];
          if (curr && curr.status === "PENDING") {
            const d = draftOf(curr);
            const text = d?.text ?? "";
            setEditing((m) => ({ ...m, [curr.id]: text }));
          }
          break;
        }
      }
    };

    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [items, focusId, helpOpen, busyId]);

  return (
    <PageContainer className="max-w-3xl">
      <PageHeader
        title="Approvals"
        description="Actions your team wants a yes or no on before going ahead."
        actions={
          <Button
            variant="outline"
            size="sm"
            className="h-8 gap-1.5 text-xs text-muted-foreground cursor-pointer"
            onClick={() => setHelpOpen(true)}
          >
            <Keyboard className="size-3.5" /> Shortcuts (?)
          </Button>
        }
      />

      {suggestions.length > 0 && (
        <div className="mb-4 rounded-xl border border-primary/40 bg-primary/10 p-4 shadow-xs" data-testid="permission-suggestion-banner">
          <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div className="flex items-start gap-2.5">
              <ShieldCheck className="mt-0.5 size-5 shrink-0 text-primary" />
              <div>
                <p className="text-sm font-semibold text-foreground">
                  Permission memory suggestion
                </p>
                <p className="mt-0.5 text-xs text-muted-foreground leading-relaxed">
                  You approved {suggestions[0].consecutive_unedited_approvals} consecutive actions for &ldquo;{suggestions[0].key}&rdquo; without changes. Auto-approve future matching actions?
                </p>
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <Button
                size="sm"
                variant="ghost"
                onClick={() => dismissSuggestion(suggestions[0].key)}
              >
                Dismiss
              </Button>
              <Button
                size="sm"
                className="bg-primary text-primary-foreground hover:bg-primary/90"
                onClick={() => acceptSuggestion(suggestions[0].key)}
              >
                Accept Rule
              </Button>
            </div>
          </div>
        </div>
      )}

      <Tabs value={tab} onValueChange={(v) => setTab(v as "pending" | "all")} className="mb-4">
        <TabsList className="h-auto gap-1 bg-transparent p-0">
          {[
            ["pending", "Waiting"],
            ["all", "History"],
          ].map(([v, label]) => (
            <TabsTrigger
              key={v}
              value={v}
              className="h-10 rounded-full border px-4 data-[state=active]:border-primary data-[state=active]:bg-accent"
            >
              {label}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>

      {error && <ErrorNote message={error} />}

      {items === null ? (
        <div className="space-y-3">
          <Skeleton className="h-36 w-full rounded-xl" />
          <Skeleton className="h-36 w-full rounded-xl" />
        </div>
      ) : items.length === 0 ? (
        <EmptyState
          icon={<ShieldCheck />}
          title={tab === "pending" ? "Nothing needs your approval" : "No approvals yet"}
          description="When a task wants to do something risky, it will ask here first."
        />
      ) : (
        <div className="space-y-4">
          {tab === "pending" && items && items.length > 0 && (
            <div className="rounded-2xl border-2 border-primary/30 bg-primary/5 p-4 sm:p-5 shadow-sm">
              <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
                <div className="space-y-1">
                  <div className="flex items-center gap-2">
                    <span className="flex size-7 items-center justify-center rounded-full bg-primary/20 text-primary">
                      <CheckCheck className="size-4" />
                    </span>
                    <h3 className="text-base font-semibold text-foreground">
                      Allow All Actions
                    </h3>
                    <span className="rounded-full bg-primary/20 px-2 py-0.5 text-xs font-semibold text-primary">
                      {items.length} loaded
                    </span>
                  </div>
                  <p className="text-xs sm:text-sm text-muted-foreground">
                    Approve and execute all queued decisions at once, or review and decide individually below.
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  <Button
                    variant="outline"
                    className="h-10 text-muted-foreground hover:text-destructive"
                    disabled={bulkBusy || busyId !== null}
                    onClick={() => respondAll(false)}
                  >
                    <X className="size-4" /> Reject All
                  </Button>
                  <Button
                    className="h-10 bg-primary font-medium text-primary-foreground shadow-sm hover:bg-primary/90"
                    disabled={bulkBusy || busyId !== null}
                    onClick={() => respondAll(true)}
                  >
                    {bulkBusy ? <Loader2 className="size-4 animate-spin" /> : <CheckCheck className="size-4" />}
                    Allow All ({items.length})
                  </Button>
                </div>
              </div>
            </div>
          )}

          <ul className="space-y-4">
          {[...items].sort((a, b) => {
            // Show Phase 1 (JOB_APPLY) first so user can apply to the portal before messaging
            const aIsJob = isApplicationApproval(a.action_type) ? 0 : 1;
            const bIsJob = isApplicationApproval(b.action_type) ? 0 : 1;
            if (aIsJob !== bIsJob) return aIsJob - bIsJob;
            return new Date(b.created_at).getTime() - new Date(a.created_at).getTime();
          }).map((a) => {
            const pending = a.status === "PENDING";
            const isJobApply = isApplicationApproval(a.action_type);
            return (
              <li
                key={a.id}
                id={`approval-${a.id}`}
                tabIndex={0}
                aria-keyshortcuts="j k A E D ?"
                className={`space-y-3 rounded-xl border bg-card p-4 sm:p-5 shadow-xs scroll-mt-20 outline-none transition-all ${
                  a.id === focusId ? "ring-2 ring-primary ring-offset-2" : ""
                }`}
                onClick={() => setFocusId(a.id)}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    {pending && (
                      <button
                        type="button"
                        aria-label={selectedIds.has(a.id) ? "Deselect item" : "Select item"}
                        className="text-muted-foreground hover:text-foreground cursor-pointer focus:outline-none"
                        onClick={(e) => {
                          e.stopPropagation();
                          toggleSelect(a.id);
                        }}
                      >
                        {selectedIds.has(a.id) ? (
                          <CheckSquare className="size-4 text-primary" />
                        ) : (
                          <Square className="size-4" />
                        )}
                      </button>
                    )}
                    <RiskBadge risk={a.risk_level} autoApproved={a.status === "APPROVED" && Boolean(a.decision_reason && a.decision_reason.startsWith("auto-rule"))} />
                    <span className={`rounded-full px-2.5 py-0.5 text-xs font-semibold ${isJobApply ? "bg-primary/20 text-primary border border-primary/30" : "bg-muted text-muted-foreground"}`}>
                      {approvalKind(a.action_type).badge}
                    </span>
                    {pending && items && items.filter((x) => x.status === "PENDING" && x.action_type === a.action_type).length >= 2 && (
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          selectSimilar(a.action_type);
                        }}
                        className="rounded-full border border-primary/30 bg-primary/5 px-2 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/15 cursor-pointer"
                      >
                        Select all similar ({items.filter((x) => x.status === "PENDING" && x.action_type === a.action_type).length})
                      </button>
                    )}
                    {!pending && <StatusBadge status={a.status} />}
                  </div>
                  <span className="text-xs text-muted-foreground">{timeAgo(a.created_at)}</span>
                </div>
                <div>
                  <p className="text-base font-semibold leading-snug text-foreground">{a.summary}</p>
                  <p className="mt-1 text-xs text-muted-foreground">
                    {a.action_type.replaceAll("_", " ").toLowerCase()} ·{" "}
                    <Link href={`/tasks/${a.task_id}`} className="text-primary underline-offset-2 hover:underline">
                      View task details
                    </Link>
                  </p>
                  {a.decision_reason && <p className="mt-1 text-xs text-muted-foreground">Note: {a.decision_reason}</p>}
                </div>
                {(() => {
                  const tail = tailoringOf(a);
                  if (!tail) return null;
                  return (
                    <div className="space-y-3 rounded-xl border border-primary/30 bg-primary/5 p-4">
                      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border/60 pb-2">
                        <div className="flex items-center gap-2">
                          <span className="flex size-6 items-center justify-center rounded-full bg-primary/20 text-primary">
                            <Sparkles className="size-3.5" />
                          </span>
                          <span className="text-xs font-semibold uppercase tracking-wider text-primary">
                            Phase 1 Job Application Package
                          </span>
                        </div>
                        <div className="flex items-center gap-2">
                          {tail.tier && (
                            <span className="rounded-full bg-primary/10 px-2 py-0.5 text-xs font-semibold text-primary">
                              {tail.tier}
                            </span>
                          )}
                          {tail.stipend && (
                            <span className="rounded-full bg-muted px-2 py-0.5 text-xs font-mono font-medium text-foreground">
                              {tail.stipend}
                            </span>
                          )}
                        </div>
                      </div>

                      {/* Direct Apply Button & Resume Link */}
                      <div className="flex flex-wrap items-center gap-2 pt-1">
                        {(tail.job_link || tail.source_url) && (
                          <a
                            href={tail.job_link || tail.source_url}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="inline-flex items-center gap-1.5 rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground shadow-sm hover:bg-primary/90"
                          >
                            <ExternalLink className="size-3.5" />
                            Open Application Portal (Apply Here First)
                          </a>
                        )}
                        {tail.base_resume && (
                          <div className="flex items-center gap-1.5 rounded-lg border bg-background px-2.5 py-1 text-xs font-mono text-foreground">
                            <FileText className="size-3.5 text-muted-foreground" />
                            <span className="font-semibold">{tail.base_resume.split("/").pop()}</span>
                            <button
                              type="button"
                              onClick={() => {
                                navigator.clipboard.writeText(tail.base_resume);
                                toast.success("Copied resume path to clipboard");
                              }}
                              className="ml-1 inline-flex items-center gap-1 rounded bg-muted/60 px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
                              title={tail.base_resume}
                            >
                              <Copy className="size-3" />
                              Copy Path
                            </button>
                          </div>
                        )}
                        {tail.location && (
                          <span className="text-xs text-muted-foreground">
                            Location: {tail.location}
                          </span>
                        )}
                      </div>
                      {tail.base_resume && (
                        <p className="text-[11px] text-muted-foreground font-mono truncate" title={tail.base_resume}>
                          Resume location: {tail.base_resume}
                        </p>
                      )}

                      {/* Bullet Diff */}
                      {tail.bullet_diff && (
                        <div className="space-y-1">
                          <p className="text-xs font-semibold text-muted-foreground">Resume Bullet Highlights</p>
                          <div className="rounded-lg border bg-background/80 p-3 font-mono text-xs leading-relaxed text-foreground whitespace-pre-wrap">
                            {tail.bullet_diff}
                          </div>
                        </div>
                      )}

                      {/* Sourced Cover Note */}
                      {tail.cover_note && (
                        <div className="space-y-1">
                          <p className="text-xs font-semibold text-muted-foreground">
                            Cover Pitch
                          </p>
                          <div className="rounded-lg border bg-background/80 p-3 text-xs leading-relaxed text-foreground whitespace-pre-wrap">
                            {tail.cover_note}
                          </div>
                        </div>
                      )}

                      {/* Screening Answers */}
                      {Object.keys(tail.screening_answers).length > 0 && (
                        <div className="space-y-2">
                          <p className="text-xs font-semibold text-muted-foreground">Screening Answers</p>
                          <div className="space-y-2 rounded-lg border bg-background/80 p-3 text-xs">
                            {Object.entries(tail.screening_answers).map(([q, ans], i) => (
                              <div key={i} className="border-b border-border/40 pb-2 last:border-b-0 last:pb-0">
                                <p className="font-medium text-foreground">Q: {q}</p>
                                <p className="mt-0.5 text-muted-foreground">A: {ans}</p>
                              </div>
                            ))}
                          </div>
                        </div>
                      )}
                    </div>
                  );
                })()}
                {(() => {
                  const info = a.action_type === PACKAGE_ACTION ? packageApprovalInfo(a.action_payload) : null;
                  const pid = a.action_type === PACKAGE_ACTION ? packageIdOfApproval(a.action_payload) : null;
                  if (!info || !pid) return null;
                  return (
                    <div className="space-y-2 rounded-xl border border-primary/30 bg-primary/5 p-3.5" data-testid="package-approval">
                      <p className="text-sm">
                        <strong>{info.role}</strong> at <strong>{info.company}</strong>
                      </p>
                      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                        {info.resume && (
                          <span className="inline-flex items-center gap-1 font-mono">
                            <FileText className="size-3" />
                            {resumeName(info.resume)}
                          </span>
                        )}
                        {info.projects.length > 0 && <span>Projects: {info.projects.join(", ")}</span>}
                      </div>
                      <div className="flex flex-wrap gap-2">
                        <Button size="sm" variant="outline" onClick={() => setPackageOpen({ id: pid, title: `${info.role} at ${info.company}` })}>
                          <FileText className="size-3.5" /> Review the whole package
                        </Button>
                        {info.url && (
                          <a href={info.url} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 self-center text-xs font-medium text-primary hover:underline">
                            <ExternalLink className="size-3" /> Open posting
                          </a>
                        )}
                      </div>
                      <p className="text-xs text-muted-foreground">Approving accepts the package as written. It does not send anything.</p>
                    </div>
                  );
                })()}
                {isProposalApproval(a.action_type) && typeof (a.action_payload as { text?: unknown } | null)?.text === "string" && (
                  <div className="whitespace-pre-wrap rounded-lg border bg-muted/40 p-3.5 text-sm leading-relaxed text-foreground">
                    {(a.action_payload as { text: string }).text}
                  </div>
                )}
                {(() => {
                  const draft = draftOf(a);
                  if (!draft) return null;
                  const isEditing = a.id in editing;
                  return (
                    <div className="space-y-3 rounded-lg border bg-muted/40 p-3.5">
                      {/* Recipient Profile & Description Header */}
                      <div className="space-y-1.5 border-b border-border/50 pb-2.5">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-2">
                            <span className="font-semibold text-sm text-foreground">
                              {draft.contact || "Outreach Recipient"}
                            </span>
                            {draft.priority && (
                              <span className="rounded-full bg-accent px-2 py-0.5 text-[11px] font-medium text-accent-foreground">
                                {draft.priority}
                              </span>
                            )}
                          </div>
                          {draft.handle && (
                            <a
                              href={draft.handle}
                              target="_blank"
                              rel="noopener noreferrer"
                              className="inline-flex items-center gap-1 text-xs font-medium text-primary hover:underline"
                            >
                              <ExternalLink className="size-3" />
                              View LinkedIn Profile
                            </a>
                          )}
                        </div>

                        {/* Recipient Background & Why Chosen */}
                        {(draft.description || draft.affiliation) && (
                          <p className="text-xs text-muted-foreground leading-relaxed">
                            <span className="font-medium text-foreground/80">Background: </span>
                            {draft.description || draft.affiliation}
                          </p>
                        )}

                        {/* Company, Target Role, and Workflow Guidance */}
                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
                          {draft.company && draft.role && (
                            <span>Target: <strong className="text-foreground">{draft.company}</strong> ({draft.role})</span>
                          )}
                          {draft.resume_path && (
                            <span className="inline-flex items-center gap-1 font-mono">
                              <FileText className="size-3" />
                              Attached: {draft.resume_path.split("/").pop()}
                            </span>
                          )}
                        </div>

                        {draft.subject && (
                          <div className="flex items-center gap-2 pt-0.5 text-xs">
                            <span className="font-semibold text-foreground/80">Subject:</span>
                            <span className="font-medium text-foreground">{draft.subject}</span>
                          </div>
                        )}

                        {draft.attachments && draft.attachments.length > 0 && (
                          <div className="space-y-1 pt-1">
                            <div className="flex items-center gap-1 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
                              <Paperclip className="size-3" />
                              <span>Attachments ({draft.attachments.length})</span>
                            </div>
                            <div className="flex flex-wrap gap-2">
                              {draft.attachments.map((att, i) => (
                                <div
                                  key={i}
                                  className="inline-flex items-center gap-1.5 rounded-lg border bg-background px-2.5 py-1 text-xs font-mono text-foreground shadow-2xs"
                                  data-testid={`attachment-${i}`}
                                >
                                  <FileText className="size-3.5 text-primary" />
                                  <span className="font-medium">{att.name}</span>
                                  <span className="text-[11px] text-muted-foreground">({formatBytes(att.size)})</span>
                                  {att.url && (
                                    <a
                                      href={att.url}
                                      target="_blank"
                                      rel="noopener noreferrer"
                                      className="ml-1 inline-flex items-center text-primary hover:underline"
                                      title="Preview / Download"
                                    >
                                      <ExternalLink className="size-3" />
                                    </a>
                                  )}
                                </div>
                              ))}
                            </div>
                          </div>
                        )}

                        <div className="rounded-md bg-amber-500/10 px-2.5 py-1 text-[11px] text-amber-700 dark:text-amber-300">
                          <strong>Step 2 Notice:</strong> Apply to the job on the company portal first. Send this referral message after applying.
                        </div>
                      </div>

                      {/* Draft Body and Editor */}
                      {isEditing ? (
                        <>
                          <Textarea
                            aria-label="Edit the message"
                            rows={5}
                            value={editing[a.id]}
                            onChange={(e) => setEditing((m) => ({ ...m, [a.id]: e.target.value }))}
                          />
                          <div className="flex gap-2">
                            <Button size="sm" disabled={busyId === a.id || !editing[a.id]?.trim()} onClick={() => saveEdit(a)}>
                              Save draft
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() => setEditing(({ [a.id]: _gone, ...rest }) => rest)}
                            >
                              Cancel
                            </Button>
                          </div>
                        </>
                      ) : (
                        <>
                          {draft.template_text && draft.template_text !== draft.text ? (
                            <div className="text-sm leading-relaxed whitespace-pre-wrap font-sans" data-testid="diff-sentences">
                              {diffSentences(draft.template_text, draft.text).map((part, idx) => {
                                if (part.removed) return null;
                                if (part.added) {
                                  return (
                                    <span key={idx} className="rounded bg-emerald-500/15 text-emerald-800 dark:text-emerald-200 font-medium px-0.5">
                                      {part.value}
                                    </span>
                                  );
                                }
                                return (
                                  <span key={idx} className="text-muted-foreground">
                                    {part.value}
                                  </span>
                                );
                              })}
                            </div>
                          ) : (
                            <p className="whitespace-pre-wrap text-sm leading-relaxed text-foreground">{draft.text}</p>
                          )}
                          {pending && (
                            <Button size="sm" variant="outline" className="h-8" onClick={() => setEditing((m) => ({ ...m, [a.id]: draft.text }))}>
                              <Pencil className="size-3.5" /> Edit Message
                            </Button>
                          )}
                        </>
                      )}
                    </div>
                  );
                })()}
                {pending && (
                  <>
                    {a.action_type !== PACKAGE_ACTION && (
                    <div className="flex flex-wrap items-center gap-2 pt-1">
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-8 gap-1.5 border-primary/40 bg-primary/5 text-primary hover:bg-primary/10"
                        onClick={() => setReviseOpen((m) => ({ ...m, [a.id]: !m[a.id] }))}
                      >
                        <Sparkles className="size-3.5 text-primary" />
                        {reviseOpen[a.id] ? "Close Revision Chat" : "Revise with JJ"}
                      </Button>
                    </div>
                    )}

                    {reviseOpen[a.id] && (
                      <div className="space-y-2 rounded-xl border border-primary/30 bg-primary/5 p-3.5 shadow-xs">
                        <div className="flex items-center gap-2">
                          <Sparkles className="size-4 text-primary" />
                          <span className="text-xs font-semibold uppercase tracking-wider text-primary">
                            Chat with JJ to Improve Pitch & Content
                          </span>
                        </div>
                        <p className="text-xs text-muted-foreground">
                          Tell JJ what to change (e.g., &quot;make it more concise&quot;, &quot;emphasize ComputeHive over LabTutor&quot;, &quot;highlight SGLang documentation work&quot;).
                        </p>
                        <Textarea
                          placeholder="Ask JJ to revise or tweak this pitch..."
                          rows={2}
                          value={revising[a.id] ?? ""}
                          onChange={(e) => setRevising((m) => ({ ...m, [a.id]: e.target.value }))}
                          className="text-xs bg-background/90"
                        />
                        <div className="flex justify-end gap-2">
                          <Button
                            size="sm"
                            variant="ghost"
                            className="h-8 text-xs"
                            onClick={() => setReviseOpen((m) => ({ ...m, [a.id]: false }))}
                          >
                            Cancel
                          </Button>
                          <Button
                            size="sm"
                            className="h-8 gap-1.5 text-xs"
                            disabled={revisingBusyId === a.id || !revising[a.id]?.trim()}
                            onClick={() => askJJRevise(a)}
                          >
                            {revisingBusyId === a.id ? <Loader2 className="size-3.5 animate-spin" /> : <Sparkles className="size-3.5" />}
                            Revise Draft
                          </Button>
                        </div>
                      </div>
                    )}

                    <Input
                      aria-label="Note for this decision"
                      placeholder="Add a note (optional)"
                      className="h-11"
                      value={notes[a.id] ?? ""}
                      onChange={(e) => setNotes((n) => ({ ...n, [a.id]: e.target.value }))}
                    />
                    <div className="grid grid-cols-2 gap-2">
                      <Button variant="outline" className="h-11" disabled={busyId === a.id} onClick={() => respond(a, false)}>
                        <X /> Reject
                      </Button>
                      <Button className="h-11" disabled={busyId === a.id} onClick={() => respond(a, true)}>
                        {busyId === a.id ? <Loader2 className="animate-spin" /> : <Check />} {approvalKind(a.action_type).approve}
                      </Button>
                    </div>
                  </>
                )}
              </li>
            );
          })}
        </ul>
        {hasMore && <div className="flex justify-center py-3"><Button variant="outline" disabled={loadingMore} onClick={loadOlder}>{loadingMore && <Loader2 className="animate-spin" />}Load older approvals</Button></div>}
      </div>
    )}

    {/* Step 1.5: Batch Bar shown when >= 2 items selected */}
    {selectedIds.size >= 2 && (
      <div
        data-testid="approvals-batch-bar"
        className="fixed bottom-6 left-1/2 z-40 -translate-x-1/2 flex items-center gap-3 rounded-full border border-primary/30 bg-card/95 px-5 py-3 shadow-xl backdrop-blur-md"
      >
        <span className="text-sm font-semibold text-foreground whitespace-nowrap">
          {selectedIds.size} selected
        </span>
        {batchProgress && (
          <span className="text-xs text-muted-foreground whitespace-nowrap">
            Approving {batchProgress.current} of {batchProgress.total}...
          </span>
        )}
        <Button
          size="sm"
          variant="outline"
          className="h-8 text-xs cursor-pointer"
          onClick={selectHighConfidence}
          disabled={batchRunning}
        >
          Select high-confidence
        </Button>
        <Button
          size="sm"
          variant="ghost"
          className="h-8 text-xs cursor-pointer"
          onClick={() => setSelectedIds(new Set())}
          disabled={batchRunning}
        >
          Clear
        </Button>
        <Button
          size="sm"
          variant="outline"
          className="h-8 gap-1.5 border-primary/40 bg-primary/5 text-xs text-primary hover:bg-primary/10 cursor-pointer"
          onClick={() => setGroupReviseOpen(true)}
          disabled={batchRunning || groupReviseBusy}
        >
          <Sparkles className="size-3.5" />
          Revise with JJ
        </Button>
        <Button
          size="sm"
          className="h-8 bg-primary text-xs font-medium text-primary-foreground hover:bg-primary/90 cursor-pointer"
          disabled={batchRunning || groupReviseBusy}
          onClick={runBatchApprove}
        >
          {batchRunning ? <Loader2 className="size-3.5 animate-spin" /> : <Check className="size-3.5" />}
          Approve selected ({selectedIds.size})
        </Button>
      </div>
    )}

    {groupReviseOpen && (
      <div
        data-testid="group-revise-modal"
        role="dialog"
        aria-modal="true"
        aria-label="Grouped Draft Revision"
        className="fixed inset-0 z-50 flex items-center justify-center bg-background/80 backdrop-blur-xs p-4"
      >
        <div className="w-full max-w-lg rounded-2xl border border-primary/30 bg-card p-6 shadow-2xl space-y-4">
          <div className="flex items-center justify-between border-b pb-3">
            <div className="flex items-center gap-2">
              <Sparkles className="size-5 text-primary" />
              <h3 className="text-base font-semibold text-foreground">
                Grouped Draft Revision ({selectedIds.size} selected)
              </h3>
            </div>
            <Button
              size="sm"
              variant="ghost"
              className="h-8 w-8 p-0"
              disabled={groupReviseBusy}
              onClick={() => setGroupReviseOpen(false)}
            >
              <X className="size-4" />
            </Button>
          </div>
          <p className="text-xs text-muted-foreground">
            Give JJ one instruction to fix the same mistake or apply the same formatting across all {selectedIds.size} selected drafts.
          </p>
          <Textarea
            placeholder="e.g., add EchoTales details as well, and put ComputeHive and EchoTales on separate lines..."
            rows={4}
            value={groupReviseInstruction}
            onChange={(e) => setGroupReviseInstruction(e.target.value)}
            disabled={groupReviseBusy}
            className="text-sm bg-background/90"
          />
          <div className="flex justify-end gap-2">
            <Button
              size="sm"
              variant="ghost"
              disabled={groupReviseBusy}
              onClick={() => setGroupReviseOpen(false)}
            >
              Cancel
            </Button>
            <Button
              size="sm"
              className="gap-1.5"
              disabled={groupReviseBusy || !groupReviseInstruction.trim() || selectedIds.size === 0}
              onClick={runGroupRevise}
            >
              {groupReviseBusy ? <Loader2 className="size-3.5 animate-spin" /> : <Sparkles className="size-3.5" />}
              {groupReviseBusy ? `Revising ${selectedIds.size} drafts...` : `Revise ${selectedIds.size} Drafts`}
            </Button>
          </div>
        </div>
      </div>
    )}

    {/* Step 1.5: Keyboard Shortcuts Help Modal */}
    {helpOpen && (
      <div
        data-testid="hotkeys-modal"
        role="dialog"
        aria-modal="true"
        aria-label="Keyboard Shortcuts"
        className="fixed inset-0 z-50 flex items-center justify-center bg-background/80 backdrop-blur-xs p-4"
      >
        <div className="w-full max-w-md rounded-2xl border bg-card p-6 shadow-2xl space-y-4">
          <div className="flex items-center justify-between border-b pb-3">
            <div className="flex items-center gap-2">
              <Keyboard className="size-5 text-primary" />
              <h3 className="text-lg font-semibold text-foreground">Keyboard Shortcuts</h3>
            </div>
            <Button size="sm" variant="ghost" className="h-7 w-7 p-0 cursor-pointer" onClick={() => setHelpOpen(false)}>
              <X className="size-4" />
            </Button>
          </div>
          <dl className="grid grid-cols-2 gap-y-2.5 text-sm">
            <dt className="text-muted-foreground">
              <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">j</kbd> / <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">↓</kbd>
            </dt>
            <dd className="text-foreground">Next approval</dd>

            <dt className="text-muted-foreground">
              <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">k</kbd> / <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">↑</kbd>
            </dt>
            <dd className="text-foreground">Previous approval</dd>

            <dt className="text-muted-foreground">
              <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">A</kbd>
            </dt>
            <dd className="text-foreground">Approve and advance</dd>

            <dt className="text-muted-foreground">
              <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">E</kbd>
            </dt>
            <dd className="text-foreground">Edit message inline</dd>

            <dt className="text-muted-foreground">
              <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">D</kbd>
            </dt>
            <dd className="text-foreground">Decline and skip</dd>

            <dt className="text-muted-foreground">
              <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">?</kbd>
            </dt>
            <dd className="text-foreground">Toggle this help</dd>

            <dt className="text-muted-foreground">
              <kbd className="rounded border bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">Esc</kbd>
            </dt>
            <dd className="text-foreground">Cancel edit / close modal</dd>
          </dl>
          <div className="pt-2 flex justify-end">
            <Button size="sm" onClick={() => setHelpOpen(false)}>Got it</Button>
          </div>
        </div>
      </div>
    )}

    <PackageDialog
      open={packageOpen !== null}
      onOpenChange={(o) => !o && setPackageOpen(null)}
      title={packageOpen?.title ?? "Application package"}
      packageId={packageOpen?.id}
      onChanged={refresh}
    />
  </PageContainer>
);
}
