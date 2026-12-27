import { Report } from './types';

export type HumanVerdict = 'correct' | 'incorrect' | null;
export type ReviewItem = {
  id: string;
  domanda: string;
  documenti: string[];
  risposta: string;
  verdetto_umano: HumanVerdict;
  note_umane?: string;
  verdetto_proposto?: string;
  motivazione?: string;
  caso_limite?: boolean;
};
export type ReviewFile = { dataset?: string; casi: ReviewItem[] };

export function isReviewFile(data: ReviewFile): boolean {
  return (
    Array.isArray(data?.casi) &&
    data.casi.length > 0 &&
    data.casi.every(
      (c) =>
        typeof c?.id === 'string' &&
        typeof c.domanda === 'string' &&
        typeof c.risposta === 'string' &&
        Array.isArray(c.documenti) &&
        [null, undefined, 'correct', 'incorrect'].includes(c.verdetto_umano),
    )
  );
}

export function parseReviewFile(raw: string): ReviewFile {
  const data = JSON.parse(raw) as ReviewFile;
  if (!isReviewFile(data)) throw new Error('not a review file');
  return data;
}

/** Same bytes as Go's encoding/json, which the engine hashes. */
export async function outputHash(output: string): Promise<string> {
  const json = JSON.stringify(output).replace(
    /[<>&\u2028\u2029]/g,
    (ch) => '\\u' + ch.charCodeAt(0).toString(16).padStart(4, '0'),
  );
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(json));
  return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
}

export function gradersIn(report: Report): string[] {
  return [...new Set(report.trials.flatMap((t) => t.grades.map((g) => g.grader)))];
}

export type LabelExport = {
  labels: Record<string, { hash: string; verdict: 'correct' | 'incorrect' }>;
  /** Trials whose case has no human verdict yet, or is not in the review file. */
  unreviewed: number;
  /** Trials that answered something else than the text the person judged. */
  changed: number;
};

/**
 * Builds the file read by `evalcircuit calibrate`. The hash comes from the report.
 * A label is written only when the report's answer is the one that was reviewed.
 */
export async function buildLabels(items: ReviewItem[], report: Report, grader: string): Promise<LabelExport> {
  const reviewed = new Map<string, { hash: string; verdict: 'correct' | 'incorrect' }>();
  for (const c of items) {
    if (c.verdetto_umano) reviewed.set(c.id, { hash: await outputHash(c.risposta), verdict: c.verdetto_umano });
  }
  const out: LabelExport = { labels: {}, unreviewed: 0, changed: 0 };
  for (const t of report.trials) {
    if (!t.output_hash || !t.grades.some((g) => g.grader === grader)) continue;
    const label = reviewed.get(t.case);
    if (!label) out.unreviewed++;
    else if (label.hash !== t.output_hash) out.changed++;
    else out.labels[`${t.variant}/${t.case}/${t.repeat}/${grader}`] = { hash: t.output_hash, verdict: label.verdict };
  }
  return out;
}
