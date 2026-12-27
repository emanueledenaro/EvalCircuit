import { useEffect, useState } from 'react';
import { t } from '../i18n';
import { addressParam, setAddressParam } from '../browser';
import { detectDatasetWarnings, EvalCase, Suite } from '../types';
import { asText, caseQuestion, casesNeeded, splitLabel } from '../results';
import { EditorFoot, Empty, FileButton, Icon, Message, NameField, Pick } from '../ui';
import { JSONDraftEditor } from './JSONDraftEditor';

type Props = {
  suite: Suite;
  onChange: (cases: EvalCase[]) => void;
  onRemoved: (id: string, undo: () => void) => void;
  onOpen: (file: File) => void;
};

/** Below this number the whole list fits on a screen and a search box is only noise. */
const SEARCH_FROM = 10;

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

/** Keeps the text as typed. Parsing on every key would turn "1.0" into "1" mid-word. */
function ValueField(props: {
  label: string;
  hint?: string;
  value: unknown;
  autoFocus?: boolean;
  onChange: (v: unknown) => void;
}) {
  const [text, setText] = useState(() => asText(props.value));
  return (
    <label className="field">
      {props.label}
      <textarea
        rows={3}
        autoFocus={props.autoFocus}
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          props.onChange(parseValueInput(e.target.value));
        }}
      />
      {props.hint && <small>{props.hint}</small>}
    </label>
  );
}

