import { number, t } from './i18n';
import { EvalCase, Grader, Report, Stat, Suite, Trial, VariantDiff } from './types';

export function splitLabel(split: string): string {
  const names: Record<string, string> = {
    all: t('Verifica e Sviluppo', 'Holdout and Development'),
    holdout: t('Verifica', 'Holdout'),
    dev: t('Sviluppo', 'Development'),
    live: t('Dal vivo', 'Live'),
  };
  return names[split] || split;
}

export function casesIn(suite: Suite, split: string): EvalCase[] {
  return suite.cases.filter((c) => (split === 'all' ? c.split !== 'live' : c.split === split));
}

const indexes = new WeakMap<Suite, Map<string, EvalCase>>();
/** Looking through the whole list for every mistake would take seconds with thousands of cases. */
function caseIn(suite: Suite | null, id: string): EvalCase | undefined {
  if (!suite) return undefined;
  let index = indexes.get(suite);
  if (!index) indexes.set(suite, (index = new Map(suite.cases.map((c) => [c.id, c]))));
  return index.get(id);
}

/** Such as report-ordini-pdf-2026-12-27, so two reports in the same folder can be told apart. */
export function reportName(report: Report): string {
  const test = report.suite
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .slice(0, 40)
    .replace(/^-|-$/g, '');
  const made = new Date(report.timestamp || NaN);
  const two = (n: number) => String(n).padStart(2, '0');
  const day = Number.isNaN(made.getTime())
    ? ''
    : `${made.getFullYear()}-${two(made.getMonth() + 1)}-${two(made.getDate())}`;
  return ['report', test, day].filter(Boolean).join('-');
}

export function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}

export function asText(value: unknown): string {
  return typeof value === 'string' ? value : (JSON.stringify(value) ?? '');
}

export function caseQuestion(c: EvalCase): string {
  const last = c.messages?.[c.messages.length - 1]?.content;
  return last || (c.input == null || c.input === '' ? t('Domanda da scrivere', 'Question to write') : asText(c.input));
}

/** Resolves an RFC 6901 JSON Pointer. Returns undefined when the path is missing. */
export function pointer(value: unknown, path: string): unknown {
  let current = value;
  for (const raw of path.split('/').slice(1)) {
    const key = raw.replace(/~1/g, '/').replace(/~0/g, '~');
    if (typeof current !== 'object' || current === null || !Object.hasOwn(current, key)) return undefined;
    current = (current as Record<string, unknown>)[key];
  }
  return current;
}

const Z2 = 1.959963984540054 ** 2;

/**
 * Fewest right answers in a row whose 95% interval stays above the floor.
 * It solves the engine's Wilson formula for a perfect score. Null: no number is enough.
 */
export function casesNeeded(floor: number): number | null {
  if (floor >= 100) return null;
  return Math.ceil((Z2 * floor) / (100 - floor));
}

export function sampleSize(stat: Stat): number {
  return stat.effective_samples ?? stat.total;
}

/** True when a variant passes but its real score could still be below the floor. */
export function isWeak(stat: Stat, floor: number): boolean {
  return stat.passed && Boolean(stat.ci95) && stat.ci95!.low < floor;
}

export function percent(n: number): string {
  return `${number(Number(n.toFixed(1)))}%`;
}

function plainReason(reason: string): string {
  return (
    {
      'errori o verdetti sconosciuti': t(
        'Alcune prove hanno dato errore o nessun verdetto.',
        'Some trials failed or got no verdict.',
      ),
      'latenza sopra soglia': t('È più lenta del tempo massimo.', 'It is slower than the time limit.'),
      'costo per corretto ignoto o sopra soglia': t(
        'Il costo è sconosciuto o sopra il massimo.',
        'The cost is unknown or above the limit.',
      ),
      'baseline provider o campione differente': t(
        'Il report approvato ha un numero diverso di prove.',
        'The approved report has a different number of trials.',
      ),
      'regressione rispetto alla baseline': t(
        'È peggiorata rispetto al report approvato.',
        'It got worse than the approved report.',
      ),
      'casi peggiorati rispetto alla baseline': t(
        'Un caso prima giusto adesso è sbagliato.',
        'A case that was right is now wrong.',
      ),
      'variante assente nella baseline': t(
        'Non è presente nel report approvato.',
        'It is missing from the approved report.',
      ),
    }[reason] || `${reason}.`
  );
}

