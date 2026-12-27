import { ReactNode, useEffect, useMemo, useState } from 'react';
import { number, t } from '../i18n';
import { addressParam, setAddressParam } from '../browser';
import { detectDatasetWarnings, EvalCase, Suite } from '../types';
import { asText, caseQuestion, casesNeeded, plural, splitLabel } from '../results';
import { BLOCK, EditorFoot, Empty, FileButton, Icon, Message, MoreRows, NameField, Option, Pick } from '../ui';
import { JSONDraftEditor } from './JSONDraftEditor';

type Props = {
  suite: Suite;
  onChange: (cases: EvalCase[]) => void;
  onRemoved: (what: string, undo: () => void) => void;
  /** Something changed on many cases at once. */
  onChanged: (text: string, undo: () => void) => void;
  onAdded: () => void;
  onOpen: (file: File) => void;
};

/** Below this number the whole list fits on a screen, and ways to search it are only noise. */
const SEARCH_FROM = 6;
const GROUPS = ['holdout', 'dev', 'live'];

const groupOptions = (): Option[] => [
  { value: 'holdout', label: splitLabel('holdout'), hint: t('Decide il rilascio', 'Decides the release') },
  { value: 'dev', label: splitLabel('dev'), hint: t('Per fare prove', 'For trying things out') },
  { value: 'live', label: splitLabel('live'), hint: t('Controlli in produzione', 'Checks in production') },
];

/** The words in the file are for programs. These say what they mean. */
function categoryHint(category: string): string {
  const known: Record<string, string> = {
    ordinary: t('Domanda comune, di tutti i giorni.', 'A common, everyday question.'),
    edge: t('Caso limite: raro o al confine delle regole.', 'Edge case: rare, or at the border of the rules.'),
  };
  return (
    known[category.trim().toLowerCase()] ||
    t('Un nome tuo, per ritrovare casi simili.', 'A name of yours, to find similar cases.')
  );
}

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

function Row({ c }: { c: EvalCase }) {
  return (
    <>
      <span className="id" title={c.id}>
        {c.id}
      </span>
      <span className="question">{caseQuestion(c)}</span>
      <span className="split">{splitLabel(c.split)}</span>
      <span className={c.critical ? 'critical-tag' : 'split'}>
        {c.critical ? t('Critico', 'Critical') : t('Normale', 'Normal')}
      </span>
    </>
  );
}

function Filters(props: {
  cases: EvalCase[];
  search: string;
  group: string;
  onlyCritical: boolean;
  onSearch: (text: string) => void;
  onGroup: (group: string) => void;
  onCritical: (only: boolean) => void;
  /** How many cases are left. */
  children: ReactNode;
}) {
  const count = (group: string) => props.cases.filter((c) => c.split === group).length;
  return (
    <div className="filters">
      <label className="field search">
        {t('Cerca un caso', 'Find a case')}
        <input
          type="search"
          value={props.search}
          placeholder={t('Nome, domanda o categoria', 'Name, question or category')}
          onChange={(e) => props.onSearch(e.target.value)}
        />
      </label>
      <div className="field" role="group" aria-label={t('Mostra il gruppo', 'Show the group')}>
        <span>{t('Gruppo', 'Group')}</span>
        <div className="segments">
          {['', ...GROUPS]
            .filter((g) => g !== 'live' || g === props.group || count(g) > 0)
            .map((g) => (
              <button key={g} aria-pressed={props.group === g} onClick={() => props.onGroup(g)}>
                {g ? splitLabel(g) : t('Tutti', 'All')} <span>{g ? count(g) : props.cases.length}</span>
              </button>
            ))}
        </div>
      </div>
      <label className="check">
        <input type="checkbox" checked={props.onlyCritical} onChange={(e) => props.onCritical(e.target.checked)} />
        <span>{t('Solo critici', 'Only critical')}</span>
      </label>
      <p role="status" className="muted">
        {props.children}
      </p>
    </div>
  );
}

