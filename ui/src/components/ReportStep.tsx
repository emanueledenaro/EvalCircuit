import { lang, number, t } from '../i18n';
import { buildHandoffCommand, buildWorkflow, needsTerminal, Report, Suite } from '../types';
import {
  criticalCases,
  describeVerdict,
  FailedCase,
  failedCases,
  isWeak,
  percent,
  plural,
  sampleSize,
  splitLabel,
  whyBlocked,
  reportCSV,
  reportName,
} from '../results';
import { addressParam } from '../browser';
import { Cards, download, Empty, FileButton, FirstWord, Icon, Owl } from '../ui';
import { SuiteCommand } from './Command';

const CI_GUIDE = 'https://github.com/emanueledenaro/EvalCircuit/blob/main/docs/ci.md';

type Props = {
  suite: Suite;
  /** The suite that produced the report. Null when the report was imported. */
  source: Suite | null;
  report: Report | null;
  approved: boolean;
  busy: boolean;
  onRun: () => void;
  onApprove: () => void;
  onUndoApprove: () => void;
  onOpen: (file: File) => void;
  onDownload: () => void;
  onSave: () => void;
  onApproved: () => void;
  /** The person took the command that blocks releases. */
  onCommand: () => void;
};

function Mistake({ item }: { item: FailedCase }) {
  return (
    <article className="panel mistake">
      <div className="row">
        <h3>{item.question}</h3>
        <p className={item.critical ? 'critical' : 'muted'}>
          {item.critical ? t('Critico, ', 'Critical, ') : ''}
          {item.runs === 1
            ? t('sbagliato', 'wrong')
            : t(`sbagliato ${item.failed} volte su ${item.runs}`, `wrong ${item.failed} times out of ${item.runs}`)}
        </p>
      </div>
      {item.findings.map((f, i) => (
        <div className="finding" key={i}>
          <p className="label">{f.label}</p>
          {f.reason && <p>{f.reason}</p>}
          {(f.expected !== undefined || f.received !== undefined) && (
            <dl className="pair">
              {f.expected !== undefined && (
                <div className="good">
                  <dt>{t('Atteso', 'Expected')}</dt>
                  <dd>{f.expected}</dd>
                </div>
              )}
              {f.received !== undefined && (
                <div className="bad">
                  <dt>{t('Ricevuto', 'Received')}</dt>
                  <dd>{f.received}</dd>
                </div>
              )}
            </dl>
          )}
        </div>
      ))}
    </article>
  );
}

function Approval({ approved, onApprove, onUndo }: { approved: boolean; onApprove: () => void; onUndo: () => void }) {
  return (
    <section className={approved ? 'panel approval done' : 'panel approval'} role="status">
      <div>
        <h2>
          {approved
            ? t('Report approvato', 'Report approved')
            : t('Ti convince questo risultato?', 'Are you happy with this result?')}
        </h2>
        <p className="muted">
          {approved
            ? t(
                'È il riferimento per i prossimi test. Scarica il JSON per conservarlo.',
                'Next tests will be compared with it. Download the JSON to keep it.',
              )
            : t(
                'Approvalo e diventa il tuo riferimento: ogni nuovo test ti dirà cosa è migliorato e cosa è peggiorato.',
                'Approve it as your reference: every new test will tell you what got better and what got worse.',
              )}
        </p>
      </div>
      {approved ? (
        <div className="actions">
          <button onClick={onUndo}>{t('Annulla', 'Undo')}</button>
          <a className="button primary" href="#confronto">
            {t('Vai al confronto', 'Go to compare')}
          </a>
        </div>
      ) : (
        <button className="primary" onClick={onApprove}>
          {t('Approva report', 'Approve report')}
        </button>
      )}
    </section>
  );
}

