import { dropDraft, readDraft, writeDraft } from './browser';
import { Run } from './results';
import { Report, Suite } from './types';

/** The last result and the approved one, kept next to the draft so a reload does not lose them. */
export type Results = { report: Report | null; source: Suite | null; baseline: Run | null };
/** The suite of a result is usually the draft itself: writing it twice would waste the little room there is. */
type Packed = {
  report: Report | null;
  source: Suite | 'draft' | null;
  baseline: { report: Report | 'last'; suite: Suite | 'draft' | null } | null;
};
const KEY = 'evalcircuit-results';

export function isReport(x: Report): boolean {
  return (
    Array.isArray(x?.stats) &&
    Array.isArray(x.trials) &&
    x.trials.every((t) => Array.isArray(t?.grades) || t?.grades == null)
  );
}

export function pack({ report, source, baseline }: Results, draft: Suite): Packed {
  const short = (suite: Suite | null) => (suite === draft ? 'draft' : suite);
  return {
    report,
    source: short(source),
    baseline: baseline && {
      report: baseline.report === report ? 'last' : baseline.report,
      suite: short(baseline.suite),
    },
  };
}

export function unpack({ report, source, baseline }: Packed, draft: Suite): Results {
  const long = (suite: Suite | 'draft' | null) => (suite === 'draft' ? draft : suite);
  const approved = baseline && (baseline.report === 'last' ? report : baseline.report);
  return { report, source: long(source), baseline: approved && { report: approved, suite: long(baseline!.suite) } };
}

const valid = (x: Packed) =>
  Boolean(x) &&
  (x.report === null || isReport(x.report)) &&
  (x.baseline === null || x.baseline.report === 'last' || isReport(x.baseline.report));

export function readResults(draft: Suite | undefined): Results {
  const saved = draft && readDraft<Packed>(KEY, valid);
  return saved ? unpack(saved.data, draft) : { report: null, source: null, baseline: null };
}

/** False when the browser has no room for them. */
export function writeResults(results: Results, draft: Suite): boolean {
  if (results.report || results.baseline) return writeDraft(KEY, pack(results, draft), false) !== null;
  dropResults();
  return true;
}

export const dropResults = () => dropDraft(KEY);
