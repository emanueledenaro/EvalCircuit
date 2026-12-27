import { describe, expect, it } from 'vitest';
import { outputHash, buildLabels } from './reviews';
import { casesNeeded, changedCases, describeVerdict, reportCSV, reportName } from './results';
import { pack, unpack } from './saved';
import { score } from './search';
import { Report, Stat, Suite, Trial } from './types';

const stat = (patch: Partial<Stat>): Stat => ({
  variant: 'v',
  provider: 'replay',
  accuracy: 100,
  total: 4,
  effective_samples: 4,
  correct: 4,
  critical_failures: 0,
  p95_ms: 0,
  cost_per_correct_usd: null,
  passed: true,
  reasons: [],
  ci95: { low: 51, high: 100 },
  ...patch,
});
const trial = (patch: Partial<Trial>): Trial => ({
  variant: 'v',
  case: 'a',
  repeat: 0,
  passed: true,
  grades: [],
  ...patch,
});
const report = (patch: Partial<Report>): Report => ({
  suite: 's',
  split: 'holdout',
  floor: 90,
  gate_passed: true,
  stats: [stat({})],
  trials: ['a', 'b', 'c', 'd'].map((id) => trial({ case: id })),
  ...patch,
});

describe('casesNeeded', () => {
  it('is the smallest perfect score whose Wilson interval clears the floor', () => {
    const low = (n: number) => (100 * n) / (n + 1.959963984540054 ** 2);
    for (const floor of [50, 80, 90, 95, 99]) {
      const n = casesNeeded(floor)!;
      expect(low(n)).toBeGreaterThanOrEqual(floor);
      expect(low(n - 1)).toBeLessThan(floor);
    }
    expect(casesNeeded(90)).toBe(35);
    expect(casesNeeded(0)).toBe(0);
    expect(casesNeeded(100)).toBeNull();
  });
});

describe('describeVerdict', () => {
  it('does not call a small sample ready', () => {
    const v = describeVerdict(report({}));
    expect(v).toMatchObject({ ready: true, weak: true, title: 'v passa, ma con poche prove' });
    expect(v.detail).toContain('tra 51% e 100%');
  });

  it('is plain when the interval clears the floor', () => {
    const v = describeVerdict(report({ stats: [stat({ effective_samples: 40, ci95: { low: 91, high: 100 } })] }));
    expect(v).toMatchObject({ ready: true, weak: false, title: 'v passa' });
  });

  it('says why a variant is blocked', () => {
    const v = describeVerdict(
      report({
        gate_passed: false,
        failure_kind: 'quality',
        stats: [stat({ accuracy: 50, passed: false, reasons: ['accuratezza sotto soglia', 'casi critici falliti'] })],
        trials: [trial({ critical: true, passed: false }), trial({ case: 'b', critical: true })],
      }),
    );
    expect(v.title).toBe('v non passa');
    expect(v.detail).toBe('Risponde bene nel 50% delle prove, serve almeno il 90%. Sbaglia 1 caso critico su 2.');
  });
});

describe('changedCases', () => {
  const suite = (quantity: number) =>
    ({
      graders: [{ id: 'q', type: 'field', path: '/quantity' }],
      cases: [{ id: 'a', input: 'Ordine', expected: { quantity: 2 }, replay: { v: { output: { quantity } } } }],
    }) as unknown as Suite;
  const diff = { variant: 'v', paired_cases: 1, unchanged_pass: 0, unchanged_fail: 0 };
  const entry = { variant: 'v', case: 'a', baseline_passed: true, candidate_passed: false };
  const good = report({ trials: [trial({ grades: [{ grader: 'q', verdict: 'correct' }] })] });
  const bad = report({ trials: [trial({ passed: false, grades: [{ grader: 'q', verdict: 'incorrect' }] })] });

  it('shows the answer before and after for a case that got worse', () => {
    const [c] = changedCases(
      'worse',
      { ...diff, regressions: [entry] },
      { report: bad, suite: suite(50) },
      { report: good, suite: suite(2) },
    );
    expect(c.findings[0]).toMatchObject({ label: 'quantity', expected: '2', before: '2', after: '50' });
  });

  it('shows the answer before and after for a case that got better', () => {
    const [c] = changedCases(
      'better',
      { ...diff, improvements: [entry] },
      { report: good, suite: suite(2) },
      { report: bad, suite: suite(50) },
    );
    expect(c.findings[0]).toMatchObject({ expected: '2', before: '50', after: '2' });
  });

  it('still lists the case when the approved report was imported without answers', () => {
    const [c] = changedCases('worse', { ...diff, regressions: [entry] }, { report: bad, suite: null }, null);
    expect(c).toMatchObject({ id: 'a', question: 'Caso a' });
    expect(c.findings[0].before).toBeUndefined();
  });
});

