import { useState } from 'react';
import { EvalCase, Suite, detectDatasetWarnings } from '../types';
import { JSONDraftEditor } from './JSONDraftEditor';

type Props = {
  suite: Suite;
  onChange: (cases: EvalCase[]) => void;
};

function parseValueInput(raw: string): unknown {
  const trimmed = raw.trim();
  if (trimmed === '') return '';
  if (
    trimmed === 'null' ||
    trimmed === 'true' ||
    trimmed === 'false' ||
    trimmed.startsWith('{') ||
    trimmed.startsWith('[') ||
    /^-?\d+(\.\d+)?$/.test(trimmed)
  ) {
    try {
      return JSON.parse(trimmed);
    } catch {
      return raw;
    }
  }
  return raw;
}

function formatValueInput(v: unknown): string {
  if (typeof v === 'string') return v;
  return JSON.stringify(v);
}

export function DatasetStep({ suite, onChange }: Props) {
  const [devMode, setDevMode] = useState(false);
  const warnings = detectDatasetWarnings(suite.cases, suite.repeats, suite.variants);

  const updateCase = (index: number, patch: Partial<EvalCase>) => {
    onChange(suite.cases.map((c, i) => (i === index ? { ...c, ...patch } : c)));
  };

  const removeCase = (index: number) => {
    onChange(suite.cases.filter((_, i) => i !== index));
  };

  const addCase = () => {
    const nextID = `case-${suite.cases.length + 1}`;
    onChange([
      ...suite.cases,
      {
        id: nextID,
        split: 'holdout',
        category: 'ordinary',
        critical: false,
        input: '',
        expected: null,
        replay: {},
      },
    ]);
  };

  return (
    <div className="card">
      <div className="row">
        <div>
          <h2>03 Dataset e approvazione umana</h2>
          <p className="muted">
            Tieni dev e holdout rigorosamente separati. Marca i casi critici di business e fai
            approvare le risposte attese da un referente umano.
          </p>
        </div>
        <button className="ghost" onClick={() => setDevMode((v) => !v)}>
          {devMode ? 'Vista guidata' : 'JSON avanzato'}
        </button>
      </div>

      <div className="metrics">
        <span>
          <strong>{suite.cases.length}</strong>Casi totali
        </span>
        <span>
          <strong>{suite.cases.filter((c) => c.split === 'dev').length}</strong>Dev
        </span>
        <span>
          <strong>{suite.cases.filter((c) => c.split === 'holdout').length}</strong>Holdout
        </span>
        <span>
          <strong>{suite.cases.filter((c) => c.critical).length}</strong>Critici
        </span>
      </div>

      {warnings.map((w, idx) => (
        <div key={idx} className="banner warn">
          {w}
        </div>
      ))}

      {devMode ? (
        <JSONDraftEditor
          label="Dataset JSON completo (modalità sviluppatore)"
          value={suite.cases}
          expectArray
          onCommit={(val) => onChange(val as EvalCase[])}
        />
      ) : (
        <div className="case-list">
          {suite.cases.map((c, idx) => (
            <div key={idx} className="item-card">
              <div className="grid four">
                <label className="field">
                  <span>ID caso</span>
                  <input
                    value={c.id}
                    onChange={(e) => updateCase(idx, { id: e.target.value })}
                  />
                </label>
                <label className="field">
                  <span>Split</span>
                  <select
                    value={c.split}
                    onChange={(e) => updateCase(idx, { split: e.target.value })}
                  >
                    <option value="dev">dev</option>
                    <option value="holdout">holdout</option>
                    <option value="live">live</option>
                  </select>
                </label>
                <label className="field">
                  <span>Categoria</span>
                  <input
                    value={c.category}
                    onChange={(e) => updateCase(idx, { category: e.target.value })}
                  />
                </label>
                <label className="checkbox-field">
                  <input
                    type="checkbox"
                    checked={Boolean(c.critical)}
                    onChange={(e) => updateCase(idx, { critical: e.target.checked })}
                  />
                  <span>Caso critico</span>
                </label>
              </div>
              <div className="grid">
                <label className="field">
                  <span>Input (testo o JSON)</span>
                  <textarea
                    rows={2}
                    value={formatValueInput(c.input)}
                    onChange={(e) => updateCase(idx, { input: parseValueInput(e.target.value) })}
                  />
                </label>
                <label className="field">
                  <span>Output atteso approvato (testo o JSON)</span>
                  <textarea
                    rows={2}
                    value={formatValueInput(c.expected)}
                    onChange={(e) => updateCase(idx, { expected: parseValueInput(e.target.value) })}
                  />
                </label>
              </div>
              <div className="actions">
                <button className="quiet" onClick={() => removeCase(idx)}>
                  Rimuovi caso
                </button>
              </div>
            </div>
          ))}
        </div>
      )}

      <div className="actions">
        <button onClick={addCase}>+ Aggiungi caso</button>
      </div>
    </div>
  );
}
