import { t } from './i18n';

export type Message = {
  role: 'user' | 'assistant' | 'system' | string;
  content: string;
};

export type ToolCall = {
  name: string;
  arguments?: Record<string, unknown>;
};

export type ReplayRecord = {
  output: unknown;
  tool_calls?: ToolCall[];
  input_tokens?: number;
  output_tokens?: number;
  latency_ms?: number;
  model_resolved?: string;
  stop_reason?: string;
};

export type Variant = {
  id: string;
  provider: 'replay' | 'http' | 'anthropic' | 'openai' | string;
  model?: string;
  prompt?: string;
  endpoint?: string;
  key_env?: string;
  max_tokens?: number;
  temperature?: number;
  top_p?: number;
  response_format?: '' | 'text' | 'json';
  input_usd_per_million?: number;
  output_usd_per_million?: number;
};

export type Grader = {
  id: string;
  type:
    | 'exact'
    | 'field'
    | 'contains'
    | 'not_contains'
    | 'regex'
    | 'json_schema'
    | 'human'
    | 'judge'
    | 'tool_calls'
    | 'rag_groundedness'
    | 'rag_context_recall'
    | string;
  path?: string;
  value?: unknown;
  pattern?: string;
  schema?: Record<string, unknown>;
  rubric?: string;
  criteria?: string[];
  threshold?: number;
  max_tool_calls?: number;
  ordered?: boolean;
  required_tools?: string[];
  forbidden_tools?: string[];
};

export type EvalCase = {
  id: string;
  split: 'dev' | 'holdout' | 'live' | string;
  category: string;
  critical?: boolean;
  input: unknown;
  messages?: Message[];
  context?: string[];
  expected: unknown;
  expected_tools?: ToolCall[];
  graders?: Grader[];
  replay?: Record<string, ReplayRecord>;
};

export type Suite = {
  version: number;
  name: string;
  objective: string;
  accuracy_floor: number;
  max_regression_pp: number;
  max_p95_ms?: number;
  max_cost_per_correct_usd?: number;
  repeats: number;
  workers: number;
  timeout_seconds: number;
  variants: Variant[];
  graders: Grader[];
  cases: EvalCase[];
  judge?: Variant;
};

export type ConfidenceInterval = {
  low: number;
  high: number;
};

export type Stat = {
  variant: string;
  provider: string;
  accuracy: number;
  ci95?: ConfidenceInterval;
  total: number;
  effective_samples?: number;
  replay_inflation?: boolean;
  correct: number;
  critical_failures: number;
  p95_ms: number;
  total_cost_usd?: number | null;
  cost_per_correct_usd: number | null;
  passed: boolean;
  reasons: string[];
};

export type TrialVerdict = {
  grader: string;
  verdict: string;
  reason?: string;
  error_kind?: string;
};

export type Trial = {
  variant: string;
  case: string;
  category?: string;
  repeat: number;
  passed: boolean;
  critical?: boolean;
  grades: TrialVerdict[];
  error?: string;
  error_kind?: string;
  output_hash?: string;
  /** Present only in reports made with --include-data. */
  output?: unknown;
  tool_call_count?: number;
  tool_calls?: ToolCall[];
  model_resolved?: string;
};

export type CaseDiffEntry = {
  variant: string;
  case: string;
  critical?: boolean;
  baseline_passed: boolean;
  candidate_passed: boolean;
};

export type VariantDiff = {
  variant: string;
  paired_cases: number;
  regressions?: CaseDiffEntry[];
  improvements?: CaseDiffEntry[];
  unchanged_pass: number;
  unchanged_fail: number;
  mcnemar_p_value?: number | null;
};

export type Provenance = {
  evalcircuit_version: string;
  vcs_revision?: string;
  go_version: string;
  execution_mode: string;
  models_resolved?: Record<string, string>;
};

export type Report = {
  version?: number;
  suite: string;
  split: string;
  timestamp?: string;
  floor: number;
  gate_passed: boolean;
  failure_kind?: string;
  budget_limit_usd?: number;
  budget_guaranteed?: boolean;
  budget_guarantee_note?: string;
  recommended?: string;
  policy_hash?: string;
  provenance?: Provenance;
  diff?: VariantDiff[];
  signature?: string;
  stats: Stat[];
  trials: Trial[];
};

