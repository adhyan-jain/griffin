import { describe, expect, it } from "vitest";
import {
  BOARD_COLUMNS,
  formatElapsed,
  formatLeaseHolder,
  groupBoardColumns,
  waitingReasonLabel,
} from "./workforce-board";
import type { WorkforceBoard } from "./api";

describe("workforce-board helpers", () => {
  it("formats lease holders into readable device labels", () => {
    expect(formatLeaseHolder(null)).toBeNull();
    expect(formatLeaseHolder("  ")).toBeNull();
    expect(formatLeaseHolder("ec2-brain-1")).toBe("EC2");
    expect(formatLeaseHolder("laptop-adhyan")).toBe("Laptop");
    expect(formatLeaseHolder("phone-cph2619")).toBe("Phone");
    expect(formatLeaseHolder("JJ_ORCHESTRATOR")).toBe("JJ");
    expect(formatLeaseHolder("worker-42")).toBe("worker-42");
  });

  it("formats elapsed durations", () => {
    const base = Date.parse("2026-11-29T10:00:00.000Z");
    expect(formatElapsed(null, base)).toBeNull();
    expect(formatElapsed("not-a-date", base)).toBeNull();
    expect(formatElapsed("2026-11-29T09:59:42.000Z", base)).toBe("18s");
    expect(formatElapsed("2026-11-29T09:56:55.000Z", base)).toBe("3m 05s");
    expect(formatElapsed("2026-11-29T08:50:00.000Z", base)).toBe("1h 10m");
  });

  it("maps waiting statuses to concise labels", () => {
    expect(waitingReasonLabel("AWAITING_APPROVAL")).toBe("Approval");
    expect(waitingReasonLabel("BLOCKED_AWAITING_INPUT")).toBe("Roadblock");
    expect(waitingReasonLabel("WAITING_FOR_DEPENDENCY")).toBe("Dependency");
    expect(waitingReasonLabel("RUNNING")).toBeNull();
  });

  it("groups board columns in Kanban order", () => {
    const board: WorkforceBoard = {
      columns: {
        queued: [
          {
            task_id: "t1",
            title: "Queued task",
            manager: "JJ",
            status: "QUEUED",
            risk: "safe",
          },
        ],
        running: [],
        waiting: [],
        done_today: [],
        failed: [],
      },
    };
    const grouped = groupBoardColumns(board);
    expect(grouped.map((g) => g.meta.key)).toEqual(BOARD_COLUMNS.map((c) => c.key));
    expect(grouped[0].cards).toHaveLength(1);
    expect(grouped[0].cards[0].task_id).toBe("t1");
  });
});
