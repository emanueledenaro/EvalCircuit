import { useState } from 'react';
import { t } from '../i18n';
import { Grader, Suite, Variant } from '../types';
import { Icon, NameField, Option, Pick } from '../ui';
import { JSONDraftEditor } from './JSONDraftEditor';

type Props = {
  suite: Suite;
  onUpdate: (patch: Partial<Suite>) => void;
  onRemoved: (what: string, undo: () => void) => void;
};

function providers(): Option[] {
  const live = t('Dal vivo, solo dal terminale', 'Live, terminal only');
  return [
    {
      value: 'replay',
      label: t('Risposte registrate', 'Recorded answers'),
      hint: t('Si provano qui nel pannello', 'Tested here in the panel'),
    },
    { value: 'anthropic', label: 'Anthropic', hint: live },
    { value: 'openai', label: t('OpenAI o compatibile', 'OpenAI or compatible'), hint: live },
    { value: 'http', label: t('Il tuo servizio HTTP', 'Your HTTP service'), hint: live },
  ];
}

function graderTypes(): Option[] {
  return [
    { value: 'exact', label: t('Risposta identica a quella attesa', 'Answer identical to the expected one') },
    { value: 'field', label: t('Un campo del JSON è giusto', 'One JSON field is right') },
    { value: 'contains', label: t('Contiene un testo', 'Contains a text') },
    { value: 'not_contains', label: t('Non contiene un testo', 'Does not contain a text') },
    { value: 'regex', label: t('Rispetta un formato (regex)', 'Matches a format (regex)') },
    { value: 'json_schema', label: t('JSON con la struttura giusta', 'JSON with the right shape') },
    { value: 'tool_calls', label: t('Azioni giuste di un agente', 'Right actions by an agent') },
    { value: 'rag_groundedness', label: t('Fedele ai documenti', 'Faithful to the documents') },
    { value: 'rag_context_recall', label: t('Documenti trovati giusti', 'Right documents found') },
    { value: 'human', label: t('Verdetto di una persona', 'Verdict by a person') },
    { value: 'judge', label: t('Verdetto di un giudice AI', 'Verdict by an AI judge') },
  ];
}

function nameOf(options: Option[], value: string): string {
  return options.find((o) => o.value === value)?.label || value;
}

function freeID(prefix: string, used: { id: string }[]): string {
  let n = used.length + 1;
  while (used.some((x) => x.id === `${prefix}-${n}`)) n++;
  return `${prefix}-${n}`;
}