export function ReportStep(props: Props) {
  const {
    suite,
    source,
    report,
    approved,
    busy,
    onRun,
    onApprove,
    onUndoApprove,
    onOpen,
    onDownload,
    onSave,
    onApproved,
    onCommand,
  } = props;
  const inTerminal = needsTerminal(suite);
  const automatic = (
    <details className="panel more noprint" open={addressParam('comando') === 'ci'}>
      <summary>{t('Blocca i rilasci in automatico', 'Block releases automatically')}</summary>
      <p className="muted">
        {t(
          'A ogni pull request GitHub ripete il test. Se una risposta giusta diventa sbagliata, il controllo diventa rosso e un commento dice quale.',
          'GitHub runs the test again on every pull request. If a right answer becomes wrong, the check turns red and a comment says which one.',
        )}
      </p>
      <div className="steps ci">
        <ol>
          <li>
            <div>
              <strong>{t('Metti due file nel progetto', 'Add two files to the project')}</strong>
              <p className="muted">
                {t('Il test, ', 'The test, ')}
                <code>suite.json</code>
                {t(', e il report approvato, ', ', and the approved report, ')}
                <code>approved.json</code>.{!approved && ` ${t('Prima approva un report.', 'Approve a report first.')}`}
              </p>
            </div>
            <div className="actions">
              <button onClick={onSave}>
                <Icon name="down" />
                suite.json
              </button>
              <button disabled={!approved} onClick={onApproved}>
                <Icon name="down" />
                approved.json
              </button>
            </div>
          </li>
          <li>
            <div>
              <strong>{t('Crea il controllo', 'Create the check')}</strong>
              <p className="muted">
                {t('Copia questo testo in ', 'Copy this text into ')}
                <code>.github/workflows/evalcircuit.yml</code>.
              </p>
            </div>
            <SuiteCommand suite={suite} text={buildWorkflow(suite, lang())} label="file" onCopied={onCommand} />
          </li>
          <li>
            <div>
              <strong>{t('Prova con risposte nuove', 'Test new answers')}</strong>
              <p className="muted">
                {inTerminal
                  ? t(
                      'Il test chiama il modello a ogni pull request e spende al massimo 1 dollaro per volta. Salva le chiavi nei secret del progetto.',
                      'The test calls the model on every pull request and spends at most 1 dollar each time. Keep the keys in the secrets of the project.',
                    )
                  : t(
                      'Le risposte registrate non cambiano da sole: aggiorna suite.json a ogni modifica, oppure fai rispondere la tua app durante il controllo.',
                      'Recorded answers do not change by themselves: update suite.json with every change, or let your app answer during the check.',
                    )}{' '}
                <a href={CI_GUIDE} target="_blank" rel="noreferrer">
                  {t('Come si fa (in inglese)', 'How to do it')}
                </a>
              </p>
            </div>
          </li>
        </ol>
      </div>
      <details className="inner">
        <summary>{t('Non usi GitHub?', 'Not on GitHub?')}</summary>
        <p className="muted">
          {t(
            'Questo comando funziona in ogni CI: dà errore quando il rilascio va bloccato. Sostituisci le parti tra parentesi angolari, se ce ne sono.',
            'This command works in any CI: it fails when the release must be blocked. Replace the parts in angle brackets, if there are any.',
          )}
        </p>
        <SuiteCommand suite={suite} text={buildHandoffCommand(suite)} onCopied={onCommand} />
      </details>
    </details>
  );
  if (!report) {
    return (
      <>
        <div className="top">
          <div>
            <h1>Report</h1>
            <p className="lead">
              {t(
                'Qui vedi subito se una variante passa e dove sbaglia.',
                'See at once whether a variant passes and where it fails.',
              )}
            </p>
          </div>
        </div>
        <Empty
          title={t("Non c'è ancora un risultato", 'There is no result yet')}
          actions={
            <>
              {inTerminal ? (
                <a className="button primary" href="#panoramica">
                  {t('Vedi il comando', 'See the command')}
                </a>
              ) : (
                <button className="primary" disabled={busy} onClick={onRun}>
                  {t('Esegui test', 'Run test')}
                </button>
              )}
              <FileButton label={t('Apri report', 'Open report')} onFile={onOpen} />
            </>
          }
        >
          {inTerminal
            ? t(
                'Questo test parte dal terminale. Lancia il comando, poi apri qui il file report.json.',
                'This test starts from the terminal. Run the command, then open the report.json file here.',
              )
            : t(
                'Esegui il test, oppure apri un report creato dal terminale.',
                'Run the test, or open a report created from the terminal.',
              )}
        </Empty>
        {automatic}
      </>
    );
  }

  const verdict = describeVerdict(report);
  const compared = Boolean(report.diff?.length) && !approved;
  const worse = (report.diff || []).reduce((n, d) => n + (d.regressions?.length || 0), 0);
  const better = (report.diff || []).reduce((n, d) => n + (d.improvements?.length || 0), 0);
  const replay = report.provenance?.execution_mode === 'replay';

  return (
    <>
      <div className="top">
        <p className="lead">
          {t('Report di', 'Report for')} <strong>{report.suite}</strong>, {splitLabel(report.split)}
        </p>
        <div className="actions tools">
          <FileButton label={<FirstWord text={t('Apri altro report', 'Open another report')} />} onFile={onOpen} />
          <button onClick={onDownload}>
            <Icon name="down" />
            <FirstWord text={t('Scarica JSON', 'Download JSON')} />
          </button>
          <button onClick={() => window.print()}>
            <FirstWord text={t('Stampa o salva PDF', 'Print or save PDF')} />
          </button>
          {!verdict.ready && source && !inTerminal && (
            <button className="primary" disabled={busy} onClick={onRun}>
              {t('Ripeti il test', 'Run again')}
            </button>
          )}
        </div>
      </div>

      <section className={verdict.ready ? 'verdict' : 'verdict blocked'}>
        <Owl />
        <div>
          <h1>{verdict.title}</h1>
          <p>
            {verdict.detail} {verdict.weak && <a href="#casi">{t('Aggiungi casi', 'Add cases')}</a>}
          </p>
        </div>
      </section>

      {verdict.ready && <Approval approved={approved} onApprove={onApprove} onUndo={onUndoApprove} />}

      {compared && (
        <section className="panel row">
          <p>
            {t(
              `${plural(worse, 'caso peggiorato', 'casi peggiorati')} e ${plural(better, 'migliorato', 'migliorati')} rispetto al report approvato.`,
              `${plural(worse, 'case', 'cases')} got worse and ${better} got better than the approved report.`,
            )}
          </p>
          <a className="button" href="#confronto">
            {t('Vedi il confronto', 'See the comparison')}
          </a>
        </section>
      )}

      <section>
        <div className="head">
          <h2>
            {report.stats.length === 1
              ? t('Il risultato', 'The result')
              : t('Le varianti a confronto', 'Variants side by side')}
          </h2>
          <button
            className="quiet noprint"
            onClick={() => download(`${reportName(report)}.csv`, reportCSV(report), 'text/csv;charset=utf-8')}
          >
            <Icon name="down" />
            {t('Scarica CSV', 'Download CSV')}
          </button>
        </div>
        <div className="tablewrap">
          <table>
            <thead>
              <tr>
                <th scope="col">{t('Variante', 'Variant')}</th>
                <th scope="col">{t('Risposte corrette', 'Right answers')}</th>
                <th scope="col">{t('Casi critici sbagliati', 'Critical cases wrong')}</th>
                <th scope="col">{t('Tempo', 'Time')}</th>
                <th scope="col">{t('Costo', 'Cost')}</th>
                <th scope="col">{t('Esito', 'Outcome')}</th>
              </tr>
            </thead>
            <tbody>
              {report.stats.map((s) => {
                const critical = criticalCases(report, s.variant);
                return (
                  <tr key={s.variant}>
                    <th scope="row" data-label={t('Variante', 'Variant')}>
                      {s.variant}
                    </th>
                    <td data-label={t('Risposte corrette', 'Right answers')}>
                      <div className="score">
                        <span className="bar" aria-hidden="true">
                          <i style={{ width: `${s.accuracy}%` }} />
                          <b style={{ left: `${report.floor}%` }} />
                        </span>
                        <strong>{percent(s.accuracy)}</strong>
                      </div>
                    </td>
                    <td data-label={t('Casi critici sbagliati', 'Critical cases wrong')}>
                      {critical.total === 0
                        ? t('Nessun caso critico', 'No critical cases')
                        : t(`${critical.failed} su ${critical.total}`, `${critical.failed} of ${critical.total}`)}
                    </td>
                    <td className="nowrap" data-label={t('Tempo', 'Time')}>
                      {s.p95_ms > 0 ? `${number(Math.round(s.p95_ms))}\u00a0ms` : t('Non misurato', 'Not measured')}
                    </td>
                    <td className="nowrap" data-label={t('Costo', 'Cost')}>
                      {s.cost_per_correct_usd == null
                        ? t('Non misurato', 'Not measured')
                        : t(
                            `${number(s.cost_per_correct_usd, { maximumSignificantDigits: 3 })} $`,
                            `$${number(s.cost_per_correct_usd, { maximumSignificantDigits: 3 })}`,
                          )}
                    </td>
                    <td data-label={t('Esito', 'Outcome')}>
                      <strong className={s.passed ? 'pass' : 'fail'}>
                        {s.passed ? t('Passa', 'Passes') : t('Bloccata', 'Blocked')}
                      </strong>
                      {isWeak(s, report.floor) && (
                        <small>
                          {t(
                            `con ${plural(sampleSize(s), 'sola prova', 'sole prove')}`,
                            `on only ${plural(sampleSize(s), 'trial', 'trials')}`,
                          )}
                        </small>
                      )}
                      {!s.passed && <small>{whyBlocked(report, s).join(' ')}</small>}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        <div className="notes">
          <p>
            {t(
              `La tacca gialla segna il minimo richiesto, ${percent(report.floor)}. Il tempo è quello entro cui arriva il 95% delle risposte. Il costo è per risposta corretta.`,
              `The yellow mark is the required minimum, ${percent(report.floor)}. Time is how long 95% of answers take at most. Cost is per right answer.`,
            )}
          </p>
          {replay && (
            <p>
              {t(
                'Il test usa risposte registrate, non chiamate dal vivo ai modelli.',
                'This test uses recorded answers, not live model calls.',
              )}
            </p>
          )}
        </div>
      </section>

      {report.stats.map((s) => {
        const items = failedCases(report, s.variant, source);
        if (items.length === 0) return null;
        return (
          <section key={s.variant}>
            <div className="head">
              <h2>{t(`Dove sbaglia ${s.variant}`, `Where ${s.variant} fails`)}</h2>
              <p className="muted">{t(plural(items.length, 'caso', 'casi'), plural(items.length, 'case', 'cases'))}</p>
            </div>
            <Cards items={items}>{(item) => <Mistake key={item.id} item={item} />}</Cards>
          </section>
        );
      })}
      {report.trials.every((t) => t.passed) && (
        <p className="muted">{t('Nessuna risposta sbagliata in questo test.', 'No wrong answers in this test.')}</p>
      )}

      <details className="panel more">
        <summary>{t('Dettagli tecnici', 'Technical details')}</summary>
        <dl className="facts">
          {report.provenance && (
            <div>
              <dt>{t('Versione', 'Version')}</dt>
              <dd>
                EvalCircuit {report.provenance.evalcircuit_version}, {report.provenance.go_version}
              </dd>
            </div>
          )}
          <div>
            <dt>{t('Firma del report', 'Report signature')}</dt>
            <dd>{report.signature ? t('Presente', 'Present') : t('Assente', 'Missing')}</dd>
          </div>
          {report.policy_hash && (
            <div>
              <dt>{t('Impronta dei requisiti', 'Requirements fingerprint')}</dt>
              <dd>
                <code>{report.policy_hash.slice(0, 16)}</code>
              </dd>
            </div>
          )}
          {report.budget_limit_usd != null && (
            <div>
              <dt>{t('Limite di spesa', 'Spending limit')}</dt>
              <dd>
                {report.budget_limit_usd} $,{' '}
                {report.budget_guaranteed ? t('garantito', 'guaranteed') : t('non garantito', 'not guaranteed')}
                {report.budget_guarantee_note ? ` (${report.budget_guarantee_note})` : ''}
              </dd>
            </div>
          )}
          {(report.diff || [])
            .filter((d) => d.mcnemar_p_value != null)
            .map((d) => (
              <div key={d.variant}>
                <dt>
                  {t('Test di McNemar', 'McNemar test')}, {d.variant}
                </dt>
                <dd>p = {d.mcnemar_p_value!.toFixed(4)}</dd>
              </div>
            ))}
        </dl>
      </details>

      {automatic}
    </>
  );
}
