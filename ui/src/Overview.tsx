import { ReactNode, useState } from 'react';
import { number, t } from './i18n';
import { buildRunCommand, EvalCase, needsTerminal, Report, Suite } from './types';
import { casesIn, caseQuestion, describeVerdict, plural, splitLabel } from './results';
import { BLOCK, FileButton, Icon, Message, MoreRows, Owl } from './ui';
import { Command, SuiteCommand } from './components/Command';

type Props = {
  suite: Suite;
  split: string;
  report: Report | null;
  isExample: boolean;
  runControls: ReactNode;
  nextSteps: ReactNode;
  onOpen: (file: File) => void;
  onUpdate: (patch: Partial<Suite>) => void;
  onSave: () => void;
  onReport: (file: File) => void;
};

/** Enough to recognise the test. The full list is one click away. */
const SHORT_LIST = 8;
const MCP_GUIDE = 'https://github.com/emanueledenaro/EvalCircuit/blob/main/docs/mcp.md';

function requirements(suite: Suite, split: string): [string, string][] {
  const critical = casesIn(suite, split).filter((c) => c.critical).length;
  const list: [string, string][] = [
    [
      t(`Almeno ${suite.accuracy_floor}%`, `At least ${suite.accuracy_floor}%`),
      t('di risposte corrette', 'right answers'),
    ],
  ];
  if (critical > 0) {
    list.push([
      t('Nessun errore', 'No mistakes'),
      critical === 1
        ? t('sul caso critico', 'on the critical case')
        : t(`sui ${critical} casi critici`, `on the ${critical} critical cases`),
    ]);
  }
  if (suite.max_p95_ms) {
    list.push([
      t(`Entro ${number(suite.max_p95_ms)}\u00a0ms`, `Within ${number(suite.max_p95_ms)}\u00a0ms`),
      t('per il 95% delle risposte', 'for 95% of answers'),
    ]);
  }
  if (suite.max_cost_per_correct_usd != null) {
    const cost = number(suite.max_cost_per_correct_usd, { maximumSignificantDigits: 6 });
    list.push([t(`Al massimo ${cost} $`, `At most $${cost}`), t('per risposta corretta', 'per right answer')]);
  }
  list.push([
    suite.max_regression_pp > 0
      ? t(`Calo fino a ${suite.max_regression_pp} punti`, `Drop up to ${suite.max_regression_pp} points`)
      : t('Nessun calo', 'No drop'),
    t('rispetto al report approvato', 'from the approved report'),
  ]);
  return list;
}

function CaseTable({ cases, excluded }: { cases: EvalCase[]; excluded?: boolean }) {
  const [limit, setLimit] = useState(SHORT_LIST);
  const shown = cases.slice(0, limit);
  return (
    <div className={excluded ? 'rows excluded' : 'rows'}>
      {shown.map((c, i) => (
        <div className="caserow" key={`${c.id}-${i}`}>
          <span className="id" title={c.id}>
            {c.id}
          </span>
          <span className="question">{caseQuestion(c)}</span>
          <span className="split">{splitLabel(c.split)}</span>
          <span className={c.critical ? 'critical-tag' : 'split'}>
            {c.critical ? t('Critico', 'Critical') : t('Normale', 'Normal')}
          </span>
        </div>
      ))}
      <MoreRows hidden={cases.length - limit} onMore={() => setLimit(limit + BLOCK)} />
      {limit > SHORT_LIST && cases.length > SHORT_LIST && cases.length <= limit && (
        <button className="more-rows" onClick={() => setLimit(SHORT_LIST)}>
          {t('Mostra meno', 'Show fewer')}
        </button>
      )}
    </div>
  );
}