/** Changes that apply to all the chosen cases. It stays in view while the list scrolls. */
function Together(props: {
  chosen: Set<number>;
  found: number[];
  onChosen: (next: Set<number> | null) => void;
  onGroup: (split: string) => void;
  onCritical: (critical: boolean) => void;
  onRemove: () => void;
}) {
  const { chosen, found, onChosen } = props;
  const none = chosen.size === 0;
  const all = found.length > 0 && found.every((i) => chosen.has(i));
  const inView = new Set(found);
  const elsewhere = [...chosen].filter((i) => !inView.has(i)).length;
  return (
    <section className="panel together" aria-label={t('Modifica più casi insieme', 'Change several cases')}>
      <p role="status">
        <strong>
          {t(plural(chosen.size, 'caso scelto', 'casi scelti'), plural(chosen.size, 'case', 'cases') + ' chosen')}
        </strong>
        {elsewhere > 0 && t(`, di cui ${elsewhere} fuori dai filtri`, `, ${elsewhere} of them outside the filters`)}
      </p>
      <button
        className="quiet"
        onClick={() => onChosen(new Set(all ? [] : [...chosen, ...found]))}
        disabled={found.length === 0}
      >
        {all
          ? t('Togli la selezione', 'Clear the selection')
          : t(`Scegli tutti i ${number(found.length)}`, `Choose all ${number(found.length)}`)}
      </button>
      <div className="actions">
        {GROUPS.slice(0, 2).map((g) => (
          <button key={g} disabled={none} onClick={() => props.onGroup(g)}>
            {t(`Sposta in ${splitLabel(g)}`, `Move to ${splitLabel(g)}`)}
          </button>
        ))}
        <button disabled={none} onClick={() => props.onCritical(true)}>
          {t('Segna critici', 'Mark critical')}
        </button>
        <button disabled={none} onClick={() => props.onCritical(false)}>
          {t('Segna normali', 'Mark normal')}
        </button>
        <button className="danger" disabled={none} onClick={props.onRemove}>
          <Icon name="trash" />
          {t('Rimuovi', 'Remove')}
        </button>
        <button className="primary" onClick={() => onChosen(null)}>
          {t('Fine', 'Done')}
        </button>
      </div>
    </section>
  );
}

