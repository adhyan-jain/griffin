import { SYSTEM_COMPONENTS, type ComponentState, type SystemStatus } from "@/lib/api";

export type OverallState = ComponentState | "unavailable";

/**
 * Collapses the component map into one indicator. Green requires every known component to report
 * "ok"; anything missing or unknown stays neutral so the dot never claims more than was observed.
 */
export function overallState(status: SystemStatus | null): OverallState {
  if (!status) return "unavailable";
  const states = SYSTEM_COMPONENTS.map((n) => status.components[n]?.state ?? "unknown");
  if (states.includes("down")) return "down";
  if (states.includes("degraded")) return "degraded";
  if (states.every((s) => s === "ok")) return "ok";
  return "unknown";
}

export const STATE_LABEL: Record<OverallState, string> = {
  ok: "Healthy",
  degraded: "Degraded",
  down: "Down",
  unknown: "Unknown",
  unavailable: "Status unavailable",
};

export function formatFlopsEst(flops?: number | null): string | null {
  if (flops == null || flops <= 0) return null;
  if (flops >= 1e12) return `${(flops / 1e12).toFixed(2)} TFLOPs est.`;
  if (flops >= 1e9) return `${(flops / 1e9).toFixed(2)} GFLOPs est.`;
  return `${Math.round(flops)} FLOPs est.`;
}
