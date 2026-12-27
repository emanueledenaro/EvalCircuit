const plain = (text: string) =>
  text
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase();

/** Letters to change, add, remove or swap to turn one word into the other. Stops caring above `limit`. */
function distance(a: string, b: string, limit: number): number {
  if (Math.abs(a.length - b.length) > limit) return limit + 1;
  let before: number[] = [];
  let row = Array.from({ length: b.length + 1 }, (_, i) => i);
  for (let i = 1; i <= a.length; i++) {
    const next = [i];
    for (let j = 1; j <= b.length; j++) {
      const same = a[i - 1] === b[j - 1];
      let best = Math.min(row[j] + 1, next[j - 1] + 1, row[j - 1] + (same ? 0 : 1));
      if (i > 1 && j > 1 && a[i - 1] === b[j - 2] && a[i - 2] === b[j - 1]) best = Math.min(best, before[j - 2] + 1);
      next.push(best);
    }
    before = row;
    row = next;
  }
  return row[b.length];
}

/** How well a text answers a search: 0 is not at all. Every word must be there, with a typo or two in long ones. */
export function score(query: string, text: string): number {
  const words = plain(query).split(/\s+/).filter(Boolean);
  const target = plain(text);
  const parts = target.split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  let total = 0;
  for (const word of words) {
    const at = target.indexOf(word);
    if (at === 0) total += 4;
    else if (parts.some((p) => p.startsWith(word))) total += 3;
    else if (at > 0) total += 2;
    else {
      const limit = word.length >= 7 ? 2 : word.length >= 4 ? 1 : 0;
      // The end of a word may still be missing while it is being typed.
      const near = limit > 0 && parts.some((p) => distance(word, p, limit) <= limit || distance(word, p.slice(0, word.length), limit) <= limit);
      if (!near) return 0;
      total += 1;
    }
  }
  return total;
}
