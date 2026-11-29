import type { BoardCard, WorkforceBoard } from "@/lib/api";

export type BoardColumnKey = keyof WorkforceBoard["columns"];

export interface BoardColumnMeta {
  key: BoardColumnKey;
  label: string;
  emptyText: string;
}

export const BOARD_COLUMNS: BoardColumnMeta[] = [
  { key: "queued", label: "Queued", emptyText: "No tasks queued" },
  { key: "running", label: "Running", emptyText: "Nothing running right now" },
  { key: "waiting", label: "Waiting", emptyText: "No approvals or roadblocks" },
  { key: "done_today", label: "Done today", emptyText: "No tasks completed today" },
  { key: "failed", label: "Failed", emptyText: "No failures today" },
];

export function formatLeaseHolder(leasedBy?: string | null): string | null {
  if (!leasedBy) return null;
  const raw = leasedBy.trim();
  if (!raw) return null;
  const lower = raw.toLowerCase();
  if (lower.includes("ec2") || lower.includes("cloud") || lower.includes("brain")) return "EC2";
  if (lower.includes("laptop") || lower.includes("mac") || lower.includes("desktop")) return "Laptop";
  if (lower.includes("phone") || lower.includes("android") || lower.includes("cph")) return "Phone";
  if (lower === "jj_orchestrator") return "JJ";
  return raw;
}

export function formatElapsed(startedAt?: string | null, nowMs: number = Date.now()): string | null {
  if (!startedAt) return null;
  const startMs = Date.parse(startedAt);
  if (Number.isNaN(startMs)) return null;
  const totalSec = Math.max(0, Math.floor((nowMs - startMs) / 1000));
  if (totalSec < 60) return `${totalSec}s`;
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  if (mins < 60) return `${mins}m ${secs.toString().padStart(2, "0")}s`;
  const hrs = Math.floor(mins / 60);
  const remMins = mins % 60;
  return `${hrs}h ${remMins.toString().padStart(2, "0")}m`;
}

export function waitingReasonLabel(status: string): string | null {
  switch (status) {
    case "AWAITING_APPROVAL":
      return "Approval";
    case "BLOCKED_AWAITING_INPUT":
      return "Roadblock";
    case "WAITING_FOR_DEPENDENCY":
      return "Dependency";
    case "BLOCKED_AWAITING_PROVIDER":
      return "Provider";
    default:
      return null;
  }
}

export function groupBoardColumns(board?: WorkforceBoard | null): Array<{ meta: BoardColumnMeta; cards: BoardCard[] }> {
  return BOARD_COLUMNS.map((meta) => ({
    meta,
    cards: board?.columns?.[meta.key] ?? [],
  }));
}
