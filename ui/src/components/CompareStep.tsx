import { ReactNode } from 'react';
import { number, t } from '../i18n';
import { Report, VariantDiff } from '../types';
import { Change, changedCases, percent, plural, Run, splitLabel } from '../results';
import { Cards, Empty, FileButton, Owl } from '../ui';
import { Session } from '../server';

type Props = {
  baseline: Run | null;
  run: Run | null;
  busy: boolean;
  onRun: () => void;
  authToken: string;
  session: Session | 'refused' | null;
  inTerminal: boolean;
  runControls: ReactNode;
  onToken: (token: string) => void;
  onBaseline: (file: File) => void;
  onClear: () => void;
};

function verdictFor(report: Report, diffs: VariantDiff[]): { ok: boolean; title: string; detail: string } {
  const worse = diffs.filter((d) => d.regressions?.length);
  const better = diffs.filter((d) => d.improvements?.length);
  const blocked = report.stats.filter((s) => s.reasons?.includes('regressione rispetto alla baseline'));
  const count = (list: VariantDiff[], kind: 'regressions' | 'improvements') =>
    list.reduce((n, d) => n + (d[kind]?.length || 0), 0);

  if (worse.length > 0) {
    const n = count(worse, 'regressions');
    return {
      ok: false,
      title:
        worse.length === 1
          ? t(
              `${worse[0].variant} è peggiorata in ${plural(n, 'caso', 'casi')}`,
              `${worse[0].variant} got worse in ${plural(n, 'case', 'cases')}`,
            )
          : t(`${worse.length} varianti sono peggiorate`, `${worse.length} variants got worse`),
      detail:
        blocked.length > 0
          ? t(
              'Il calo supera quello massimo scelto nei requisiti, quindi il rilascio è bloccato.',
              'The drop is larger than the requirements allow, so the release is blocked.',
            )
          : t(
              'Il calo resta entro quello massimo scelto nei requisiti. Guarda comunque i casi qui sotto.',
              'The drop is within what the requirements allow. Still, look at the cases below.',
            ),
    };
  }
  if (better.length > 0) {
    const n = count(better, 'improvements');
    return {
      ok: true,
      title:
        better.length === 1
          ? t(
              `${better[0].variant} è migliorata in ${plural(n, 'caso', 'casi')}`,
              `${better[0].variant} improved in ${plural(n, 'case', 'cases')}`,
            )
          : t(`${better.length} varianti sono migliorate`, `${better.length} variants improved`),
      detail: t(
        'Nessun caso è peggiorato rispetto al report approvato.',
        'No case got worse than the approved report.',
      ),
    };
  }
  return {
    ok: true,
    title: t('Non è cambiato niente', 'Nothing has changed'),
    detail: t(
      'Ogni caso ha lo stesso esito del report approvato.',
      'Every case has the same result as the approved report.',
    ),
  };
}

function ChangeCard({ item, worse }: { item: Change; worse: boolean }) {
  return (
    <article className="panel mistake">
      <div className="row">
        <h3>{item.question}</h3>
        <p className={worse ? 'critical' : 'pass'}>
          {item.critical && t('Critico: ', 'Critical: ')}
          {worse
            ? t('prima giusto, adesso sbagliato', 'right before, wrong now')
            : t('prima sbagliato, adesso giusto', 'wrong before, right now')}
        </p>
      </div>
      {item.findings.length === 0 && (
        <p className="muted">
          {t('Variante', 'Variant')} <strong>{item.variant}</strong>.{' '}
          {t('Il report non contiene la risposta.', 'The report does not contain the answer.')}
        </p>
      )}
      {item.findings.map((f, i) => (
        <div className="finding" key={i}>
          <p>
            <span className="muted">{t('Variante', 'Variant')}</span> <strong>{item.variant}</strong>,{' '}
            <span className="muted">{t('controllo', 'check')}</span> <strong>{f.label}</strong>
          </p>
          {f.reason && <p>{f.reason}</p>}
          <dl className="pair">
            {f.expected !== undefined && (
              <div className="good">
                <dt>{t('Atteso', 'Expected')}</dt>
                <dd>{f.expected}</dd>
              </div>
            )}
            {f.before !== undefined && (
              <div>
                <dt>{t('Prima', 'Before')}</dt>
                <dd>{f.before}</dd>
              </div>
            )}
            {f.after !== undefined && (
              <div className={worse ? 'bad' : 'good'}>
                <dt>{t('Adesso', 'Now')}</dt>
                <dd>{f.after}</dd>
              </div>
            )}
          </dl>
        </div>
      ))}
    </article>
  );
}