/** Problems that make a result less reliable. `needed` is how many holdout cases can prove the accuracy floor. */
export function detectDatasetWarnings(cases: EvalCase[], repeats: number, variants: Variant[], needed = 20): string[] {
  const warnings: string[] = [];
  const normalizeText = (s: string) => s.trim().toLowerCase().replace(/\s+/g, ' ');
  const caseFingerprint = (c: EvalCase) => {
    if (c.messages && c.messages.length > 0) {
      return JSON.stringify({
        input: c.input ?? null,
        messages: c.messages.map((m) => ({
          role: m.role.trim().toLowerCase(),
          content: normalizeText(m.content),
        })),
      });
    }
    return typeof c.input === 'string' ? normalizeText(c.input) : JSON.stringify(c.input ?? null);
  };

  const devInputs = new Set(cases.filter((c) => c.split === 'dev').map(caseFingerprint));
  const holdoutCases = cases.filter((c) => c.split === 'holdout');
  const leakage = holdoutCases.filter((c) => devInputs.has(caseFingerprint(c)));
  if (leakage.length > 0) {
    warnings.push(
      leakage.length === 1
        ? t(
            `Il caso ${leakage[0].id} è sia in Sviluppo sia in Verifica. Cambiane uno, altrimenti il risultato è falsato.`,
            `Case ${leakage[0].id} is in both Development and Holdout. Change one, or the result will be skewed.`,
          )
        : t(
            `Questi casi sono sia in Sviluppo sia in Verifica: ${leakage.map((c) => c.id).join(', ')}. Cambiali, altrimenti il risultato è falsato.`,
            `These cases are in both Development and Holdout: ${leakage.map((c) => c.id).join(', ')}. Change them, or the result will be skewed.`,
          ),
    );
  }
  const devCrit = cases.filter((c) => c.split === 'dev' && c.critical).length;
  const holdCrit = holdoutCases.filter((c) => c.critical).length;
  if (holdoutCases.length > 0 && holdCrit === 0 && devCrit > 0) {
    warnings.push(
      t(
        'I casi critici sono solo in Sviluppo. Mettine almeno uno in Verifica.',
        'Critical cases are only in Development. Put at least one in Holdout.',
      ),
    );
  }
  if (holdoutCases.length > 0 && holdoutCases.length < needed) {
    warnings.push(
      t(
        `Hai solo ${holdoutCases.length} ${holdoutCases.length === 1 ? 'caso' : 'casi'} di Verifica: il risultato sarà poco preciso. Per dimostrare la soglia richiesta ne servono almeno ${needed}.`,
        `You only have ${holdoutCases.length} Holdout ${holdoutCases.length === 1 ? 'case' : 'cases'}: the result will be imprecise. Proving the required score takes at least ${needed}.`,
      ),
    );
  }
  if (repeats > 1 && variants.some((v) => v.provider === 'replay')) {
    warnings.push(
      t(
        `Le risposte registrate sono sempre uguali: ripeterle ${repeats} volte non rende il risultato più sicuro.`,
        `Recorded answers never change: repeating them ${repeats} times does not make the result any safer.`,
      ),
    );
  }
  return warnings;
}

function extractHost(endpoint?: string): string | null {
  if (!endpoint) return null;
  try {
    return new URL(endpoint).host || null;
  } catch {
    return null;
  }
}

/**
 * The first value of the suite that is not safe to paste in a terminal, or null.
 * A suite can come from someone else, and a name such as "KEY;command" would run.
 */
export function unsafeInTerminal(suite: Suite): string | null {
  const plain = /^[\w.-]*$/;
  const plainHost = /^[\w.:[\]-]*$/;
  for (const v of [...suite.variants, ...(suite.judge ? [suite.judge] : [])]) {
    if (!/^[\w.:-]*$/.test(String(v.id ?? ''))) return String(v.id);
    if (!plain.test(String(v.key_env ?? ''))) return String(v.key_env);
    if (!plainHost.test(extractHost(v.endpoint) || '')) return String(v.endpoint);
  }
  return null;
}

