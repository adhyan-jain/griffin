import { createElement, act } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it, beforeEach, afterEach, vi } from "vitest";

vi.hoisted(() => {
  if (typeof window !== "undefined" && !window.matchMedia) {
    Object.defineProperty(window, "matchMedia", {
      writable: true,
      value: () => ({
        matches: false,
        media: "",
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }),
    });
  }
});

import MemoryPage from "./page";
import { api, ApiError } from "@/lib/api";

describe("MemoryPage", () => {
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

  it("renders SOUL.md and shows 409 conflict banner on stale save", async () => {
    vi.spyOn(api, "getMemoryDoc").mockResolvedValue({
      kind: "soul",
      content: "# JJ\nBe concise.",
      version: 2,
      updated_at: "2026-11-29T10:00:00Z",
    });
    vi.spyOn(api, "listMemoryDocVersions").mockResolvedValue([
      {
        kind: "soul",
        version: 2,
        content: "# JJ\nBe concise.",
        edited_by: "owner",
        created_at: "2026-11-29T10:00:00Z",
      },
      {
        kind: "soul",
        version: 1,
        content: "# JJ\nDefault.",
        edited_by: "seed",
        created_at: "2026-11-29T09:00:00Z",
      },
    ]);
    vi.spyOn(api, "saveMemoryDoc").mockRejectedValue(new ApiError("version mismatch", 409));

    await act(async () => {
      root.render(createElement(MemoryPage));
    });
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(host.innerHTML).toContain("Be concise.");
    expect(host.innerHTML).toContain("v2");

    // Switch to Edit mode
    const editBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes("Edit"));
    expect(editBtn).toBeDefined();
    await act(async () => {
      editBtn!.click();
    });

    const textarea = host.querySelector('[data-testid="memory-editor"]') as HTMLTextAreaElement;
    expect(textarea).not.toBeNull();
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
      setter.call(textarea, "# JJ\nBe crisp and factual.");
      textarea.dispatchEvent(new Event("input", { bubbles: true }));
    });

    const saveBtn = Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.includes("Save"));
    expect(saveBtn).toBeDefined();
    await act(async () => {
      saveBtn!.click();
    });
    await act(async () => {
      await Promise.resolve();
    });

    expect(host.querySelector('[data-testid="memory-conflict-banner"]')).not.toBeNull();
  });
});
