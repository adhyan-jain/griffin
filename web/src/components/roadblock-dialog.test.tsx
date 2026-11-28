import { createElement, act } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it, beforeEach, afterEach } from "vitest";
import { RoadblockDialog, type RoadblockDialogProps } from "./roadblock-dialog";
import type { Roadblock } from "@/lib/api";

describe("RoadblockDialog", () => {
  let host: HTMLDivElement;
  let root: ReturnType<typeof createRoot>;

  beforeEach(() => {
    (globalThis as any).IS_REACT_ACT_ENVIRONMENT = true;
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    document.body.innerHTML = "";
  });

  const render = (props: RoadblockDialogProps) => {
    act(() => {
      root.render(createElement(RoadblockDialog, props));
    });
    return document.body.innerHTML;
  };
  const baseRoadblock: Roadblock = {
    id: "rb-123",
    task_id: "task-456",
    question: "Do you want single-AZ or multi-AZ deployment?",
    options: ["Single-AZ", "Multi-AZ"],
    allows_custom_input: true,
    default_option: "Multi-AZ",
    status: "open",
    expires_at: "2026-11-30T12:00:00Z",
    created_at: "2026-11-29T12:00:00Z",
  };

  it("returns null when roadblock is null", () => {
    render({
      roadblock: null,
      onClose: () => {},
    });
    expect(host.innerHTML).toBe("");
  });

  it("renders clarification question and badge", () => {
    const html = render({
      roadblock: baseRoadblock,
      open: true,
      onClose: () => {},
    });
    expect(html).toContain("Clarification Needed");
    expect(html).toContain("ROADBLOCK");
    expect(html).toContain("Do you want single-AZ or multi-AZ deployment?");
  });

  it("renders options and highlights default option", () => {
    const html = render({
      roadblock: baseRoadblock,
      open: true,
      onClose: () => {},
    });
    expect(html).toContain("Single-AZ");
    expect(html).toContain("Multi-AZ");
    expect(html).toContain("Default");
  });

  it("renders custom answer textarea when allows_custom_input is true", () => {
    const html = render({
      roadblock: baseRoadblock,
      open: true,
      onClose: () => {},
    });
    expect(html).toContain("Or provide custom answer:");
    expect(html).toContain("Type your response here...");
    expect(html).toContain("Submit Answer");
  });

  it("omits custom input when allows_custom_input is false", () => {
    const html = render({
      roadblock: {
        ...baseRoadblock,
        allows_custom_input: false,
      },
      open: true,
      onClose: () => {},
    });
    expect(html).not.toContain("Or provide custom answer:");
    expect(html).not.toContain("Submit Answer");
  });
});
