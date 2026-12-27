import { useState } from 'react';
import { Grader, Suite, Variant } from '../types';
import { JSONDraftEditor } from './JSONDraftEditor';

type Props = {
  suite: Suite;
  onUpdate: (patch: Partial<Suite>) => void;
};

export function MethodsStep({ suite, onUpdate }: Props) {
  const [devGraders, setDevGraders] = useState(false);

  const updateVariant = (idx: number, patch: Partial<Variant>) => {
    onUpdate({
      variants: suite.variants.map((v, i) => (i === idx ? { ...v, ...patch } : v)),
    });
  };

  const updateGrader = (idx: number, patch: Partial<Grader>) => {
    onUpdate({
      graders: suite.graders.map((g, i) => (i === idx ? { ...g, ...patch } : g)),
    });
  };

  const toggleJudge = () => {
    if (suite.judge) {
      onUpdate({ judge: undefined });
      return;
    }
    onUpdate({
      judge: {
        id: 'judge',
        provider: 'anthropic',
        model: '',
        max_tokens: 1024,
        key_env: 'ANTHROPIC_API_KEY',
      },
    });
  };

  return (
    <>
      <div className="card">
        <h2>04 Varianti e modelli</h2>
        <p className="muted">
          Confronta prompt diversi prima di passare a un modello più costoso. Usa riferimenti
          chiave (<code>key_env</code>), mai segreti in chiaro nel JSON.
        </p>

        {suite.variants.map((v, idx) => (
          <div className="item-card" key={idx}>
            <div className="grid triple">
              <label className="field">
                <span>ID variante</span>
                <input
                  value={v.id}
                  onChange={(e) => updateVariant(idx, { id: e.target.value })}
                />
              </label>
              <label className="field">
                <span>Provider</span>
                <select
                  value={v.provider}
                  onChange={(e) => updateVariant(idx, { provider: e.target.value })}
                >
                  <option value="replay">replay (locale)</option>
                  <option value="anthropic">anthropic</option>
                  <option value="openai">openai (compatibile)</option>
                  <option value="http">http (staging custom)</option>
                </select>
              </label>
              <label className="field">
                <span>Formato risposta</span>
                <select
                  value={v.response_format || ''}
                  onChange={(e) =>
                    updateVariant(idx, {
                      response_format: e.target.value as '' | 'text' | 'json',
                    })
                  }
                >
                  <option value="">auto (oggetti JSON)</option>
                  <option value="text">text (nessun parsing)</option>
                  <option value="json">json (forzato)</option>
                </select>
              </label>
            </div>

            <label className="field">
              <span>System prompt</span>
              <textarea
                rows={3}
                value={v.prompt || ''}
                onChange={(e) => updateVariant(idx, { prompt: e.target.value })}
              />
            </label>

            {v.provider !== 'replay' && (
              <div className="grid triple">
                <label className="field">
                  <span>Model ID</span>
                  <input
                    value={v.model || ''}
                    onChange={(e) => updateVariant(idx, { model: e.target.value })}
                  />
                </label>
                <label className="field">
                  <span>Key reference (--bind-key)</span>
                  <input
                    value={v.key_env || ''}
                    onChange={(e) => updateVariant(idx, { key_env: e.target.value })}
                  />
                </label>
                {v.provider === 'http' || v.provider === 'openai' ? (
                  <label className="field">
                    <span>Endpoint HTTPS</span>
                    <input
                      value={v.endpoint || ''}
                      placeholder={
                        v.provider === 'openai'
                          ? 'https://api.openai.com/v1/chat/completions'
                          : 'https://staging.example.com/eval'
                      }
                      onChange={(e) => updateVariant(idx, { endpoint: e.target.value })}
                    />
                  </label>
                ) : (
                  <label className="field">
                    <span>Max tokens</span>
                    <input
                      type="number"
                      min={1}
                      max={65536}
                      value={v.max_tokens || 1024}
                      onChange={(e) => updateVariant(idx, { max_tokens: Number(e.target.value) })}
                    />
                  </label>
                )}
              </div>
            )}

            <div className="grid triple">
              <label className="field">
                <span>Temperature</span>
                <input
                  type="number"
                  step={0.1}
                  min={0}
                  max={2}
                  value={v.temperature ?? ''}
                  placeholder="default"
                  onChange={(e) =>
                    updateVariant(idx, {
                      temperature: e.target.value === '' ? undefined : Number(e.target.value),
                    })
                  }
                />
              </label>
              <label className="field">
                <span>USD / 1M input</span>
                <input
                  type="number"
                  step={0.001}
                  min={0}
                  value={v.input_usd_per_million ?? ''}
                  onChange={(e) =>
                    updateVariant(idx, {
                      input_usd_per_million:
                        e.target.value === '' ? undefined : Number(e.target.value),
                    })
                  }
                />
              </label>
              <label className="field">
                <span>USD / 1M output</span>
                <input
                  type="number"
                  step={0.001}
                  min={0}
                  value={v.output_usd_per_million ?? ''}
                  onChange={(e) =>
                    updateVariant(idx, {
                      output_usd_per_million:
                        e.target.value === '' ? undefined : Number(e.target.value),
                    })
                  }
                />
              </label>
            </div>

            <div className="actions">
              <button
                className="quiet"
                onClick={() =>
                  onUpdate({ variants: suite.variants.filter((_, i) => i !== idx) })
                }
              >
                Rimuovi variante
              </button>
            </div>
          </div>
        ))}

        <div className="actions">
          <button
            onClick={() =>
              onUpdate({
                variants: [
                  ...suite.variants,
                  { id: `variant-${suite.variants.length + 1}`, provider: 'replay', prompt: '' },
                ],
              })
            }
          >
            + Aggiungi variante
          </button>
        </div>
      </div>

      <div className="card">
        <div className="row">
          <div>
            <h2>Metodi di valutazione (Grader)</h2>
            <p className="muted">
              Preferisci grader deterministici. Tutti i grader configurati devono risultare
              corretti perché un trial passi.
            </p>
          </div>
          <button className="ghost" onClick={() => setDevGraders((v) => !v)}>
            {devGraders ? 'Vista guidata' : 'JSON avanzato'}
          </button>
        </div>

        {devGraders ? (
          <JSONDraftEditor
            label="Grader JSON (sviluppatore)"
            value={suite.graders}
            expectArray
            onCommit={(val) => onUpdate({ graders: val as Grader[] })}
          />
        ) : (
          suite.graders.map((g, idx) => (
            <div className="item-card" key={idx}>
              <div className="grid">
                <label className="field">
                  <span>ID grader</span>
                  <input
                    value={g.id}
                    onChange={(e) => updateGrader(idx, { id: e.target.value })}
                  />
                </label>
                <label className="field">
                  <span>Tipo</span>
                  <select
                    value={g.type}
                    onChange={(e) => updateGrader(idx, { type: e.target.value })}
                  >
                    <option value="exact">exact (JSON canonico)</option>
                    <option value="field">field (JSON Pointer)</option>
                    <option value="contains">contains (keyword)</option>
                    <option value="not_contains">not_contains (termine vietato)</option>
                    <option value="regex">regex</option>
                    <option value="json_schema">json_schema</option>
                    <option value="tool_calls">tool_calls (azioni agente)</option>
                    <option value="rag_groundedness">rag_groundedness (fedeltà ai documenti)</option>
                    <option value="rag_context_recall">rag_context_recall (copertura documenti)</option>
                    <option value="human">human (review hash)</option>
                    <option value="judge">judge (rubrica LLM)</option>
                  </select>
                </label>
              </div>
              {g.type === 'field' && (
                <label className="field">
                  <span>JSON Pointer (es. /sku)</span>
                  <input
                    value={g.path || ''}
                    onChange={(e) => updateGrader(idx, { path: e.target.value })}
                  />
                </label>
              )}
              {(g.type === 'contains' || g.type === 'not_contains') && (
                <label className="field">
                  <span>Valore da verificare</span>
                  <input
                    value={typeof g.value === 'string' ? g.value : ''}
                    onChange={(e) => updateGrader(idx, { value: e.target.value })}
                  />
                </label>
              )}
              {g.type === 'regex' && (
                <label className="field">
                  <span>Pattern regex</span>
                  <input
                    value={g.pattern || ''}
                    onChange={(e) => updateGrader(idx, { pattern: e.target.value })}
                  />
                </label>
              )}
              {g.type === 'tool_calls' && (
                <div className="grid triple">
                  <label className="field">
                    <span>Tool obbligatori (virgola)</span>
                    <input
                      value={(g.required_tools || []).join(', ')}
                      placeholder="lookup_order, search_kb"
                      onChange={(e) =>
                        updateGrader(idx, {
                          required_tools: e.target.value
                            .split(',')
                            .map((s) => s.trim())
                            .filter(Boolean),
                        })
                      }
                    />
                  </label>
                  <label className="field">
                    <span>Tool vietati (virgola)</span>
                    <input
                      value={(g.forbidden_tools || []).join(', ')}
                      placeholder="delete_account"
                      onChange={(e) =>
                        updateGrader(idx, {
                          forbidden_tools: e.target.value
                            .split(',')
                            .map((s) => s.trim())
                            .filter(Boolean),
                        })
                      }
                    />
                  </label>
                  <label className="field">
                    <span>Max chiamate tool</span>
                    <input
                      type="number"
                      min={0}
                      value={g.max_tool_calls ?? ''}
                      placeholder="illimitato"
                      onChange={(e) =>
                        updateGrader(idx, {
                          max_tool_calls:
                            e.target.value === '' ? undefined : Number(e.target.value),
                        })
                      }
                    />
                  </label>
                  <label className="field">
                    <span>Ordine stretto</span>
                    <input
                      type="checkbox"
                      checked={Boolean(g.ordered)}
                      onChange={(e) => updateGrader(idx, { ordered: e.target.checked })}
                    />
                  </label>
                </div>
              )}
              {(g.type === 'rag_groundedness' || g.type === 'rag_context_recall') && (
                <label className="field">
                  <span>Soglia minima (0.0 – 1.0, default 0.7)</span>
                  <input
                    type="number"
                    step={0.05}
                    min={0}
                    max={1}
                    value={g.threshold ?? 0.7}
                    onChange={(e) =>
                      updateGrader(idx, {
                        threshold: e.target.value === '' ? undefined : Number(e.target.value),
                      })
                    }
                  />
                </label>
              )}
              {g.type === 'judge' && (
                <label className="field">
                  <span>Rubrica di valutazione</span>
                  <textarea
                    rows={2}
                    value={g.rubric || ''}
                    onChange={(e) => updateGrader(idx, { rubric: e.target.value })}
                  />
                </label>
              )}
              {g.type === 'json_schema' && (
                <JSONDraftEditor
                  label="JSON Schema (subset draft)"
                  value={g.schema || { type: 'object' }}
                  onCommit={(val) =>
                    updateGrader(idx, { schema: val as Record<string, unknown> })
                  }
                />
              )}
              <div className="actions">
                <button
                  className="quiet"
                  onClick={() =>
                    onUpdate({ graders: suite.graders.filter((_, i) => i !== idx) })
                  }
                >
                  Rimuovi grader
                </button>
              </div>
            </div>
          ))
        )}

        <div className="actions">
          <button
            onClick={() =>
              onUpdate({
                graders: [
                  ...suite.graders,
                  { id: `grader-${suite.graders.length + 1}`, type: 'exact' },
                ],
              })
            }
          >
            + Aggiungi grader
          </button>
          <button className="ghost" onClick={toggleJudge}>
            {suite.judge ? 'Disattiva LLM judge' : '+ Configura LLM judge'}
          </button>
        </div>

        {suite.judge && (
          <div className="item-card">
            <h3>Configurazione LLM Judge</h3>
            <div className="grid triple">
              <label className="field">
                <span>Provider judge</span>
                <select
                  value={suite.judge.provider}
                  onChange={(e) =>
                    onUpdate({ judge: { ...suite.judge!, provider: e.target.value } })
                  }
                >
                  <option value="anthropic">anthropic</option>
                  <option value="openai">openai</option>
                  <option value="http">http</option>
                </select>
              </label>
              <label className="field">
                <span>Model ID judge</span>
                <input
                  value={suite.judge.model || ''}
                  onChange={(e) =>
                    onUpdate({ judge: { ...suite.judge!, model: e.target.value } })
                  }
                />
              </label>
              <label className="field">
                <span>Key reference</span>
                <input
                  value={suite.judge.key_env || ''}
                  onChange={(e) =>
                    onUpdate({ judge: { ...suite.judge!, key_env: e.target.value } })
                  }
                />
              </label>
            </div>
          </div>
        )}
      </div>
    </>
  );
}
