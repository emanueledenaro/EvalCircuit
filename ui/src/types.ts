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

export function detectDatasetWarnings(cases: EvalCase[], repeats: number, variants: Variant[]): string[] {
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

function extractHost(endpoint?: string): string | null {
  if (!endpoint) return null;
  try {
    return new URL(endpoint).host || null;
  } catch {
    return null;
  }
}

export function buildHandoffCommand(suite: Suite): string {
  const target = suite.variants[suite.variants.length - 1];
  const variantID = target?.id || 'candidate';
  const hosts = new Set<string>();
  const bindings: string[] = [];
  let officialAnthropic = false;

  const inspectVariant = (v?: Variant) => {
    if (!v) return;
    if (v.provider === 'anthropic') {
      const h = extractHost(v.endpoint);
      if (h) {
        hosts.add(h);
        bindings.push(`--bind-key ${(v.key_env || 'ANTHROPIC_API_KEY')}@${h.toLowerCase()}=ANTHROPIC_API_KEY`);
      } else {
        officialAnthropic = true;
        bindings.push(`--bind-key ${(v.key_env || 'ANTHROPIC_API_KEY')}@api.anthropic.com=ANTHROPIC_API_KEY`);
      }
    } else if (v.provider === 'openai') {
      const h = extractHost(v.endpoint) || 'api.openai.com';
      hosts.add(h);
      if (v.key_env || h === 'api.openai.com') {
        bindings.push(`--bind-key ${(v.key_env || 'OPENAI_API_KEY')}@${h.toLowerCase()}=OPENAI_API_KEY`);
      }
    } else if (v.provider === 'http') {
      const h = extractHost(v.endpoint);
      if (h) hosts.add(h);
      if (v.key_env) {
        bindings.push(`--bind-key ${v.key_env}${h ? '@' + h.toLowerCase() : ''}=<ENV_VAR>`);
      }
    }
  };

  inspectVariant(target);
  const allGraders = [...suite.graders, ...suite.cases.flatMap((c) => c.graders || [])];
  if (allGraders.some((g) => g.type === 'judge')) {
    inspectVariant(suite.judge);
  }

  const extras: string[] = [];
  if (officialAnthropic) extras.push('--allow-official-anthropic');
  for (const h of Array.from(hosts).sort()) extras.push(`--allow-host ${h}`);
  for (const b of Array.from(new Set(bindings)).sort()) extras.push(b);
  if (allGraders.some((g) => g.type === 'human')) extras.push('--reviews reviews.json');
  const suffix = extras.length > 0 ? ' ' + extras.join(' ') : '';
  return [
    'evalcircuit run --config suite.json --split holdout \\',
    `  --variant ${JSON.stringify(variantID)} --baseline approved.json \\`,
    '  --require-real --allow-network --max-budget-usd <LIMIT> \\',
    `  --baseline-key-env <SIGN_KEY_ENV> --require-signed-baseline${suffix} \\`,
    '  --out report.json',
  ].join('\n');
}