function TerminalSteps({ suite, split, onSave, onReport }: Pick<Props, 'suite' | 'split' | 'onSave' | 'onReport'>) {
  const live = suite.variants.filter((v) => v.provider !== 'replay').map((v) => v.id);
  const priced = [
    ...suite.variants.filter((v) => v.provider !== 'replay'),
    ...(suite.judge ? [suite.judge] : []),
  ].every((v) => v.input_usd_per_million != null && v.output_usd_per_million != null);
  const command = buildRunCommand(suite, split);
  return (
    <section className="panel steps">
      <div className="intro">
        <h2>{t('Questo test parte dal terminale', 'This test starts from the terminal')}</h2>
        <p className="muted">
          {live.length > 0
            ? t(`Risposte dal vivo: ${live.join(', ')}.`, `Live answers: ${live.join(', ')}.`)
            : t('Usa un giudice AI.', 'It uses an AI judge.')}{' '}
          {t(
            'Il pannello non spende soldi e non legge le tue chiavi.',
            'This panel never spends money or reads your keys.',
          )}
        </p>
      </div>
      <ol>
        <li>
          <div>
            <strong>{t('Salva il file', 'Save the file')}</strong>
            <p className="muted">
              {t(
                'Si chiama suite.json. Apri il terminale nella stessa cartella.',
                'It is called suite.json. Open the terminal in the same folder.',
              )}
            </p>
          </div>
          <button onClick={onSave}>
            <Icon name="down" />
            {t('Salva file', 'Save file')}
          </button>
        </li>
        <li>
          <div>
            <strong>{t('Lancia il comando', 'Run the command')}</strong>
            <p className="muted">
              {command.includes('--bind-key') &&
                t(
                  'Le chiavi vanno nelle variabili indicate dopo il segno uguale. ',
                  'Keys go in the variables named after the equals sign. ',
                )}
              {command.includes('<ENV_VAR>') &&
                t('Sostituisci le parti tra parentesi angolari. ', 'Replace the parts in angle brackets. ')}
              {priced
                ? t(
                    'Il limite di spesa è 1 dollaro: puoi cambiarlo.',
                    'The spending limit is 1 dollar: you can change it.',
                  )
                : t(
                    'Il limite di spesa di 1 dollaro non è garantito finché non scrivi i prezzi del modello in Varianti e controlli.',
                    'The 1 dollar spending limit is not guaranteed until you enter the model prices in Variants and checks.',
                  )}
            </p>
          </div>
          <SuiteCommand suite={suite} text={command} primary />
        </li>
        <li>
          <div>
            <strong>{t('Apri il risultato', 'Open the result')}</strong>
            <p className="muted">
              {t(
                "Il comando crea report.json: aprilo qui per leggere l'esito.",
                'The command creates report.json: open it here to read the outcome.',
              )}
            </p>
          </div>
          <FileButton label={t('Apri report', 'Open report')} onFile={onReport} />
        </li>
      </ol>
    </section>
  );
}