/** Why a variant is blocked, one sentence per reason. */
export function whyBlocked(report: Report, stat: Stat): string[] {
  const critical = criticalCases(report, stat.variant);
  return stat.reasons.map((reason) => {
    if (reason === 'accuratezza sotto soglia') {
      return t(
        `Risponde bene nel ${percent(stat.accuracy)} delle prove, serve almeno il ${percent(report.floor)}.`,
        `Right in ${percent(stat.accuracy)} of trials, at least ${percent(report.floor)} is required.`,
      );
    }
    if (reason === 'casi critici falliti' && critical.total > 0) {
      return t(
        `Sbaglia ${plural(critical.failed, 'caso critico', 'casi critici')} su ${critical.total}.`,
        `Wrong on ${critical.failed} of ${plural(critical.total, 'critical case', 'critical cases')}.`,
      );
    }
    return plainReason(reason);
  });
}

function evidence(report: Report, stat: Stat): string {
  const n = sampleSize(stat);
  const cases = new Set(report.trials.filter((t) => t.variant === stat.variant).map((t) => t.case)).size;
  const things =
    n === cases
      ? t(plural(n, 'caso', 'casi'), plural(n, 'case', 'cases'))
      : t(plural(n, 'prova', 'prove'), plural(n, 'trial', 'trials'));
  const score =
    stat.accuracy === 100
      ? t(`Ha risposto bene a ${things} su ${n}`, `It was right in ${n} of ${things}`)
      : t(
          `Ha risposto bene nel ${percent(stat.accuracy)} delle prove`,
          `It was right in ${percent(stat.accuracy)} of trials`,
        );
  const [low, high] = [Math.round(stat.ci95!.low), Math.round(stat.ci95!.high)];
  const range = t(
    `ma il valore reale può stare tra ${low}% e ${high}%.`,
    `but the real score could be anywhere from ${low}% to ${high}%.`,
  );
  const needed = casesNeeded(report.floor);
  const advice =
    needed === null
      ? t(
          'Nessun numero di casi può dimostrare il 100%: più ne aggiungi, più il risultato è affidabile.',
          'No number of cases can prove 100%: the more you add, the more reliable the result.',
        )
      : t(
          `Per dimostrare il ${percent(report.floor)} servono almeno ${plural(needed, 'caso', 'casi')}, tutti giusti.`,
          `Proving ${percent(report.floor)} takes at least ${plural(needed, 'case', 'cases')}, all right.`,
        );
  return `${score}, ${range} ${advice}`;
}

export type Verdict = {
  ready: boolean;
  title: string;
  detail: string;
  /** The result passes, but adding cases would make it more reliable. */
  weak: boolean;
};