/** Flags the CLI needs to reach the models used by these variants and by the judge. */
function networkFlags(suite: Suite, variants: Variant[]): string[] {
  const hosts = new Set<string>();
  const bindings: string[] = [];
  let officialAnthropic = false;

  const inspectVariant = (v?: Variant) => {
    if (!v) return;
    if (v.provider === 'anthropic') {
      const h = extractHost(v.endpoint);
      if (h) {
        hosts.add(h);
        bindings.push(`--bind-key ${v.key_env || 'ANTHROPIC_API_KEY'}@${h.toLowerCase()}=ANTHROPIC_API_KEY`);
      } else {
        officialAnthropic = true;
        bindings.push(`--bind-key ${v.key_env || 'ANTHROPIC_API_KEY'}@api.anthropic.com=ANTHROPIC_API_KEY`);
      }
    } else if (v.provider === 'openai') {
      const h = extractHost(v.endpoint) || 'api.openai.com';
      hosts.add(h);
      if (v.key_env || h === 'api.openai.com') {
        bindings.push(`--bind-key ${v.key_env || 'OPENAI_API_KEY'}@${h.toLowerCase()}=OPENAI_API_KEY`);
      }
    } else if (v.provider === 'http') {
      const h = extractHost(v.endpoint);
      if (h) hosts.add(h);
      if (v.key_env) {
        bindings.push(`--bind-key ${v.key_env}${h ? '@' + h.toLowerCase() : ''}=<ENV_VAR>`);
      }
    }
  };

  variants.forEach(inspectVariant);
  const allGraders = [...suite.graders, ...suite.cases.flatMap((c) => c.graders || [])];
  if (allGraders.some((g) => g.type === 'judge')) {
    inspectVariant(suite.judge);
  }

  const extras: string[] = [];
  if (officialAnthropic) extras.push('--allow-official-anthropic');
  for (const h of Array.from(hosts).sort()) extras.push(`--allow-host ${h}`);
  for (const b of Array.from(new Set(bindings)).sort()) extras.push(b);
  if (allGraders.some((g) => g.type === 'human')) extras.push('--reviews reviews.json');
  return extras;
}

/** Everything the web interface cannot run by itself, ready to paste in a terminal. */
export function buildRunCommand(suite: Suite, split: string): string {
  return [
    `evalcircuit run --config suite.json --split ${split}`,
    '--allow-network',
    ...networkFlags(suite, suite.variants),
    '--max-budget-usd 1.00',
    '--out report.json',
  ].join(' \\\n  ');
}

/** Only recorded answers can be tested here. Models and AI judges need the CLI. */
export function needsTerminal(suite: Suite): boolean {
  return Boolean(suite.judge) || suite.variants.some((v) => v.provider !== 'replay');
}

/** The command that blocks a release, for any CI. */
export function buildHandoffCommand(suite: Suite): string {
  const target = suite.variants[suite.variants.length - 1];
  const variantID = target?.id || 'candidate';
  if (!needsTerminal(suite)) {
    return [
      `evalcircuit run --config suite.json --variant ${JSON.stringify(variantID)}`,
      '--baseline approved.json --fail-on-regression',
      '--out report.json --summary summary.md',
    ].join(' \\\n  ');
  }
  const extras = networkFlags(suite, target ? [target] : []);
  const suffix = extras.length > 0 ? ' ' + extras.join(' ') : '';
  return [
    'evalcircuit run --config suite.json --split holdout \\',
    `  --variant ${JSON.stringify(variantID)} --baseline approved.json --fail-on-regression \\`,
    '  --require-real --allow-network --max-budget-usd <LIMIT> \\',
    `  --baseline-key-env <SIGN_KEY_ENV> --require-signed-baseline${suffix} \\`,
    '  --out report.json',
  ].join('\n');
}

/** Must be a version that has been released, because GitHub downloads it. A test keeps it equal to package.json. */
export const ACTION = 'emanueledenaro/EvalCircuit@v0.5.0';

/** The file that makes GitHub run the test on every pull request. */
export function buildWorkflow(suite: Suite, language: string): string {
  const target = suite.variants[suite.variants.length - 1];
  const live = needsTerminal(suite);
  const flags = live
    ? ['--allow-network', '--max-budget-usd=1.00', ...networkFlags(suite, target ? [target] : [])].map((f) =>
        f.replace(' ', '='),
      )
    : [];
  const keys = [...new Set(flags.filter((f) => f.startsWith('--bind-key=')).map((f) => f.split('=').pop()!))];
  return [
    'name: EvalCircuit',
    'on: pull_request',
    'permissions:',
    '  contents: read',
    '  pull-requests: write',
    'jobs:',
    '  eval:',
    '    runs-on: ubuntu-latest',
    ...(keys.length ? ['    env:', ...keys.map((k) => `      ${k}: \${{ secrets.${k} }}`)] : []),
    '    steps:',
    '      - uses: actions/checkout@v4',
    `      - uses: ${ACTION}`,
    '        with:',
    '          config: suite.json',
    '          baseline: approved.json',
    `          variant: ${JSON.stringify(target?.id || 'candidate')}`,
    `          language: ${language}`,
    ...(flags.length ? ['          args: |', ...flags.map((f) => `            ${f}`)] : []),
  ].join('\n');
}
