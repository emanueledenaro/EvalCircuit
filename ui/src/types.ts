export type ReplayRecord = {
  output: unknown;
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
  type: 'exact' | 'field' | 'contains' | 'not_contains' | 'regex' | 'json_schema' | 'human' | 'judge' | string;
  path?: string;
  value?: unknown;
  pattern?: string;
  schema?: Record<string, unknown>;
  rubric?: string;
  criteria?: string[];
};

export type EvalCase = {
  id: string;
  split: 'dev' | 'holdout' | 'live' | string;
  category: string;
  critical?: boolean;
  input: unknown;
  expected: unknown;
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
  floor: number;
  gate_passed: boolean;
  failure_kind?: string;
  recommended?: string;
  policy_hash?: string;
  provenance?: Provenance;
  diff?: VariantDiff[];
  signature?: string;
  stats: Stat[];
  trials: Trial[];
};

export function detectDatasetWarnings(cases: EvalCase[], repeats: number, variants: Variant[]): string[] {
  const warnings: string[] = [];
  const normalize = (v: unknown) =>
    typeof v === 'string' ? v.trim().toLowerCase().replace(/\s+/g, ' ') : JSON.stringify(v);

  const devInputs = new Set(cases.filter((c) => c.split === 'dev').map((c) => normalize(c.input)));
  const holdoutCases = cases.filter((c) => c.split === 'holdout');
  const leakage = holdoutCases.filter((c) => devInputs.has(normalize(c.input)));
  if (leakage.length > 0) {
    warnings.push(`Contaminazione dev/holdout rilevata su ${leakage.length} casi (${leakage.map((c) => c.id).join(', ')}).`);
  }
  const devCrit = cases.filter((c) => c.split === 'dev' && c.critical).length;
  const holdCrit = holdoutCases.filter((c) => c.critical).length;
  if (holdoutCases.length > 0 && holdCrit === 0 && devCrit > 0) {
    warnings.push(`Attenzione: ${devCrit} casi critici presenti solo in dev e nessuno in holdout.`);
  }
  if (holdoutCases.length > 0 && holdoutCases.length < 20) {
    warnings.push(`Holdout piccolo (${holdoutCases.length} casi): gli intervalli di confidenza al 95% saranno ampi.`);
  }
  if (repeats > 1 && variants.some((v) => v.provider === 'replay')) {
    warnings.push(`Ripetizioni=${repeats} su varianti replay: gli output statici non sono osservazioni indipendenti.`);
  }
  return warnings;
}

export function buildHandoffCommand(suite: Suite): string {
  const target = suite.variants[suite.variants.length - 1];
  const variantID = target?.id || 'candidate';
  const extras: string[] = [];
  if (target?.endpoint) extras.push('--allow-host <host:port>');
  if (target?.key_env) extras.push(`--bind-key ${target.key_env}=<ENV_VAR>`);
  if (suite.judge?.key_env) extras.push(`--bind-key ${suite.judge.key_env}=<JUDGE_ENV_VAR>`);
  if (suite.graders.some((g) => g.type === 'human')) extras.push('--reviews reviews.json');
  const suffix = extras.length > 0 ? ' ' + extras.join(' ') : '';
  return [
    'evalcircuit run --config suite.json --split holdout \\',
    `  --variant ${JSON.stringify(variantID)} --baseline approved.json \\`,
    '  --require-real --allow-network --max-budget-usd <LIMIT> \\',
    `  --baseline-key-env <SIGN_KEY_ENV> --require-signed-baseline${suffix} \\`,
    '  --out report.json',
  ].join('\n');
}