export function describeVerdict(report: Report): Verdict {
  const ready = report.stats.filter((s) => s.passed);
  const blocked = report.stats.filter((s) => !s.passed);
  const weak = ready.filter((s) => isWeak(s, report.floor));
  const why = blocked
    .map(
      (s) =>
        `${blocked.length > 1 ? `${s.variant}: ` : ''}${whyBlocked(report, s).join(' ') || t('Requisiti non rispettati.', 'Requirements not met.')}`,
    )
    .join(' ');
  const no = (title: string, detail: string): Verdict => ({ ready: false, weak: false, title, detail });

  if (report.failure_kind && report.failure_kind !== 'quality') {
    return no(
      t('Test da ripetere', 'Run the test again'),
      `${t("C'è stato un errore di esecuzione, quindi il risultato non è attendibile.", 'Something failed while running, so the result cannot be trusted.')} ${why}`.trim(),
    );
  }
  if (ready.length === 0) {
    return blocked.length === 1
      ? no(t(`${blocked[0].variant} non passa`, `${blocked[0].variant} fails`), why)
      : no(t('Nessuna variante passa', 'No variant passes'), why);
  }
  if (blocked.length === 0 && !report.gate_passed) {
    return no(
      t('Rilascio bloccato', 'Release blocked'),
      t(
        'Le risposte vanno bene, ma il controllo finale non è passato.',
        'The answers are fine, but the final check failed.',
      ),
    );
  }

  const who =
    ready.length === 1
      ? t(`${ready[0].variant} passa`, `${ready[0].variant} passes`)
      : blocked.length === 0
        ? t('Tutte le varianti passano', 'All variants pass')
        : t(
            `${ready.length} varianti su ${report.stats.length} passano`,
            `${ready.length} of ${report.stats.length} variants pass`,
          );
  if (weak.length === 0) {
    return {
      ready: true,
      weak: false,
      title: who,
      detail: t('Rispetta tutti i requisiti per il rilascio.', 'It meets every requirement for release.'),
    };
  }
  // The weakest sample decides how much the whole result can be trusted.
  const weakest = weak.reduce((a, b) => (b.ci95!.low < a.ci95!.low ? b : a));
  const few = sampleSize(weakest) < (casesNeeded(report.floor) ?? Infinity);
  return {
    ready: true,
    weak: true,
    title: `${who}, ${few ? t('ma con poche prove', 'but on few trials') : t('ma di poco', 'but only just')}`,
    detail: `${ready.length > 1 ? `${weakest.variant}: ` : ''}${evidence(report, weakest)}`,
  };
}

/** The engine counts failed trials. People think in cases, so count those. */
export function criticalCases(report: Report, variant: string): { failed: number; total: number } {
  const trials = report.trials.filter((t) => t.variant === variant && t.critical);
  return {
    failed: new Set(trials.filter((t) => !t.passed).map((t) => t.case)).size,
    total: new Set(trials.map((t) => t.case)).size,
  };
}

export type Finding = { label: string; expected?: string; received?: string; reason?: string; grader?: Grader };
export type FailedCase = {
  id: string;
  question: string;
  critical: boolean;
  failed: number;
  runs: number;
  findings: Finding[];
};

function show(value: unknown): string {
  return value === undefined ? t('campo assente', 'field missing') : (JSON.stringify(value) ?? '');
}

function outputOf(trial: Trial, suite: Suite | null): unknown {
  if (trial.output !== undefined) return trial.output;
  return caseIn(suite, trial.case)?.replay?.[trial.variant]?.output;
}

/** Live models answer with text, so a JSON answer may still need parsing. */
function asJSON(value: unknown): unknown {
  if (typeof value !== 'string') return value;
  try {
    return JSON.parse(value);
  } catch {
    return value;
  }
}

/** The part of an answer that a grader looks at, or undefined when the answer is not in the report. */
function answerFor(trial: Trial, suite: Suite | null, grader?: Grader): string | undefined {
  const output = outputOf(trial, suite);
  if (output === undefined) return undefined;
  return grader?.type === 'field' && grader.path ? show(pointer(asJSON(output), grader.path)) : asText(output);
}

function findingsFor(trial: Trial, suite: Suite | null): Finding[] {
  if (trial.error) return [{ label: t('Errore di esecuzione', 'Execution error'), reason: trial.error }];
  const c = caseIn(suite, trial.case);
  return trial.grades
    .filter((g) => g.verdict !== 'correct')
    .map((g) => {
      const grader = [...(c?.graders || []), ...(suite?.graders || [])].find((x) => x.id === g.grader);
      const received = answerFor(trial, suite, grader);
      if (c && received !== undefined && grader?.type === 'field' && grader.path) {
        return {
          label: grader.path.slice(1),
          expected: show(pointer(asJSON(c.expected), grader.path)),
          received,
          grader,
        };
      }
      if (c && received !== undefined && grader?.type === 'exact') {
        return { label: g.grader, expected: asText(c.expected), received, grader };
      }
      return {
        label: g.grader,
        received,
        reason:
          g.reason ||
          (g.verdict === 'unknown'
            ? t('Il controllo non ha dato un verdetto.', 'The check gave no verdict.')
            : t('Controllo non superato.', 'Check failed.')),
        grader,
      };
    });
}

