import { createElement, act } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it, beforeEach, afterEach, vi } from "vitest";
import { LiveConsole } from "./live-console";
import { api, type BoardCard, type TaskEventStreamResponse } from "@/lib/api";

describe("LiveConsole", () => {
  let host: HTMLDivElement;
  let root: ReturnType<typeof createRoot>;

  beforeEach(() => {
    (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    vi.restoreAllMocks();
  });

  const sampleCard: BoardCard = {
    task_id: "task-123",
    title: "Run integration suite",
    manager: "Code",
    status: "COMPLETED",
    leased_by: "ec2-brain-1",
    current_step: "Running tests",
    started_at: "2026-11-29T10:00:00.000Z",
    risk: "reversible",
  };

  it("renders nothing when card is null", () => {
    act(() => {
      root.render(createElement(LiveConsole, { card: null, onClose: () => {} }));
    });
    expect(document.body.innerHTML).not.toContain("Console stream");
  });

  it("streams task events, renders stdout/stderr/steps, and toggles tool_call details", async () => {
    const streamPayload: TaskEventStreamResponse = {
      events: [
        {
          id: 1,
          seq: 1,
          task_id: "task-123",
          kind: "step_start",
          payload: { step: "Run tests" },
          created_at: "2026-11-29T10:00:01.000Z",
        },
        {
          id: 2,
          seq: 2,
          task_id: "task-123",
          kind: "stdout",
          payload: { text: "PASS internal/agent" },
          created_at: "2026-11-29T10:00:02.000Z",
        },
        {
          id: 3,
          seq: 3,
          task_id: "task-123",
          kind: "stderr",
          payload: { text: "warning: slow query" },
          created_at: "2026-11-29T10:00:03.000Z",
        },
        {
          id: 4,
          seq: 4,
          task_id: "task-123",
          kind: "tool_call",
          payload: { tool: "shell_exec", args: { cmd: "go test ./..." } },
          created_at: "2026-11-29T10:00:04.000Z",
        },
        {
          id: 5,
          seq: 5,
          task_id: "task-123",
          kind: "step_end",
          payload: { step: "Run tests" },
          created_at: "2026-11-29T10:00:05.500Z",
        },
      ],
      next: 5,
    };

    const spy = vi
      .spyOn(api, "streamTaskEvents")
      .mockResolvedValueOnce(streamPayload)
      .mockResolvedValue({ events: [], next: 5 });

    await act(async () => {
      root.render(createElement(LiveConsole, { card: sampleCard, onClose: () => {} }));
    });
    // Flush microtasks for async poll loop
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(spy).toHaveBeenCalled();
    const html = document.body.innerHTML;
    expect(html).toContain("Run integration suite");
    expect(html).toContain("EC2");
    expect(html).toContain("PASS internal/agent");
    expect(html).toContain("warning: slow query");
    expect(html).toContain("shell_exec");
    expect(html).toContain("4.5s");
    // Tool arguments are collapsed initially
    expect(html).not.toContain("go test ./...");

    // Click tool call toggle to expand
    const toolBtn = document.querySelector('[data-testid="tool-call-row"] button') as HTMLButtonElement | null;
    expect(toolBtn).not.toBeNull();
    await act(async () => {
      toolBtn!.click();
    });
    expect(document.body.innerHTML).toContain("go test ./...");
  });
});
