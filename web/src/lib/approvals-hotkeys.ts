export type HotkeyAction =
  | { type: "MOVE_NEXT" }
  | { type: "MOVE_PREV" }
  | { type: "APPROVE_CURRENT" }
  | { type: "EDIT_CURRENT" }
  | { type: "DECLINE_CURRENT" }
  | { type: "TOGGLE_HELP" }
  | { type: "SET_FOCUS"; id: string }
  | { type: "START_EDIT"; id: string; text: string }
  | { type: "CANCEL_EDIT" };

export interface ApprovalsState {
  focusedId: string | null;
  editingId: string | null;
  editText: string;
  helpOpen: boolean;
}

/**
 * Parses keyboard events for the Approvals page.
 * Returns null if the event happened inside an interactive text input/textarea.
 */
export function parseHotkey(
  key: string,
  modifiers: { ctrl?: boolean; meta?: boolean; alt?: boolean; isInput?: boolean }
): HotkeyAction | null {
  if (modifiers.isInput) {
    return null;
  }
  if (modifiers.ctrl || modifiers.meta || modifiers.alt) {
    return null;
  }

  switch (key) {
    case "j":
    case "ArrowDown":
      return { type: "MOVE_NEXT" };
    case "k":
    case "ArrowUp":
      return { type: "MOVE_PREV" };
    case "A":
    case "a":
      return { type: "APPROVE_CURRENT" };
    case "E":
    case "e":
      return { type: "EDIT_CURRENT" };
    case "D":
    case "d":
      return { type: "DECLINE_CURRENT" };
    case "?":
      return { type: "TOGGLE_HELP" };
    case "Escape":
      return { type: "CANCEL_EDIT" };
    default:
      return null;
  }
}

/**
 * Reducer for approvals navigation and focus state.
 */
export function approvalsReducer(
  state: ApprovalsState,
  action: HotkeyAction,
  itemIds: string[],
  getTextForId?: (id: string) => string
): ApprovalsState {
  if (itemIds.length === 0) {
    return state;
  }

  const currentIndex = state.focusedId ? itemIds.indexOf(state.focusedId) : -1;

  switch (action.type) {
    case "MOVE_NEXT": {
      const nextIndex = currentIndex < itemIds.length - 1 ? currentIndex + 1 : 0;
      return {
        ...state,
        focusedId: itemIds[nextIndex],
        editingId: null,
      };
    }
    case "MOVE_PREV": {
      const prevIndex = currentIndex > 0 ? currentIndex - 1 : itemIds.length - 1;
      return {
        ...state,
        focusedId: itemIds[prevIndex],
        editingId: null,
      };
    }
    case "EDIT_CURRENT": {
      const targetId = state.focusedId ?? itemIds[0];
      const text = getTextForId ? getTextForId(targetId) : "";
      return {
        ...state,
        focusedId: targetId,
        editingId: targetId,
        editText: text,
      };
    }
    case "CANCEL_EDIT": {
      return {
        ...state,
        editingId: null,
        editText: "",
      };
    }
    case "TOGGLE_HELP": {
      return {
        ...state,
        helpOpen: !state.helpOpen,
      };
    }
    case "SET_FOCUS": {
      return {
        ...state,
        focusedId: action.id,
      };
    }
    case "START_EDIT": {
      return {
        ...state,
        focusedId: action.id,
        editingId: action.id,
        editText: action.text,
      };
    }
    default:
      return state;
  }
}