function questionOf(id: string, suite: Suite | null): string {
  const c = caseIn(suite, id);
  return c ? caseQuestion(c) : t(`Caso ${id}`, `Case ${id}`);
}

/**
 * Groups failed trials by case. Pass the suite only when it produced this report:
 * an imported report may come from another version of the same cases.
 */
export function failedCases(report: Report, variant: string, suite: Suite | null): FailedCase[] {
  const byCase = new Map<string, Trial[]>();
  for (const t of report.trials) {
    if (t.variant === variant) byCase.set(t.case, [...(byCase.get(t.case) || []), t]);
  }
  return [...byCase]
    .filter(([, trials]) => trials.some((t) => !t.passed))
    .map(([id, trials]) => {
      const failed = trials.filter((t) => !t.passed);
      return {
        id,
        question: questionOf(id, suite),
        critical: Boolean(failed[0].critical),
        failed: failed.length,
        runs: trials.length,
        findings: findingsFor(failed[0], suite),
      };
    })
    .sort((a, b) => Number(b.critical) - Number(a.critical));
}

/** A report together with the suite that produced it. The suite is null for an imported report. */
export type Run = { report: Report; suite: Suite | null };
export type Change = {
  variant: string;
  id: string;
  question: string;
  critical: boolean;
  findings: { label: string; expected?: string; before?: string; after?: string; reason?: string }[];
};

/** Cases that changed result, with the answer given before and the one given now. */
export function changedCases(kind: 'worse' | 'better', diff: VariantDiff, now: Run, before: Run | null): Change[] {
  const wrong = kind === 'worse' ? now : before;
  const right = kind === 'worse' ? before : now;
  return ((kind === 'worse' ? diff.regressions : diff.improvements) || []).map((entry) => {
    const same = (t: Trial) => t.variant === diff.variant && t.case === entry.case;
    const failed = wrong?.report.trials.find((t) => same(t) && !t.passed);
    const passed = right?.report.trials.find((t) => same(t) && t.passed);
    const findings = failed ? findingsFor(failed, wrong!.suite) : [];
    return {
      variant: diff.variant,
      id: entry.case,
      question: questionOf(entry.case, now.suite || before?.suite || null),
      critical: Boolean(entry.critical),
      findings: findings.map((f) => {
        const other = passed ? answerFor(passed, right!.suite, f.grader) : undefined;
        return {
          label: f.label,
          expected: f.expected,
          reason: f.reason,
          before: kind === 'worse' ? other : f.received,
          after: kind === 'worse' ? f.received : other,
        };
      }),
    };
  });
}

/** One row for each trial, for a spreadsheet. */
export function reportCSV(report: Report): string {
  const cell = (value: unknown) => {
    const text = value == null ? '' : typeof value === 'string' ? value : JSON.stringify(value);
    // A spreadsheet runs a cell that starts like a formula, and answers can come from anyone.
    const safe = typeof value !== 'number' && /^[=+\-@\t\r]/.test(text) ? `'${text}` : text;
    return /[",;\n\r]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe;
  };
  const rows: unknown[][] = [
    ['variant', 'case', 'category', 'repeat', 'critical', 'passed', 'failed_checks', 'reasons', 'output'],
    ...report.trials.map((x) => {
      const failed = x.grades.filter((g) => g.verdict !== 'correct');
      return [
        x.variant,
        x.case,
        x.category,
        x.repeat,
        Boolean(x.critical),
        x.passed,
        failed.map((g) => g.grader).join(' '),
        x.error ||
          failed
            .map((g) => g.reason)
            .filter(Boolean)
            .join(' '),
        x.output,
      ];
    }),
  ];
  // The mark at the start tells Excel that accents are UTF-8.
  return `\ufeff${rows.map((r) => r.map(cell).join(',')).join('\r\n')}\r\n`;
}