export function MethodsStep({ suite, onUpdate, onRemoved }: Props) {
  const [devGraders, setDevGraders] = useState(false);
  const [openVariant, setOpenVariant] = useState<number | null>(null);
  const [openGrader, setOpenGrader] = useState<number | null>(null);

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
      <div className="top">
        <div>
          <h1>{t('Varianti e controlli', 'Variants and checks')}</h1>
          <p className="lead">
            {t(
              'Le varianti sono le versioni da confrontare. I controlli decidono se una risposta è giusta.',
              'Variants are the versions to compare. Checks decide whether an answer is right.',
            )}
          </p>
        </div>
      </div>
      <section>
        <div className="head">
          <h2>{t('Varianti', 'Variants')}</h2>
          <button
            onClick={() => {
              onUpdate({
                variants: [
                  ...suite.variants,
                  { id: freeID(t('variante', 'variant'), suite.variants), provider: 'replay', prompt: '' },
                ],
              });
              setOpenVariant(suite.variants.length);
            }}
          >
            <Icon name="plus" />
            {t('Aggiungi variante', 'Add variant')}
          </button>
        </div>
        <div className="list">
          {suite.variants.map((v, idx) => (
            <details className="line" key={idx} open={openVariant === idx}>
              <summary
                onClick={(e) => {
                  e.preventDefault();
                  setOpenVariant(openVariant === idx ? null : idx);
                }}
              >
                <span className="question">{v.id}</span>
                <span className="split wide">{nameOf(providers(), v.provider)}</span>
                <Icon name="chevron" />
              </summary>
              {openVariant === idx && (
                <div className="editor">
                  <div className="grid three">
                    <NameField
                      label={t('Nome', 'Name')}
                      value={v.id}
                      taken={suite.variants.filter((_, i) => i !== idx).map((x) => x.id)}
                      onChange={(id) => updateVariant(idx, { id })}
                    />
                    <Pick
                      label={t('Da dove arrivano le risposte', 'Where answers come from')}
                      value={v.provider}
                      options={providers()}
                      onChange={(provider) => updateVariant(idx, { provider })}
                    />
                    <Pick
                      label={t('Formato della risposta', 'Answer format')}
                      value={v.response_format || ''}
                      options={[
                        { value: '', label: t('Automatico', 'Automatic') },
                        { value: 'text', label: t('Testo', 'Text') },
                        { value: 'json', label: t('JSON obbligatorio', 'JSON required') },
                      ]}
                      onChange={(format) => updateVariant(idx, { response_format: format as '' | 'text' | 'json' })}
                    />
                  </div>

                  <label className="field">
                    {t('Istruzioni per il modello (prompt)', 'Instructions for the model (prompt)')}
                    <textarea
                      rows={3}
                      value={v.prompt || ''}
                      onChange={(e) => updateVariant(idx, { prompt: e.target.value })}
                    />
                    {v.provider === 'replay' && (
                      <small>
                        {t(
                          'È solo un promemoria: con risposte registrate cambiare il prompt non cambia il risultato.',
                          'This is only a note: with recorded answers, changing the prompt does not change the result.',
                        )}
                      </small>
                    )}
                  </label>

                  {v.provider !== 'replay' && (
                    <div className="tip">
                      <p>
                        {t(
                          'Con risposte dal vivo il test parte dal terminale e può avere un costo.',
                          'With live answers the test starts from the terminal and can cost money.',
                        )}
                      </p>
                      <a href="#panoramica">{t('Vedi il comando', 'See the command')}</a>
                    </div>
                  )}

                  {v.provider !== 'replay' && (
                    <div className="grid three">
                      <label className="field">
                        {t('Modello', 'Model')}
                        <input value={v.model || ''} onChange={(e) => updateVariant(idx, { model: e.target.value })} />
                      </label>
                      <label className="field">
                        {t('Nome della chiave API', 'API key name')}
                        <input
                          value={v.key_env || ''}
                          onChange={(e) => updateVariant(idx, { key_env: e.target.value })}
                        />
                        <small>
                          {t(
                            'Scrivi il nome della variabile, mai la chiave vera.',
                            'Write the name of the variable, never the real key.',
                          )}
                        </small>
                      </label>
                      {v.provider === 'http' || v.provider === 'openai' ? (
                        <label className="field">
                          {t('Indirizzo HTTPS', 'HTTPS address')}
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
                          {t('Lunghezza massima (token)', 'Maximum length (tokens)')}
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

                  <details className="inner">
                    <summary>{t('Costi e temperatura', 'Costs and temperature')}</summary>
                    <div className="grid three">
                      <label className="field">
                        {t('Temperatura', 'Temperature')}
                        <input
                          type="number"
                          step={0.1}
                          min={0}
                          max={2}
                          value={v.temperature ?? ''}
                          placeholder={t('Predefinita', 'Default')}
                          onChange={(e) =>
                            updateVariant(idx, {
                              temperature: e.target.value === '' ? undefined : Number(e.target.value),
                            })
                          }
                        />
                      </label>
                      <label className="field">
                        {t('Dollari per milione di token in ingresso', 'Dollars per million input tokens')}
                        <input
                          type="number"
                          step={0.001}
                          min={0}
                          value={v.input_usd_per_million ?? ''}
                          onChange={(e) =>
                            updateVariant(idx, {
                              input_usd_per_million: e.target.value === '' ? undefined : Number(e.target.value),
                            })
                          }
                        />
                      </label>
                      <label className="field">
                        {t('Dollari per milione di token in uscita', 'Dollars per million output tokens')}
                        <input
                          type="number"
                          step={0.001}
                          min={0}
                          value={v.output_usd_per_million ?? ''}
                          onChange={(e) =>
                            updateVariant(idx, {
                              output_usd_per_million: e.target.value === '' ? undefined : Number(e.target.value),
                            })
                          }
                        />
                      </label>
                    </div>
                  </details>
                  {suite.variants.length > 1 && (
                    <button
                      className="danger"
                      onClick={() => {
                        const before = suite.variants;
                        onUpdate({ variants: before.filter((_, i) => i !== idx) });
                        setOpenVariant(null);
                        onRemoved(v.id, () => onUpdate({ variants: before }));
                      }}
                    >
                      {t('Rimuovi variante', 'Remove variant')}
                    </button>
                  )}
                </div>
              )}
            </details>
          ))}
        </div>
      </section>

      <section>
        <div className="head">
          <h2>{t('Controlli', 'Checks')}</h2>
          <div className="actions">
            <button onClick={() => setDevGraders((v) => !v)}>
              {devGraders ? t('Torna alla lista', 'Back to the list') : t('Modifica come JSON', 'Edit as JSON')}
            </button>
            {!devGraders && (
              <button
                onClick={() => {
                  onUpdate({
                    graders: [...suite.graders, { id: freeID(t('controllo', 'check'), suite.graders), type: 'exact' }],
                  });
                  setOpenGrader(suite.graders.length);
                }}
              >
                <Icon name="plus" />
                {t('Aggiungi controllo', 'Add check')}
              </button>
            )}
          </div>
        </div>
        <p className="muted">
          {t(
            'Una risposta è giusta solo se supera tutti i controlli.',
            'An answer is right only if it passes every check.',
          )}
        </p>

        {devGraders ? (
          <div className="panel">
            <JSONDraftEditor
              label={t('Tutti i controlli', 'All checks')}
              value={suite.graders}
              expectArray
              onCommit={(val) => onUpdate({ graders: val as Grader[] })}
            />
          </div>
        ) : (
          <div className="list">
            {suite.graders.map((g, idx) => (
              <details className="line" key={idx} open={openGrader === idx}>
                <summary
                  onClick={(e) => {
                    e.preventDefault();
                    setOpenGrader(openGrader === idx ? null : idx);
                  }}
                >
                  <span className="question">{g.id}</span>
                  <span className="split wide">
                    {nameOf(graderTypes(), g.type)}
                    {g.type === 'field' && g.path ? `: ${g.path.slice(1)}` : ''}
                  </span>
                  <Icon name="chevron" />
                </summary>
                {openGrader === idx && (
                  <div className="editor">
                    <div className="grid">
                      <NameField
                        label={t('Nome', 'Name')}
                        value={g.id}
                        taken={suite.graders.filter((_, i) => i !== idx).map((x) => x.id)}
                        onChange={(id) => updateGrader(idx, { id })}
                      />
                      <Pick
                        label={t('Cosa controlla', 'What it checks')}
                        value={g.type}
                        options={graderTypes()}
                        onChange={(type) => updateGrader(idx, { type })}
                      />
                    </div>
                    {g.type === 'field' && (
                      <label className="field">
                        {t('Percorso del campo, per esempio /sku', 'Path of the field, for example /sku')}
                        <input value={g.path || ''} onChange={(e) => updateGrader(idx, { path: e.target.value })} />
                      </label>
                    )}
                    {(g.type === 'contains' || g.type === 'not_contains') && (
                      <label className="field">
                        {t('Testo da cercare', 'Text to look for')}
                        <input
                          value={typeof g.value === 'string' ? g.value : ''}
                          onChange={(e) => updateGrader(idx, { value: e.target.value })}
                        />
                      </label>
                    )}
                    {g.type === 'regex' && (
                      <label className="field">
                        {t('Espressione regolare', 'Regular expression')}
                        <input
                          value={g.pattern || ''}
                          onChange={(e) => updateGrader(idx, { pattern: e.target.value })}
                        />
                      </label>
                    )}
                    {g.type === 'tool_calls' && (
                      <div className="grid three">
                        <label className="field">
                          {t('Azioni obbligatorie, separate da virgola', 'Required actions, separated by commas')}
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
                          {t('Azioni vietate, separate da virgola', 'Forbidden actions, separated by commas')}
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
                          {t('Numero massimo di azioni', 'Maximum number of actions')}
                          <input
                            type="number"
                            min={0}
                            value={g.max_tool_calls ?? ''}
                            placeholder={t('Nessun limite', 'No limit')}
                            onChange={(e) =>
                              updateGrader(idx, {
                                max_tool_calls: e.target.value === '' ? undefined : Number(e.target.value),
                              })
                            }
                          />
                        </label>
                        <label className="check">
                          <input
                            type="checkbox"
                            checked={Boolean(g.ordered)}
                            onChange={(e) => updateGrader(idx, { ordered: e.target.checked })}
                          />
                          <span>{t("Rispetta l'ordine", 'Keep this order')}</span>
                        </label>
                      </div>
                    )}
                    {(g.type === 'rag_groundedness' || g.type === 'rag_context_recall') && (
                      <label className="field">
                        {t('Quante parole devono coincidere, da 0 a 1', 'How many words must match, from 0 to 1')}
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
                        <small>
                          {t(
                            'Confronta le parole, non il significato. Può bloccare una risposta giusta detta in altro modo.',
                            'It compares words, not meaning. It can block a right answer said in another way.',
                          )}
                        </small>
                      </label>
                    )}
                    {g.type === 'judge' && (
                      <label className="field">
                        {t('Regole per il giudice', 'Rules for the judge')}
                        <textarea
                          rows={2}
                          value={g.rubric || ''}
                          onChange={(e) => updateGrader(idx, { rubric: e.target.value })}
                        />
                      </label>
                    )}
                    {g.type === 'json_schema' && (
                      <JSONDraftEditor
                        label={t('Struttura richiesta (JSON Schema)', 'Required shape (JSON Schema)')}
                        value={g.schema || { type: 'object' }}
                        onCommit={(val) => updateGrader(idx, { schema: val as Record<string, unknown> })}
                      />
                    )}
                    {suite.graders.length > 1 && (
                      <button
                        className="danger"
                        onClick={() => {
                          const before = suite.graders;
                          onUpdate({ graders: before.filter((_, i) => i !== idx) });
                          setOpenGrader(null);
                          onRemoved(g.id, () => onUpdate({ graders: before }));
                        }}
                      >
                        {t('Rimuovi controllo', 'Remove check')}
                      </button>
                    )}
                  </div>
                )}
              </details>
            ))}
          </div>
        )}
      </section>

      <section className="panel">
        <div className="row">
          <div>
            <h2>{t('Giudice AI', 'AI judge')}</h2>
            <p className="muted">
              {t(
                'Un modello che valuta il significato delle risposte. Funziona solo dal terminale e ha un costo.',
                'A model that judges what answers mean. It works only from the terminal and has a cost.',
              )}
            </p>
          </div>
          <button onClick={toggleJudge}>
            {suite.judge ? t('Togli giudice', 'Remove judge') : t('Aggiungi giudice', 'Add judge')}
          </button>
        </div>
        {suite.judge && (
          <div className="grid three">
            <Pick
              label={t('Fornitore', 'Provider')}
              value={suite.judge.provider}
              options={providers()
                .slice(1)
                .map(({ value, label }) => ({ value, label }))}
              onChange={(provider) => onUpdate({ judge: { ...suite.judge!, provider } })}
            />
            <label className="field">
              {t('Modello', 'Model')}
              <input
                value={suite.judge.model || ''}
                onChange={(e) => onUpdate({ judge: { ...suite.judge!, model: e.target.value } })}
              />
            </label>
            <label className="field">
              {t('Nome della chiave API', 'API key name')}
              <input
                value={suite.judge.key_env || ''}
                onChange={(e) => onUpdate({ judge: { ...suite.judge!, key_env: e.target.value } })}
              />
            </label>
          </div>
        )}
      </section>
    </>
  );
}