export function Overview(props: Props) {
  const { suite, split, report, isExample, runControls, onOpen, onUpdate } = props;
  const [editing, setEditing] = useState(false);
  const included = casesIn(suite, split);
  const used = new Set(included);
  const excluded = suite.cases.filter((c) => !used.has(c));
  const verdict = report && describeVerdict(report);
  const blocked = report ? report.stats.filter((s) => !s.passed).map((s) => s.variant) : [];
  const tested = report ? new Set(report.trials.map((x) => x.case)).size : 0;

  return (
    <>
      {editing ? (
        <form
          className="panel"
          onSubmit={(e) => {
            e.preventDefault();
            const form = new FormData(e.currentTarget);
            onUpdate({ name: String(form.get('name')).trim(), objective: String(form.get('objective')).trim() });
            setEditing(false);
          }}
        >
          <div className="grid">
            <label className="field">
              {t('Nome del test', 'Test name')}
              <input name="name" defaultValue={suite.name} required autoFocus />
            </label>
            <label className="field">
              {t('Obiettivo', 'Goal')}
              <input name="objective" defaultValue={suite.objective} required />
            </label>
          </div>
          <div className="actions">
            <button className="primary">{t('Salva nome e obiettivo', 'Save name and goal')}</button>
            <button type="button" onClick={() => setEditing(false)}>
              {t('Annulla', 'Cancel')}
            </button>
          </div>
        </form>
      ) : (
        <div className="top">
          <div>
            <h1>
              {suite.name}
              <button
                className="plain"
                aria-label={t('Modifica nome e obiettivo', 'Edit name and goal')}
                title={t('Modifica', 'Edit')}
                onClick={() => setEditing(true)}
              >
                <Icon name="pencil" />
              </button>
            </h1>
            <p className="lead">{suite.objective}</p>
          </div>
          {runControls}
        </div>
      )}

      {props.nextSteps}

      {isExample && !report && !needsTerminal(suite) && (
        <Message kind="info" action={<FileButton label={t('Apri file', 'Open file')} onFile={onOpen} />}>
          <p>
            <strong>{t('Questo è un esempio.', 'This is an example.')}</strong>{' '}
            {t('Premi Esegui test oppure apri il tuo file.', 'Press Run test, or open your own file.')}
          </p>
        </Message>
      )}

      {needsTerminal(suite) && <TerminalSteps {...props} />}

      {verdict && (
        <section className={verdict.ready ? 'verdict small' : 'verdict small blocked'}>
          <Owl />
          <div>
            <h2>{verdict.title}</h2>
            <p>
              {t(
                `Ultimo test: ${plural(tested, 'caso', 'casi')}, ${splitLabel(report!.split)}.`,
                `Last test: ${plural(tested, 'case', 'cases')}, ${splitLabel(report!.split)}.`,
              )}
              {verdict.ready &&
                blocked.length > 0 &&
                ` ${t(`${blocked.length === 1 ? 'Bloccata' : 'Bloccate'}: ${blocked.join(', ')}.`, `Blocked: ${blocked.join(', ')}.`)}`}
            </p>
          </div>
          <a className="button" href="#report">
            {t('Apri il report', 'Open the report')}
          </a>
        </section>
      )}

      <section>
        <div className="head">
          <h2>{t('Per il rilascio serve', 'Needed for release')}</h2>
          <a href="#requisiti">{t('Modifica requisiti', 'Edit requirements')}</a>
        </div>
        <ul className="needs">
          {requirements(suite, split).map(([what, why]) => (
            <li key={why}>
              <strong>{what}</strong>
              {why}
            </li>
          ))}
        </ul>
      </section>

      <section>
        <div className="head">
          <h2>
            {t(
              plural(suite.cases.length, 'caso di test', 'casi di test'),
              plural(suite.cases.length, 'test case', 'test cases'),
            )}
          </h2>
          <a href="#casi">{t('Modifica casi', 'Edit cases')}</a>
        </div>
        {included.length > 0 ? (
          <>
            <p className="muted" role="status">
              {split === 'live'
                ? t(
                    `Il prossimo test usa ${plural(included.length, 'caso', 'casi')} dal vivo.`,
                    `The next test uses ${plural(included.length, 'live case', 'live cases')}.`,
                  )
                : t(
                    `Il prossimo test usa ${included.length === 1 ? '1 caso' : `i ${included.length} casi`} di ${splitLabel(split)}.`,
                    `The next test uses the ${splitLabel(split)} group: ${plural(included.length, 'case', 'cases')}.`,
                  )}
            </p>
            <CaseTable cases={included} />
          </>
        ) : (
          <p className="muted">
            {suite.cases.length === 0
              ? t(
                  'Non hai ancora casi di test. Aggiungi il primo in Casi di test.',
                  'You have no test cases yet. Add the first one in Test cases.',
                )
              : t(`Nessun caso nel gruppo ${splitLabel(split)}.`, `No cases in ${splitLabel(split)}.`)}
          </p>
        )}
        {excluded.length > 0 && (
          <>
            <h3 className="muted">{t('Esclusi da questo test', 'Left out of this test')}</h3>
            <CaseTable cases={excluded} excluded />
          </>
        )}
      </section>

      <details className="panel more">
        <summary>
          {t('Usa EvalCircuit da Claude, Codex o Cursor', 'Use EvalCircuit from Claude, Codex or Cursor')}
        </summary>
        <p className="muted">
          {t(
            'Con MCP il tuo assistente può creare un test, controllare i casi e spiegarti gli errori. Lavora solo su risposte registrate: non spende soldi e non legge le tue chiavi. Per Claude Code lancia questo comando, con il percorso vero del programma.',
            'With MCP your assistant can write a test, check the cases and explain the mistakes. It only works on recorded answers: it never spends money or reads your keys. For Claude Code run this command, with the real path of the program.',
          )}
        </p>
        <Command
          text={`claude mcp add evalcircuit -- ${t('/percorso/completo/evalcircuit', '/full/path/to/evalcircuit')} mcp`}
        />
        <p>
          <a href={MCP_GUIDE} target="_blank" rel="noreferrer">
            {t(
              'Passi per le altre app ed elenco degli strumenti (in inglese)',
              'Steps for other apps and the list of tools',
            )}
          </a>
        </p>
      </details>
    </>
  );
}
