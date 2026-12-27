import { describe, expect, it } from 'vitest';
import { buildHandoffCommand, detectDatasetWarnings, EvalCase, Suite } from './types';

function makeBaseSuite(overrides: Partial<Suite> = {}): Suite {
  return {
    version: 1,
    name: 'orders-eval',
    objective: 'Validate order extraction',
    accuracy_floor: 95,
    max_regression_pp: 1,
    repeats: 1,
    workers: 2,
    timeout_seconds: 30,
    variants: [{ id: 'candidate', provider: 'replay' }],
    graders: [{ id: 'exact', type: 'exact' }],
    cases: [
      {
        id: 'c1',
        split: 'holdout',
        category: 'orders',
        critical: true,
        input: 'order 1',
        expected: 'ok',
      },
    ],
    ...overrides,
  };
}

describe('detectDatasetWarnings', () => {
  it('flags dev/holdout contamination with normalized whitespace and casing', () => {
    const cases: EvalCase[] = [
      { id: 'd1', split: 'dev', category: 'a', input: '  Hello   World ', expected: 'x' },
      { id: 'h1', split: 'holdout', category: 'a', input: 'hello world', expected: 'x' },
    ];
    const warnings = detectDatasetWarnings(cases, 1, [{ id: 'v1', provider: 'replay' }]);
    expect(warnings.some((w) => w.includes('sia in Sviluppo sia in Verifica') && w.includes('h1'))).toBe(true);
  });

  it('distinguishes multi-turn cases by messages without false contamination', () => {
    const cases: EvalCase[] = [
      {
        id: 'd1',
        split: 'dev',
        category: 'agent',
        input: null,
        messages: [{ role: 'user', content: 'Cancel order 100' }],
        expected: 'ok',
      },
      {
        id: 'h1',
        split: 'holdout',
        category: 'agent',
        input: null,
        messages: [{ role: 'user', content: 'Track order 200' }],
        expected: 'ok',
      },
    ];
    const warnings = detectDatasetWarnings(cases, 1, [{ id: 'v1', provider: 'replay' }]);
    expect(warnings.some((w) => w.includes('sia in Sviluppo sia in Verifica'))).toBe(false);
  });

  it('detects contamination on identical multi-turn messages', () => {
    const cases: EvalCase[] = [
      {
        id: 'd1',
        split: 'dev',
        category: 'agent',
        input: null,
        messages: [{ role: 'user', content: 'Cancel  order 100' }],
        expected: 'ok',
      },
      {
        id: 'h1',
        split: 'holdout',
        category: 'agent',
        input: null,
        messages: [{ role: 'user', content: 'cancel order 100' }],
        expected: 'ok',
      },
    ];
    const warnings = detectDatasetWarnings(cases, 1, [{ id: 'v1', provider: 'replay' }]);
    expect(warnings.some((w) => w.includes('sia in Sviluppo sia in Verifica') && w.includes('h1'))).toBe(true);
  });

  it('warns when critical cases exist only in dev, holdout is small, and replay repeats > 1', () => {
    const cases: EvalCase[] = [
      { id: 'd1', split: 'dev', category: 'a', critical: true, input: 'dev-only', expected: 'x' },
      { id: 'h1', split: 'holdout', category: 'a', critical: false, input: 'holdout-1', expected: 'x' },
    ];
    const warnings = detectDatasetWarnings(cases, 3, [{ id: 'v1', provider: 'replay' }]);
    expect(warnings.some((w) => w.includes('casi critici sono solo in Sviluppo'))).toBe(true);
    expect(warnings.some((w) => w.includes('Hai solo 1 caso di Verifica'))).toBe(true);
    expect(warnings.some((w) => w.includes('ripeterle 3 volte'))).toBe(true);
  });
});

describe('buildHandoffCommand', () => {
  it('generates host-scoped --bind-key and --allow-official-anthropic for official Anthropic + OpenAI judge', () => {
    const suite = makeBaseSuite({
      variants: [
        { id: 'baseline', provider: 'replay' },
        { id: 'cand-anth', provider: 'anthropic', model: 'claude-sonnet-4', key_env: 'ANTH_KEY' },
      ],
      graders: [{ id: 'j1', type: 'judge', rubric: 'Be accurate' }],
      judge: {
        id: 'judge',
        provider: 'openai',
        model: 'gpt-4o-mini',
        endpoint: 'https://gateway.internal.example:8443/v1/chat/completions',
        key_env: 'OAI_GW_KEY',
      },
    });
    const cmd = buildHandoffCommand(suite);
    expect(cmd).toContain('--variant "cand-anth"');
    expect(cmd).toContain('--require-real --allow-network');
    expect(cmd).toContain('--require-signed-baseline');
    expect(cmd).toContain('--allow-official-anthropic');
    expect(cmd).toContain('--allow-host gateway.internal.example:8443');
    expect(cmd).toContain('--bind-key ANTH_KEY@api.anthropic.com=ANTHROPIC_API_KEY');
    expect(cmd).toContain('--bind-key OAI_GW_KEY@gateway.internal.example:8443=OPENAI_API_KEY');
  });

  it('includes --reviews when a per-case human grader exists and handles custom HTTP endpoints', () => {
    const suite = makeBaseSuite({
      variants: [
        {
          id: 'staging-http',
          provider: 'http',
          endpoint: 'https://staging.acme.test/eval',
          key_env: 'STAGING_TOKEN',
        },
      ],
      cases: [
        {
          id: 'c1',
          split: 'holdout',
          category: 'orders',
          input: 'hi',
          expected: 'ok',
          graders: [{ id: 'human-spot', type: 'human' }],
        },
      ],
    });
    const cmd = buildHandoffCommand(suite);
    expect(cmd).toContain('--allow-host staging.acme.test');
    expect(cmd).toContain('--bind-key STAGING_TOKEN@staging.acme.test=<ENV_VAR>');
    expect(cmd).toContain('--reviews reviews.json');
    expect(cmd).not.toContain('--allow-official-anthropic');
  });
});