describe('labels for calibrate', () => {
  it('hashes text like Go encoding/json, which escapes < > & and line separators', async () => {
    // Computed with Go: sha256(json.Marshal("a<b>&\u2028 Sì"))
    expect(await outputHash('a<b>&\u2028 Sì')).toBe('4170f309887aa2859a8a6cd1ca22fbcea1838debd46b4828ca9e222895e4f5f5');
  });

  it('leaves out answers that differ from the one that was read', async () => {
    const item = { id: 'a', domanda: '', documenti: [], risposta: 'Sì', verdetto_umano: 'correct' as const };
    const grades = [{ grader: 'g', verdict: 'correct' }];
    const hash = await outputHash('Sì');
    const out = await buildLabels(
      [item],
      report({ trials: [trial({ output_hash: hash, grades }), trial({ repeat: 1, output_hash: 'x', grades })] }),
      'g',
    );
    expect(out).toEqual({ labels: { 'v/a/0/g': { hash, verdict: 'correct' } }, unreviewed: 0, changed: 1 });
  });
});

describe('search', () => {
  it('forgives accents and typos, but wants every word', () => {
    expect(score('quantita', 'SKU K-2, quantità non indicata')).toBeGreaterThan(0);
    expect(score('aqcuisto', 'Acquisto C50')).toBeGreaterThan(0);
    expect(score('acquisto B44', 'Acquisto C50')).toBe(0);
    expect(score('xyz', 'Acquisto C50')).toBe(0);
  });
  it('puts an exact start before a typo', () => {
    expect(score('caso', 'caso-1')).toBeGreaterThan(score('csao', 'caso-1'));
  });
});

describe('CSV', () => {
  it('quotes text and never lets an answer run as a formula', () => {
    const csv = reportCSV(
      report({ trials: [trial({ output: '=HYPERLINK("http://x")' }), trial({ case: 'b,"c"', output: '-2' })] }),
    );
    const lines = csv.trim().split('\r\n');
    expect(lines[1]).toContain(`"'=HYPERLINK(""http://x"")"`);
    expect(lines[2]).toContain('"b,""c"""');
    expect(lines[2]).toContain("'-2");
  });
});

it('names a report after its test and day, whatever the test is called', () => {
  const named = (suite: string, timestamp?: string) => reportName({ suite, timestamp } as Report);
  expect(named('Ordini PDF: perché?', '2026-12-27T10:00:00')).toBe('report-ordini-pdf-perche-2026-12-27');
  expect(named('../../etc', undefined)).toBe('report-etc');
  expect(named('测试', 'x')).toBe('report');
});

it('results saved next to the draft come back whole', () => {
  const draft = { name: 'ora' } as Suite;
  const older = { name: 'prima' } as Suite;
  const report = { stats: [], trials: [] } as unknown as Report;
  for (const results of [
    { report, source: draft, baseline: { report, suite: draft } },
    { report: null, source: null, baseline: { report, suite: older } },
    { report, source: null, baseline: null },
  ]) {
    const back = unpack(JSON.parse(JSON.stringify(pack(results, draft))), draft);
    expect(back).toEqual(results);
    // The panel tells an approved report by identity.
    if (results.baseline?.report === results.report) expect(back.baseline!.report).toBe(back.report);
  }
});
