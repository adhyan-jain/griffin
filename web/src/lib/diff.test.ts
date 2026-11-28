import { describe, expect, it } from "vitest";
import { diffSentences, splitSentences } from "./diff";

describe("splitSentences", () => {
  it("splits text by standard punctuation and newlines", () => {
    const text = "Hi Priya.\n\nI am Adhyan. I built ComputeHive! How are you?";
    const parts = splitSentences(text);
    expect(parts.join("")).toBe(text);
    expect(parts.length).toBeGreaterThan(1);
  });

  it("handles empty or single string", () => {
    expect(splitSentences("")).toEqual([]);
    expect(splitSentences("Hello")).toEqual(["Hello"]);
  });
});

describe("diffSentences", () => {
  it("returns single unchanged part for identical strings", () => {
    const text = "Hello world. This is identical.";
    const result = diffSentences(text, text);
    expect(result).toEqual([{ value: text }]);
  });

  it("handles empty inputs", () => {
    expect(diffSentences("", "")).toEqual([]);
    expect(diffSentences("", "New content.")).toEqual([{ value: "New content.", added: true }]);
    expect(diffSentences("Old content.", "")).toEqual([{ value: "Old content.", removed: true }]);
  });

  it("detects added tailored sentences and preserves template parts", () => {
    const template = "Hi Priya. I am looking for a referral. Thank you!";
    const final = "Hi Priya. I am looking for a referral. I built ComputeHive. Thank you!";

    const result = diffSentences(template, final);

    // Should have common parts and an added tailored sentence
    const added = result.filter((p) => p.added);
    expect(added.length).toBe(1);
    expect(added[0].value).toContain("I built ComputeHive.");

    const common = result.filter((p) => !p.added && !p.removed);
    expect(common.some((p) => p.value.includes("Hi Priya."))).toBe(true);
    expect(common.some((p) => p.value.includes("Thank you!"))).toBe(true);
  });

  it("detects replaced sentences as removed template and added tailored sentences", () => {
    const template = "Hi there. [Insert achievement here]. Thanks!";
    const final = "Hi there. Built distributed task runner in Go. Thanks!";

    const result = diffSentences(template, final);
    expect(result.some((p) => p.removed && p.value.includes("[Insert achievement here]"))).toBe(true);
    expect(result.some((p) => p.added && p.value.includes("Built distributed task runner in Go"))).toBe(true);
    expect(result.some((p) => !p.added && !p.removed && p.value.includes("Hi there."))).toBe(true);
  });
});