function Result({ run, baseline, busy, onRun, onClear, inTerminal }: Props & { run: Run }) {
  const diffs = run.report.diff || [];
  const verdict = verdictFor(run.report, diffs);
  const changes = (kind: 'worse' | 'better') => diffs.flatMap((d) => changedCases(kind, d, run, baseline));
  const worse = changes('worse');
  const better = changes('better');
  const old = (variant: string) => baseline?.report.stats.find((s) => s.variant === variant)?.accuracy;

  return (
    <>
      <div className="top">
        <p className="lead">
          <strong>{run.report.suite}</strong>, {splitLabel(run.report.split)},{' '}
          {t('a confronto con il report approvato', 'compared with the approved report')}
        </p>
        <div className="actions">
          {baseline && <button onClick={onClear}>{t('Cambia report approvato', 'Change approved report')}</button>}
          {!inTerminal && (
            <button className="primary" disabled={busy} onClick={onRun}>
              {t('Ripeti il test', 'Run again')}
            </button>
          )}
        </div>
      </div>
      <section className={verdict.ok ? 'verdict' : 'verdict blocked'}>
        <Owl />
        <div>
          <h1>{verdict.title}</h1>
          <p>
            {verdict.detail} <a href="#report">{t('Apri il report completo', 'Open the full report')}</a>
          </p>
        </div>
      </section>
      <section>
        <div className="head">
          <h2>{t('Prima e adesso', 'Before and now')}</h2>
        </div>
        <div className="tablewrap">
          <table>
            <thead>
              <tr>
                <th scope="col">{t('Variante', 'Variant')}</th>
                <th scope="col">{t('Report approvato', 'Approved report')}</th>
                <th scope="col">{t('Adesso', 'Now')}</th>
                <th scope="col">{t('Differenza', 'Difference')}</th>
                <th scope="col">{t('Peggiorati', 'Worse')}</th>
                <th scope="col">{t('Migliorati', 'Better')}</th>
              </tr>
            </thead>
            <tbody>
              {diffs.map((d) => {
                const now = run.report.stats.find((s) => s.variant === d.variant)?.accuracy;
                const before = old(d.variant);
                const delta = now === undefined || before === undefined ? null : Number((now - before).toFixed(1));
                return (
                  <tr key={d.variant}>
                    <th scope="row" data-label={t('Variante', 'Variant')}>
                      {d.variant}
                    </th>
                    <td data-label={t('Report approvato', 'Approved report')}>
                      {before === undefined ? t('Non disponibile', 'Not available') : percent(before)}
                    </td>
                    <td data-label={t('Adesso', 'Now')}>
                      <strong>{now === undefined ? t('Non disponibile', 'Not available') : percent(now)}</strong>
                    </td>
                    <td data-label={t('Differenza', 'Difference')}>
                      {delta === null ? (
                        t('Non disponibile', 'Not available')
                      ) : delta === 0 ? (
                        t('Uguale', 'Same')
                      ) : (
                        <strong className={delta < 0 ? 'fail' : 'pass'}>
                          {delta < 0 ? '−' : '+'}
                          {number(Math.abs(delta))} {t('punti', 'points')}
                        </strong>
                      )}
                    </td>
                    <td data-label={t('Peggiorati', 'Worse')}>
                      {t(
                        plural(d.regressions?.length || 0, 'caso', 'casi'),
                        plural(d.regressions?.length || 0, 'case', 'cases'),
                      )}
                    </td>
                    <td data-label={t('Migliorati', 'Better')}>
                      {t(
                        plural(d.improvements?.length || 0, 'caso', 'casi'),
                        plural(d.improvements?.length || 0, 'case', 'cases'),
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </section>
      {worse.length > 0 && (
        <section>
          <div className="head">
            <h2>{t('Peggiorati', 'Worse')}</h2>
          </div>
          <Cards items={worse}>{(c) => <ChangeCard key={`${c.variant}/${c.id}`} item={c} worse />}</Cards>
        </section>
      )}
      {better.length > 0 && (
        <section>
          <div className="head">
            <h2>{t('Migliorati', 'Better')}</h2>
          </div>
          <Cards items={better}>{(c) => <ChangeCard key={`${c.variant}/${c.id}`} item={c} worse={false} />}</Cards>
        </section>
      )}
    </>
  );
}

/** What the token in use can do, in words. */
export function accessLine(session: Session | 'refused' | null): string {
  if (session === 'refused') return t('Il server non riconosce questo token.', 'The server does not know this token.');
  if (!session?.role) return '';
  return {
    viewer: t(
      'Il tuo ruolo è viewer: puoi leggere, ma non eseguire i test.',
      'Your role is viewer: you can read, but not run tests.',
    ),
    runner: t('Il tuo ruolo è runner: puoi eseguire i test.', 'Your role is runner: you can run tests.'),
    admin: t('Il tuo ruolo è admin: puoi fare tutto.', 'Your role is admin: you can do everything.'),
  }[session.role];
}

export function CompareStep(props: Props) {
  const { baseline, run, authToken, session, inTerminal, runControls, onToken, onBaseline, onClear } = props;
  const protectedServer = session === 'refused' || session?.access === 'token';
  const compared = run !== null && Boolean(run.report.diff?.length) && run.report !== baseline?.report;
  if (compared) return <Result {...props} run={run} />;

  return (
    <>
      <div className="top">
        <div>
          <h1>{t('Confronto', 'Compare')}</h1>
          <p className="lead">
            {t(
              'Scopri quali casi sono migliorati o peggiorati rispetto a un report che hai già approvato.',
              'See which cases got better or worse than a report you already approved.',
            )}
          </p>
        </div>
      </div>
      {baseline ? (
        <>
          <section className="panel">
            <div className="head">
              <h2>{t('Report approvato', 'Approved report')}</h2>
              <button onClick={onClear}>{t('Togli', 'Remove')}</button>
            </div>
            <div>
              <p>
                <strong>{baseline.report.suite}</strong>, {splitLabel(baseline.report.split)}
                <br />
                <span className="muted">
                  {baseline.report.stats.map((s) => `${s.variant} ${percent(s.accuracy)}`).join(', ')}
                </span>
              </p>
            </div>
          </section>
          <section className="panel">
            <h2>{t('Test da confrontare', 'Test to compare')}</h2>
            {inTerminal ? (
              <p className="muted">
                {t('Questo test parte dal terminale. Aggiungi', 'This test starts from the terminal. Add')}{' '}
                <code>--baseline approved.json</code> {t('al comando che trovi in', 'to the command you find in')}{' '}
                <a href="#panoramica">{t('Panoramica', 'Overview')}</a>
                {t(', poi apri il risultato in', ', then open the result in')} <a href="#report">Report</a>.
              </p>
            ) : (
              runControls
            )}
          </section>
        </>
      ) : (
        <Empty
          title={t('Prima approva un report', 'Approve a report first')}
          actions={
            <>
              <a className="button primary" href="#report">
                {t('Vai al report', 'Go to the report')}
              </a>
              <FileButton label={t('Apri report approvato', 'Open approved report')} onFile={onBaseline} />
            </>
          }
        >
          {t(
            "Il report approvato è il tuo punto di partenza: i nuovi test vengono confrontati con quello. Puoi approvare l'ultimo risultato o aprirne uno salvato.",
            'The approved report is your starting point: new tests are compared with it. You can approve the latest result or open a saved one.',
          )}
        </Empty>
      )}
      <details className="panel more" open={authToken !== '' || protectedServer}>
        <summary>
          {protectedServer
            ? t('Questo server chiede un token di accesso', 'This server asks for an access token')
            : t('Il server chiede un token di accesso?', 'Does the server ask for an access token?')}
        </summary>
        <label className="field narrow">
          Token
          <input type="password" autoComplete="off" value={authToken} onChange={(e) => onToken(e.target.value)} />
          <small>
            {t('Resta in memoria solo finché la pagina è aperta.', 'It is kept only while this page is open.')}
          </small>
          <small role="status" className={session === 'refused' ? 'fail' : undefined}>
            {accessLine(session)}
          </small>
        </label>
      </details>
    </>
  );
}