export function DatasetStep({ suite, onChange, onRemoved, onOpen }: Props) {
  const [asJSON, setAsJSON] = useState(false);
  // The address can ask for one case, or for the cases that match some words.
  const [open, setOpen] = useState<number | null>(() => {
    const wanted = addressParam('caso');
    const at = suite.cases.findIndex((c) => c.id === wanted);
    return at < 0 ? null : at;
  });
  const [search, setSearch] = useState(() => (open === null ? addressParam('cerca') : ''));
  useEffect(() => {
    if (open !== null) document.querySelector('main .line[open]')?.scrollIntoView({ block: 'center' });
  }, []);
  const openID = open === null ? '' : suite.cases[open]?.id || '';
  useEffect(() => {
    setAddressParam('caso', openID);
    setAddressParam('cerca', search.trim());
  }, [openID, search]);
  const needed = casesNeeded(suite.accuracy_floor) ?? undefined;
  const warnings = detectDatasetWarnings(suite.cases, suite.repeats, suite.variants, needed);
  const words = search.trim().toLowerCase();
  const matches = (c: EvalCase) =>
    words === '' || [c.id, c.category, splitLabel(c.split), caseQuestion(c)].join(' ').toLowerCase().includes(words);
  const found = suite.cases.filter(matches).length;

  const updateCase = (index: number, patch: Partial<EvalCase>) => {
    onChange(suite.cases.map((c, i) => (i === index ? { ...c, ...patch } : c)));
  };

  const removeCase = (index: number) => {
    const before = suite.cases;
    onChange(before.filter((_, i) => i !== index));
    setOpen(null);
    onRemoved(before[index].id, () => onChange(before));
  };

  const addCase = () => {
    let n = suite.cases.length + 1;
    const prefix = t('caso', 'case');
    while (suite.cases.some((c) => c.id === `${prefix}-${n}`)) n++;
    setSearch('');
    onChange([
      ...suite.cases,
      {
        id: `${prefix}-${n}`,
        split: 'holdout',
        category: 'ordinary',
        critical: false,
        input: '',
        expected: null,
        replay: {},
      },
    ]);
    setOpen(suite.cases.length);
  };

  return (
    <>
      <div className="top">
        <div>
          <h1>{t('Casi di test', 'Test cases')}</h1>
          <p className="lead">
            {t(
              'Domande vere con la risposta giusta. Usa casi diversi per sviluppare e per verificare.',
              'Real questions with the right answer. Use different cases to develop and to verify.',
            )}
          </p>
        </div>
        <div className="actions">
          <button onClick={() => setAsJSON((v) => !v)}>
            {asJSON ? t('Torna alla lista', 'Back to the list') : t('Modifica JSON', 'Edit JSON')}
          </button>
          {!asJSON && suite.cases.length > 0 && (
            <button className="primary" onClick={addCase}>
              <Icon name="plus" />
              {t('Aggiungi caso', 'Add case')}
            </button>
          )}
        </div>
      </div>

      {warnings.length > 0 && suite.cases.length > 0 && (
        <Message kind="warning">
          {warnings.map((w) => (
            <p key={w}>{w}</p>
          ))}
        </Message>
      )}

      {asJSON ? (
        <section className="panel">
          <JSONDraftEditor
            label={t('Tutti i casi', 'All cases')}
            value={suite.cases}
            expectArray
            onCommit={(v) => onChange(v as EvalCase[])}
          />
        </section>
      ) : suite.cases.length === 0 ? (
        <Empty
          title={t('Non hai ancora casi di test', 'You have no test cases yet')}
          actions={
            <>
              <button className="primary" onClick={addCase}>
                <Icon name="plus" />
                {t('Aggiungi il primo caso', 'Add the first case')}
              </button>
              <FileButton label={t('Apri file', 'Open file')} onFile={onOpen} />
            </>
          }
        >
          {t(
            'Un caso è una domanda con la risposta giusta. Comincia da un errore che hai già visto succedere: 5 casi bastano per la prima prova.',
            'A case is a question with the right answer. Start from a mistake you have already seen: 5 cases are enough for a first try.',
          )}
        </Empty>
      ) : (
        <>
          {suite.cases.length >= SEARCH_FROM && (
            <label className="field search">
              {t('Cerca un caso', 'Find a case')}
              <input
                type="search"
                value={search}
                placeholder={t('Nome, domanda, gruppo o categoria', 'Name, question, group or category')}
                onChange={(e) => {
                  setSearch(e.target.value);
                  setOpen(null);
                }}
              />
              <small role="status">
                {words !== '' && t(`${found} casi su ${suite.cases.length}`, `${found} of ${suite.cases.length} cases`)}
              </small>
            </label>
          )}
          <div className="list">
            {suite.cases.map(
              (c, i) =>
                matches(c) && (
                  <details key={i} className="line" open={open === i}>
                    <summary
                      onClick={(e) => {
                        e.preventDefault();
                        setOpen(open === i ? null : i);
                      }}
                    >
                      <span className="id" title={c.id}>
                        {c.id}
                      </span>
                      <span className="question">{caseQuestion(c)}</span>
                      <span className="split">{splitLabel(c.split)}</span>
                      <span className={c.critical ? 'critical-tag' : 'split'}>
                        {c.critical ? t('Critico', 'Critical') : t('Normale', 'Normal')}
                      </span>
                      <Icon name="chevron" />
                    </summary>
                    {open === i && (
                      <div className="editor">
                        <div className="grid">
                          <ValueField
                            label={t('Domanda o dato in ingresso', 'Question or input')}
                            autoFocus={c.input === ''}
                            value={c.input ?? ''}
                            onChange={(input) => updateCase(i, { input })}
                          />
                          <ValueField
                            label={t('Risposta attesa', 'Expected answer')}
                            hint={t(
                              "Testo o JSON. Scrivi null se non c'è una risposta fissa.",
                              'Text or JSON. Write null if there is no fixed answer.',
                            )}
                            value={c.expected}
                            onChange={(expected) => updateCase(i, { expected })}
                          />
                        </div>
                        <div className="grid three">
                          <NameField
                            label={t('Nome del caso', 'Case name')}
                            value={c.id}
                            taken={suite.cases.filter((_, n) => n !== i).map((x) => x.id)}
                            onChange={(id) => updateCase(i, { id })}
                          />
                          <Pick
                            label={t('Gruppo', 'Group')}
                            value={c.split}
                            onChange={(next) => updateCase(i, { split: next })}
                            options={[
                              {
                                value: 'holdout',
                                label: splitLabel('holdout'),
                                hint: t('Decide il rilascio', 'Decides the release'),
                              },
                              {
                                value: 'dev',
                                label: splitLabel('dev'),
                                hint: t('Per fare prove', 'For trying things out'),
                              },
                              {
                                value: 'live',
                                label: splitLabel('live'),
                                hint: t('Controlli in produzione', 'Checks in production'),
                              },
                            ]}
                          />
                          <label className="field">
                            {t('Categoria', 'Category')}
                            <input value={c.category} onChange={(e) => updateCase(i, { category: e.target.value })} />
                          </label>
                        </div>
                        {Boolean(c.messages?.length || c.context?.length || c.expected_tools?.length) && (
                          <dl className="extra">
                            {c.messages?.map((m, n) => (
                              <div key={`m${n}`}>
                                <dt>
                                  {{
                                    user: t('Utente', 'User'),
                                    assistant: t('Assistente', 'Assistant'),
                                    system: t('Istruzioni', 'Instructions'),
                                  }[m.role] || m.role}
                                </dt>
                                <dd>{m.content}</dd>
                              </div>
                            ))}
                            {c.context?.map((text, n) => (
                              <div key={`c${n}`}>
                                <dt>
                                  {t('Documento', 'Document')} {n + 1}
                                </dt>
                                <dd>{text}</dd>
                              </div>
                            ))}
                            {c.expected_tools?.map((tool, n) => (
                              <div key={`t${n}`}>
                                <dt>{t('Azione attesa', 'Expected action')}</dt>
                                <dd>
                                  {tool.name} {tool.arguments ? JSON.stringify(tool.arguments) : ''}
                                </dd>
                              </div>
                            ))}
                          </dl>
                        )}
                        <EditorFoot label={t('Rimuovi caso', 'Remove case')} onRemove={() => removeCase(i)}>
                          <label className="check">
                            <input
                              type="checkbox"
                              checked={Boolean(c.critical)}
                              onChange={(e) => updateCase(i, { critical: e.target.checked })}
                            />
                            <span>
                              {t('Caso critico', 'Critical case')}{' '}
                              <small>
                                {t('Un solo errore qui blocca il rilascio.', 'A single mistake here blocks the release.')}
                              </small>
                            </span>
                          </label>
                        </EditorFoot>
                      </div>
                    )}
                  </details>
                ),
            )}
          </div>
        </>
      )}
    </>
  );
}
