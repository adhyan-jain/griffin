export interface DiffChange {
  value: string;
  added?: boolean;
  removed?: boolean;
}

/**
 * Splits text into sentence tokens while preserving punctuation and whitespace.
 */
export function splitSentences(text: string): string[] {
  if (!text) return [];
  // Match sentences ending in punctuation (. ! ?) followed by whitespace or EOF,
  // or newlines / line breaks as sentence boundaries.
  const regex = /[^.!?\n]+(?:[.!?]+(?:\s+|$)|(?:\n+|$))|(?:\n+)/g;
  const matches = text.match(regex);
  if (!matches || matches.length === 0) {
    return [text];
  }
  // Ensure the entire string is accounted for
  const joined = matches.join("");
  if (joined.length < text.length) {
    matches.push(text.slice(joined.length));
  }
  return matches;
}

/**
 * Computes sentence-level diff between template and final text.
 * Tailored sentences are marked with `added: true`.
 * Sentences present only in template are marked with `removed: true`.
 * Common sentences are unmarked.
 */
export function diffSentences(template: string, final: string): DiffChange[] {
  if (!template && !final) {
    return [];
  }
  if (!template) {
    return [{ value: final, added: true }];
  }
  if (!final) {
    return [{ value: template, removed: true }];
  }
  if (template === final) {
    return [{ value: final }];
  }

  const a = splitSentences(template);
  const b = splitSentences(final);

  const m = a.length;
  const n = b.length;

  // DP table for Longest Common Subsequence
  const dp: number[][] = Array.from({ length: m + 1 }, () => new Array(n + 1).fill(0));

  for (let i = 1; i <= m; i++) {
    for (let j = 1; j <= n; j++) {
      if (a[i - 1].trim() === b[j - 1].trim()) {
        dp[i][j] = dp[i - 1][j - 1] + 1;
      } else {
        dp[i][j] = Math.max(dp[i - 1][j], dp[i][j - 1]);
      }
    }
  }

  // Backtrack to find the diff sequence
  const rawChanges: DiffChange[] = [];
  let i = m;
  let j = n;

  while (i > 0 || j > 0) {
    if (i > 0 && j > 0 && a[i - 1].trim() === b[j - 1].trim()) {
      rawChanges.push({ value: b[j - 1] });
      i--;
      j--;
    } else if (j > 0 && (i === 0 || dp[i][j - 1] >= dp[i - 1][j])) {
      rawChanges.push({ value: b[j - 1], added: true });
      j--;
    } else if (i > 0 && (j === 0 || dp[i][j - 1] < dp[i - 1][j])) {
      rawChanges.push({ value: a[i - 1], removed: true });
      i--;
    }
  }

  rawChanges.reverse();

  // Merge contiguous changes with the exact same flag
  const merged: DiffChange[] = [];
  for (const change of rawChanges) {
    if (merged.length === 0) {
      merged.push({ ...change });
      continue;
    }
    const last = merged[merged.length - 1];
    const sameFlag =
      Boolean(last.added) === Boolean(change.added) &&
      Boolean(last.removed) === Boolean(change.removed);

    if (sameFlag) {
      last.value += change.value;
    } else {
      merged.push({ ...change });
    }
  }

  return merged;
}
