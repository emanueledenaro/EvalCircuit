import { Report, Suite, buildHandoffCommand } from '../types';

type Props = {
  suite: Suite;
  report: Report | null;
  onDownloadReport: () => void;
  onExportSuite: () => void;
};

export function ReportStep({ suite, report, onDownloadReport, onExportSuite }: Props) {
  const failures = report ? report.trials.filter((t) => !t.passed) : [];
  const handoffCmd = buildHandoffCommand(suite);

  return (
    <>
      {report ? (
        <>
          <div className="card">
            <div className="row">
              <div>
                <h2>06 Decisione di rilascio · {report.split}</h2>
                <p className="muted">
                  Soglia {report.floor}% · Consigliata:{' '}
                  <strong>{report.recommended || 'nessuna variante idonea con costo noto'}</strong>
                  {report.failure_kind && report.failure_kind !== 'quality'
                    ? ` · Tipo errore: ${report.failure_kind}`
                    : ''}
                </p>
              </div>
              <span className={report.gate_passed ? 'badge pass' : 'badge fail'}>
                {report.gate_passed ? 'GATE SUPERATO' : 'GATE BLOCCATO'}
              </span>
            </div>

            <div className="tablewrap">
              <table>
                <thead>
                  <tr>
                    <th>Variante</th>
                    <th>Accuratezza (IC 95%)</th>
                    <th>Critici falliti</th>
                    <th>P95</th>
                    <th>Costo / corretto</th>
                    <th>Gate</th>
                  </tr>
                </thead>
                <tbody>
                  {report.stats.map((st) => (
                    <tr key={st.variant}>
                      <td>
                        <strong>{st.variant}</strong>
                        <br />
                        <small className="muted">{st.provider}</small>
                      </td>
                      <td>
                        <strong>{st.accuracy.toFixed(1)}%</strong> ({st.correct}/{st.total})
                        {st.ci95 && (
                          <div className="muted small">
                            IC 95%: {st.ci95.low.toFixed(1)}% – {st.ci95.high.toFixed(1)}%
                            {st.replay_inflation && st.effective_samples != null
                              ? ` (eff. n=${st.effective_samples})`
                              : ''}
                          </div>
                        )}
                        <div className="bar">
                          <i style={{ width: `${st.accuracy}%` }} />
                        </div>
                      </td>
                      <td>{st.critical_failures}</td>
                      <td>{st.p95_ms.toFixed(0)} ms</td>
                      <td>
                        {st.cost_per_correct_usd == null
                          ? 'N/D'
                          : `$${st.cost_per_correct_usd.toFixed(6)}`}
                      </td>
                      <td className={st.passed ? 'text-pass' : 'text-fail'}>
                        {st.passed ? 'PASS' : st.reasons.join('; ')}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            {report.provenance && (
              <p className="muted small">
                Provenance: EvalCircuit {report.provenance.evalcircuit_version} ·{' '}
                {report.provenance.execution_mode} · {report.provenance.go_version}
                {report.policy_hash ? ` · policy ${report.policy_hash.slice(0, 12)}` : ''}
                {report.signature ? ' · HMAC firmato' : ' · non firmato'}
              </p>
            )}
            {report.budget_limit_usd != null && (
              <p className="muted small">
                Budget cap: ${report.budget_limit_usd.toFixed(4)} (
                {report.budget_guaranteed ? 'prenotazione garantita' : 'best-effort'}
                {report.budget_guarantee_note ? `: ${report.budget_guarantee_note}` : ''})
              </p>
            )}

            <div className="actions">
              <button onClick={onDownloadReport}>Scarica report JSON</button>
            </div>
          </div>

          {report.diff && report.diff.length > 0 && (
            <div className="card">
              <h3>Confronto per singolo caso vs baseline</h3>
              {report.diff.map((d) => (
                <div key={d.variant} className="item-card">
                  <strong>{d.variant}</strong> · {d.paired_cases} casi abbinati ·{' '}
                  {d.regressions?.length || 0} regressioni · {d.improvements?.length || 0}{' '}
                  miglioramenti
                  {d.mcnemar_p_value != null
                    ? ` · McNemar p=${d.mcnemar_p_value.toFixed(4)}`
                    : ''}
                  {d.regressions && d.regressions.length > 0 && (
                    <ul>
                      {d.regressions.map((r) => (
                        <li key={r.case} className="text-fail">
                          Regressione su <code>{r.case}</code>
                          {r.critical ? ' (CRITICO)' : ''}
                        </li>
                      ))}
                    </ul>
                  )}
                  {d.improvements && d.improvements.length > 0 && (
                    <ul>
                      {d.improvements.map((imp) => (
                        <li key={imp.case} className="text-pass">
                          Miglioramento su <code>{imp.case}</code>
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              ))}
            </div>
          )}

          <div className="card">
            <h3>Analisi errori ({failures.length})</h3>
            {failures.length === 0 ? (
              <p className="muted">Nessun fallimento nel campione eseguito.</p>
            ) : (
              failures.map((t, idx) => (
                <div key={idx} className="failure">
                  <strong>
                    {t.variant} · {t.case} · run {t.repeat}
                    {t.critical ? ' [CRITICO]' : ''}
                  </strong>
                  <p>
                    {t.error
                      ? `${t.error_kind || 'error'}: ${t.error}`
                      : t.grades
                          .filter((g) => g.verdict !== 'correct')
                          .map((g) => `${g.grader}: ${g.verdict}${g.reason ? ` (${g.reason})` : ''}`)
                          .join(', ')}
                  </p>
                  {t.output_hash && (
                    <small className="muted">
                      output_hash: <code>{t.output_hash.slice(0, 16)}…</code>
                    </small>
                  )}
                </div>
              ))
            )}
          </div>
        </>
      ) : (
        <div className="card">
          <h2>06 Report e decisione</h2>
          <p className="muted">
            Esegui un replay nel passaggio 5 oppure importa un report JSON generato dalla CLI.
          </p>
        </div>
      )}

      <div className="card">
        <h3>Integrazione CI/CD (comando reale per questa suite)</h3>
        <pre>{handoffCmd}</pre>
        <p className="muted small">
          Le chiavi API e le chiavi di firma restano sempre nelle variabili d&apos;ambiente protette
          della CI. Gli agenti MCP non possono auto-approvare né avviare spese.
        </p>
        <div className="actions">
          <button className="primary" onClick={onExportSuite}>
            Esporta suite.json per revisione
          </button>
        </div>
      </div>
    </>
  );
}
