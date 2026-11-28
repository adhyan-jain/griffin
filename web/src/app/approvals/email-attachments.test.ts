import { describe, expect, it } from "vitest";
import type { Approval } from "@/lib/api";

function formatBytes(b: number): string {
  if (b < 1024) return `${b} B`;
  if (b < 1024 * 1024) return `${(b / 1024).toFixed(1)} KB`;
  return `${(b / (1024 * 1024)).toFixed(1)} MB`;
}

function approvalKind(actionType: string): { badge: string; approve: string } {
  if (actionType === "JOB_APPLY") return { badge: "Phase 1: Apply to Portal First", approve: "Approve & Auto-Apply" };
  if (actionType === "apply_draft") return { badge: "Application draft", approve: "Approve and submit" };
  if (actionType === "application_package") return { badge: "Application package", approve: "Approve package" };
  if (actionType === "task_proposal") return { badge: "Proposed by JJ", approve: "Approve & run" };
  if (actionType.startsWith("host_action:email") || actionType === "send_email") {
    return { badge: "Email Outreach", approve: "Approve & Send Email" };
  }
  return { badge: "Phase 2: Referral Follow-Up", approve: "Approve & Send" };
}

describe("formatBytes", () => {
  it("formats small bytes correctly", () => {
    expect(formatBytes(500)).toBe("500 B");
    expect(formatBytes(1023)).toBe("1023 B");
  });

  it("formats kilobytes correctly", () => {
    expect(formatBytes(1024)).toBe("1.0 KB");
    expect(formatBytes(250 * 1024)).toBe("250.0 KB");
  });

  it("formats megabytes correctly", () => {
    expect(formatBytes(1024 * 1024)).toBe("1.0 MB");
    expect(formatBytes(7.5 * 1024 * 1024)).toBe("7.5 MB");
  });
});

describe("approvalKind for email actions", () => {
  it("returns Email Outreach badge and Approve & Send Email for email actions", () => {
    const k1 = approvalKind("send_email");
    expect(k1.badge).toBe("Email Outreach");
    expect(k1.approve).toBe("Approve & Send Email");

    const k2 = approvalKind("host_action:email:abc123def456");
    expect(k2.badge).toBe("Email Outreach");
    expect(k2.approve).toBe("Approve & Send Email");
  });
});