export function DatasetStep({ suite, onChange, onRemoved, onChanged, onAdded, onOpen }: Props) {
  const [asJSON, setAsJSON] = useState(false);
  // The address can ask for one case, or for the cases that match some words.
  const [open, setOpen] = useState<number | null>(() => {
    const wanted = addressParam('caso');
    const at = suite.cases.findIndex((c) => c.id === wanted);
    return at < 0 ? null : at;
  });
  const [search, setSearch] = useState(() => (open === null ? addressParam('cerca') : ''));
  const [group, setGroup] = useState(() => {
    const wanted = open === null ? addressParam('filtro') : '';
    return GROUPS.includes(wanted) ? wanted : '';
  });
  const [onlyCritical, setOnlyCritical] = useState(() => open === null && addressParam('critici') === '1');
  const [limit, setLimit] = useState(BLOCK);
  // Positions of the cases chosen for a change together. Null when the list is used as usual.
  const [chosen, setChosen] = useState<Set<number> | null>(null);
  useEffect(() => {
    if (open !== null) document.querySelector('main .line[open]')?.scrollIntoView({ block: 'center' });
  }, []);
  const openID = open === null ? '' : suite.cases[open]?.id || '';
  useEffect(() => {
    setAddressParam('caso', openID);
    setAddressParam('cerca', search.trim());
    setAddressParam('filtro', group);
    setAddressParam('critici', onlyCritical ? '1' : '');
  }, [openID, search, group, onlyCritical]);
  const needed = casesNeeded(suite.accuracy_floor) ?? undefined;
  const warnings = useMemo(
    () => detectDatasetWarnings(suite.cases, suite.repeats, suite.variants, needed),
    [suite.cases, suite.repeats, suite.variants, needed],
  );
  const words = search.trim().toLowerCase();
  const filtered = words !== '' || group !== '' || onlyCritical;
  const found = useMemo(() => {
    const at: number[] = [];
    suite.cases.forEach((c, i) => {
      if (group && c.split !== group) return;
      if (onlyCritical && !c.critical) return;
      const text = () => [c.id, c.category, splitLabel(c.split), caseQuestion(c)].join(' ').toLowerCase();
      if (words === '' || text().includes(words)) at.push(i);
    });
    return at;
  }, [suite.cases, words, group, onlyCritical]);
  const shown = found.slice(0, limit);
  // The open case stays on screen, even when it is far down the list or no longer fits the filters.
  if (open !== null && !shown.includes(open) && suite.cases[open]) {
    shown.push(open);
    shown.sort((a, b) => a - b);
  }

  const look = (change: () => void) => {
    change();
    setOpen(null);
    setLimit(BLOCK);
  };
  const clearFilters = () =>
    look(() => {
      setSearch('');
      setGroup('');
      setOnlyCritical(false);
    });

  const changeChosen = (text: string, change: (c: EvalCase) => EvalCase) => {
    const before = suite.cases;
    onChange(before.map((c, i) => (chosen!.has(i) ? change(c) : c)));
    onChanged(text, () => onChange(before));
  };
  const removeChosen = () => {
    const before = suite.cases;
    const n = chosen!.size;
    onChange(before.filter((_, i) => !chosen!.has(i)));
    setChosen(null);
    onRemoved(t(plural(n, 'caso', 'casi'), plural(n, 'case', 'cases')), () => onChange(before));
  };
  const choose = (i: number) => {
    const next = new Set(chosen);
    if (!next.delete(i)) next.add(i);
    setChosen(next);
  };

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
    clearFilters();
    onAdded();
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
          {!asJSON && !chosen && suite.cases.length > 1 && (
            <button onClick={() => (setOpen(null), setChosen(new Set()))}>
              {t('Seleziona più casi', 'Select several')}
            </button>
          )}
          <button onClick={() => (setChosen(null), setAsJSON((v) => !v))}>
            {asJSON ? t('Torna alla lista', 'Back to the list') : t('Modifica JSON', 'Edit JSON')}
          </button>
          {!asJSON && !chosen && suite.cases.length > 0 && (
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
          {(suite.cases.length >= SEARCH_FROM || filtered) && (
            <Filters
              cases={suite.cases}
              search={search}
              group={group}
              onlyCritical={onlyCritical}
              onSearch={(next) => look(() => setSearch(next))}
              onGroup={(next) => look(() => setGroup(next))}
              onCritical={(next) => look(() => setOnlyCritical(next))}
            >
              {filtered &&
                t(
                  `${number(found.length)} casi su ${number(suite.cases.length)}`,
                  `${number(found.length)} of ${number(suite.cases.length)} cases`,
                )}
            </Filters>
          )}
          {chosen && (
            <Together
              chosen={chosen}
              found={found}
              onChosen={setChosen}
              onGroup={(split) =>
                changeChosen(
                  t(
                    `${plural(chosen.size, 'caso spostato', 'casi spostati')} in ${splitLabel(split)}.`,
                    `${plural(chosen.size, 'case', 'cases')} moved to ${splitLabel(split)}.`,
                  ),
                  (c) => ({ ...c, split }),
                )
              }
              onCritical={(critical) =>
                changeChosen(
                  critical
                    ? t(
                        `${plural(chosen.size, 'caso è ora critico', 'casi sono ora critici')}.`,
                        `${plural(chosen.size, 'case is', 'cases are')} now critical.`,
                      )
                    : t(
                        `${plural(chosen.size, 'caso è ora normale', 'casi sono ora normali')}.`,
                        `${plural(chosen.size, 'case is', 'cases are')} now normal.`,
                      ),
                  (c) => ({ ...c, critical }),
                )
              }
              onRemove={removeChosen}
            />
          )}
          {found.length === 0 && open === null && (
            <section className="panel row">
              <p>{t('Nessun caso corrisponde.', 'No case matches.')}</p>
              <button onClick={clearFilters}>{t('Mostra tutti i casi', 'Show all cases')}</button>
            </section>
          )}
          <div className="list" hidden={shown.length === 0}>
            {shown.map((i) => {
              const c = suite.cases[i];
              return chosen ? (
                <label key={i} className="line caserow choice">
                  <span className="check">
                    <input type="checkbox" checked={chosen.has(i)} onChange={() => choose(i)} />
                  </span>
                  <Row c={c} />
                </label>
              ) : (
                <details key={i} className="line" open={open === i}>
                  <summary
                    onClick={(e) => {
                      e.preventDefault();
                      setOpen(open === i ? null : i);
                    }}
                  >
                    <Row c={c} />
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
                          options={groupOptions()}
                        />
                        <label className="field">
                          {t('Categoria', 'Category')}
                          <input value={c.category} onChange={(e) => updateCase(i, { category: e.target.value })} />
                          <small>{categoryHint(c.category || '')}</small>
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
              );
            })}
            <MoreRows hidden={found.length - limit} onMore={() => setLimit(limit + BLOCK)} />
          </div>
        </>
      )}
    </>
  );
}
