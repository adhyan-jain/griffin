import * as React from "react";
import { cn } from "@/lib/utils";
import type { RiskTier } from "@/lib/api";

export type RiskBadgeProps = {
  tier?: RiskTier | "read" | "internal" | "external" | "LOW" | "MEDIUM" | "HIGH" | "CRITICAL";
  effect?: "read" | "internal" | "external" | RiskTier;
  risk?: "LOW" | "MEDIUM" | "HIGH" | "CRITICAL" | RiskTier;
  autoApproved?: boolean;
  className?: string;
};

export function normalizeRiskTier(val?: string): RiskTier {
  if (!val) return "safe";
  const s = val.toLowerCase();
  if (s === "safe" || s === "read" || s === "low") {
    return "safe";
  }
  if (s === "reversible" || s === "internal" || s === "medium") {
    return "reversible";
  }
  if (s === "outward" || s === "external" || s === "high" || s === "critical") {
    return "outward";
  }
  return "safe";
}

export function RiskBadge({
  tier,
  effect,
  risk,
  autoApproved = false,
  className,
}: RiskBadgeProps) {
  const rawTier = tier ?? effect ?? risk;
  const normalizedTier = normalizeRiskTier(rawTier);

  if (autoApproved) {
    return (
      <span
        data-testid="risk-badge"
        data-tier="auto-approved"
        className={cn(
          "inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium whitespace-nowrap transition-colors",
          "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
          className
        )}
      >
        <span className="size-1.5 rounded-full bg-emerald-500" aria-hidden="true" />
        Auto-approved by your rule
      </span>
    );
  }

  switch (normalizedTier) {
    case "safe":
      return (
        <span
          data-testid="risk-badge"
          data-tier="safe"
          className={cn(
            "inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium whitespace-nowrap transition-colors",
            "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
            className
          )}
        >
          <span className="size-1.5 rounded-full bg-emerald-500" aria-hidden="true" />
          Runs automatically
        </span>
      );

    case "reversible":
      return (
        <span
          data-testid="risk-badge"
          data-tier="reversible"
          className={cn(
            "inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium whitespace-nowrap transition-colors",
            "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300",
            className
          )}
        >
          <span className="size-1.5 rounded-full bg-amber-500" aria-hidden="true" />
          Runs now · Undo
        </span>
      );

    case "outward":
    default:
      return (
        <span
          data-testid="risk-badge"
          data-tier="outward"
          className={cn(
            "inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium whitespace-nowrap transition-colors",
            "border-rose-500/30 bg-rose-500/10 text-rose-700 dark:text-rose-300",
            className
          )}
        >
          <span className="size-1.5 rounded-full bg-rose-500" aria-hidden="true" />
          Needs approval · bound to exact text
        </span>
      );
  }
}

export default RiskBadge;
