import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { RiskBadge, normalizeRiskTier } from "./risk-badge";

const render = (props: Parameters<typeof RiskBadge>[0]) =>
  renderToStaticMarkup(createElement(RiskBadge, props));

describe("normalizeRiskTier", () => {
  it("normalizes safe/read/low variants to safe", () => {
    expect(normalizeRiskTier("safe")).toBe("safe");
    expect(normalizeRiskTier("read")).toBe("safe");
    expect(normalizeRiskTier("low")).toBe("safe");
    expect(normalizeRiskTier("LOW")).toBe("safe");
    expect(normalizeRiskTier(undefined)).toBe("safe");
    expect(normalizeRiskTier("unknown")).toBe("safe");
  });

  it("normalizes reversible/internal/medium variants to reversible", () => {
    expect(normalizeRiskTier("reversible")).toBe("reversible");
    expect(normalizeRiskTier("internal")).toBe("reversible");
    expect(normalizeRiskTier("medium")).toBe("reversible");
    expect(normalizeRiskTier("MEDIUM")).toBe("reversible");
  });

  it("normalizes outward/external/high/critical variants to outward", () => {
    expect(normalizeRiskTier("outward")).toBe("outward");
    expect(normalizeRiskTier("external")).toBe("outward");
    expect(normalizeRiskTier("high")).toBe("outward");
    expect(normalizeRiskTier("HIGH")).toBe("outward");
    expect(normalizeRiskTier("critical")).toBe("outward");
    expect(normalizeRiskTier("CRITICAL")).toBe("outward");
  });
});

describe("RiskBadge", () => {
  it("renders 'Runs automatically' for safe tier", () => {
    const htmlSafe = render({ tier: "safe" });
    expect(htmlSafe).toContain("Runs automatically");
    expect(htmlSafe).toContain('data-tier="safe"');

    const htmlRead = render({ effect: "read" });
    expect(htmlRead).toContain("Runs automatically");
    expect(htmlRead).toContain('data-tier="safe"');

    const htmlLow = render({ risk: "LOW" });
    expect(htmlLow).toContain("Runs automatically");
    expect(htmlLow).toContain('data-tier="safe"');
  });

  it("renders 'Runs now · Undo' for reversible tier", () => {
    const htmlRev = render({ tier: "reversible" });
    expect(htmlRev).toContain("Runs now · Undo");
    expect(htmlRev).toContain('data-tier="reversible"');

    const htmlInternal = render({ effect: "internal" });
    expect(htmlInternal).toContain("Runs now · Undo");
    expect(htmlRev).toContain('data-tier="reversible"');

    const htmlMed = render({ risk: "MEDIUM" });
    expect(htmlMed).toContain("Runs now · Undo");
    expect(htmlMed).toContain('data-tier="reversible"');
  });

  it("renders 'Needs approval · bound to exact text' for outward tier", () => {
    const htmlOutward = render({ tier: "outward" });
    expect(htmlOutward).toContain("Needs approval · bound to exact text");
    expect(htmlOutward).toContain('data-tier="outward"');

    const htmlExternal = render({ effect: "external" });
    expect(htmlExternal).toContain("Needs approval · bound to exact text");
    expect(htmlExternal).toContain('data-tier="outward"');

    const htmlHigh = render({ risk: "HIGH" });
    expect(htmlHigh).toContain("Needs approval · bound to exact text");
    expect(htmlHigh).toContain('data-tier="outward"');

    const htmlCritical = render({ risk: "CRITICAL" });
    expect(htmlCritical).toContain("Needs approval · bound to exact text");
    expect(htmlCritical).toContain('data-tier="outward"');
  });

  it("renders 'Auto-approved by your rule' when autoApproved is true", () => {
    const htmlAuto = render({ tier: "outward", autoApproved: true });
    expect(htmlAuto).toContain("Auto-approved by your rule");
    expect(htmlAuto).toContain('data-tier="auto-approved"');
    expect(htmlAuto).not.toContain("Needs approval");
  });
});
