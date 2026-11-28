import { describe, expect, it } from "vitest";
import { approvalsReducer, parseHotkey, type ApprovalsState } from "./approvals-hotkeys";

describe("parseHotkey", () => {
  it("ignores hotkeys when typing in an input element", () => {
    expect(parseHotkey("j", { isInput: true })).toBeNull();
    expect(parseHotkey("a", { isInput: true })).toBeNull();
    expect(parseHotkey("?", { isInput: true })).toBeNull();
  });

  it("ignores hotkeys when ctrl/meta/alt modifiers are active", () => {
    expect(parseHotkey("j", { ctrl: true })).toBeNull();
    expect(parseHotkey("a", { meta: true })).toBeNull();
    expect(parseHotkey("d", { alt: true })).toBeNull();
  });

  it("parses navigation keys j and k", () => {
    expect(parseHotkey("j", {})).toEqual({ type: "MOVE_NEXT" });
    expect(parseHotkey("ArrowDown", {})).toEqual({ type: "MOVE_NEXT" });
    expect(parseHotkey("k", {})).toEqual({ type: "MOVE_PREV" });
    expect(parseHotkey("ArrowUp", {})).toEqual({ type: "MOVE_PREV" });
  });

  it("parses action keys A, E, D, ?, and Escape", () => {
    expect(parseHotkey("A", {})).toEqual({ type: "APPROVE_CURRENT" });
    expect(parseHotkey("a", {})).toEqual({ type: "APPROVE_CURRENT" });
    expect(parseHotkey("E", {})).toEqual({ type: "EDIT_CURRENT" });
    expect(parseHotkey("e", {})).toEqual({ type: "EDIT_CURRENT" });
    expect(parseHotkey("D", {})).toEqual({ type: "DECLINE_CURRENT" });
    expect(parseHotkey("d", {})).toEqual({ type: "DECLINE_CURRENT" });
    expect(parseHotkey("?", {})).toEqual({ type: "TOGGLE_HELP" });
    expect(parseHotkey("Escape", {})).toEqual({ type: "CANCEL_EDIT" });
  });
});

describe("approvalsReducer", () => {
  const initial: ApprovalsState = {
    focusedId: null,
    editingId: null,
    editText: "",
    helpOpen: false,
  };
  const items = ["app-1", "app-2", "app-3"];

  it("moves to the first and subsequent items with MOVE_NEXT", () => {
    const s1 = approvalsReducer(initial, { type: "MOVE_NEXT" }, items);
    expect(s1.focusedId).toBe("app-1");

    const s2 = approvalsReducer(s1, { type: "MOVE_NEXT" }, items);
    expect(s2.focusedId).toBe("app-2");

    const s3 = approvalsReducer(s2, { type: "MOVE_NEXT" }, items);
    expect(s3.focusedId).toBe("app-3");

    // Wraps around
    const s4 = approvalsReducer(s3, { type: "MOVE_NEXT" }, items);
    expect(s4.focusedId).toBe("app-1");
  });

  it("moves backwards and wraps with MOVE_PREV", () => {
    const s1 = approvalsReducer({ ...initial, focusedId: "app-1" }, { type: "MOVE_PREV" }, items);
    expect(s1.focusedId).toBe("app-3");

    const s2 = approvalsReducer(s1, { type: "MOVE_PREV" }, items);
    expect(s2.focusedId).toBe("app-2");
  });

  it("opens inline edit for current item and cancels on CANCEL_EDIT", () => {
    const getText = (id: string) => `Text for ${id}`;
    const s1 = approvalsReducer(
      { ...initial, focusedId: "app-2" },
      { type: "EDIT_CURRENT" },
      items,
      getText
    );
    expect(s1.editingId).toBe("app-2");
    expect(s1.editText).toBe("Text for app-2");

    const s2 = approvalsReducer(s1, { type: "CANCEL_EDIT" }, items);
    expect(s2.editingId).toBeNull();
    expect(s2.editText).toBe("");
  });

  it("toggles help dialog with TOGGLE_HELP", () => {
    const s1 = approvalsReducer(initial, { type: "TOGGLE_HELP" }, items);
    expect(s1.helpOpen).toBe(true);

    const s2 = approvalsReducer(s1, { type: "TOGGLE_HELP" }, items);
    expect(s2.helpOpen).toBe(false);
  });
});
