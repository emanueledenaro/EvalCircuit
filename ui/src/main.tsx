import { useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { DatasetStep } from './components/DatasetStep';
import { MethodsStep } from './components/MethodsStep';
import { ReportStep } from './components/ReportStep';
import { Report, Suite } from './types';
import './style.css';

const STEPS = [
  'Processo',
  'Criteri',
  'Dataset',
  'Metodi',
  'Confronto',
  'Report',
];

function downloadJSON(filename: string, value: unknown) {
  const blob = new Blob([JSON.stringify(value, null, 2)], { type: 'application/json' });
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function App() {
  const [suite, setSuite] = useState<Suite | null>(null);
  const [step, setStep] = useState(0);
  const [report, setReport] = useState<Report | null>(null);
  const [baseline, setBaseline] = useState<Report | null>(null);
  const [authToken, setAuthToken] = useState('');
  const [split, setSplit] = useState('holdout');
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');

  useEffect(() => {
    fetch('./example.json')
      .then((r) => r.json())
      .then((data: Suite) => setSuite(data))
      .catch(() => setMessage('Impossibile caricare il dataset di esempio'));
  }, []);

  if (!suite) {
    return <main className="loading">{message || 'Caricamento EvalCircuit…'}</main>;
  }

  const updateSuite = (patch: Partial<Suite>) => {
    setSuite((prev) => (prev ? { ...prev, ...patch } : prev));
    setReport(null);
    setMessage('');
  };

  const handleFileImport = async (file: File | undefined, kind: 'suite' | 'report' | 'baseline') => {
    if (!file) return;
    try {
      const parsed = JSON.parse(await file.text());
      if (kind === 'suite') {
        if (
          parsed.version !== 1 ||
          !Array.isArray(parsed.cases) ||
          !Array.isArray(parsed.variants) ||
          !Array.isArray(parsed.graders)
        ) {
          throw new Error('File suite non valido (attesa v1)');
        }
        setSuite(parsed as Suite);
        setReport(null);
        setMessage('Suite importata correttamente');
      } else if (kind === 'baseline') {
        if (!Array.isArray(parsed.stats) || !Array.isArray(parsed.trials)) {
          throw new Error('File baseline non valido');
        }
        setBaseline(parsed as Report);
        setMessage('Baseline caricata: verrà inviata a /api/run per il confronto per caso');
      } else {
        if (!Array.isArray(parsed.stats) || !Array.isArray(parsed.trials)) {
          throw new Error('File report non valido');
        }
        setReport(parsed as Report);
        setStep(5);
        setMessage('Report importato');
      }
    } catch (err) {
      setMessage((err as Error).message);
    }
  };

  const runReplay = async () => {
    setBusy(true);
    setMessage('');
    try {
      const headers: Record<string, string> = { 'Content-Type': 'application/json' };
      if (authToken.trim() !== '') {
        headers.Authorization = `Bearer ${authToken.trim()}`;
      }
      const payload: { suite: Suite; split: string; baseline?: Report } = { suite, split };
      if (baseline) {
        payload.baseline = baseline;
      }
      const res = await fetch('/api/run', {
        method: 'POST',
        headers,
        body: JSON.stringify(payload),
      });
      if (!res.ok) {
        throw new Error(await res.text());
      }
      const nextReport = (await res.json()) as Report;
      setReport(nextReport);
      setStep(5);
    } catch (err) {
      setMessage(`Esecuzione locale non disponibile: ${(err as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="shell">
      <aside>
        <div className="brand">
          <div className="mark">EC</div>
          <div>
            <strong>EvalCircuit</strong>
            <small>AI QUALITY ENGINE</small>
          </div>
        </div>
        <div className="workspace">FLUSSO GUIDATO</div>
        {STEPS.map((label, idx) => (
          <button
            key={label}
            className={step === idx ? 'nav active' : 'nav'}
            onClick={() => setStep(idx)}
          >
            <span className="num">{idx + 1}</span>
            {label}
          </button>
        ))}
        <div className="asidefoot">
          v0.2 · offline-first
          <br />
          Nessun servizio cloud richiesto
        </div>
      </aside>

      <main>
        <header>
          <div>
            <span className="eyebrow">
              STEP {step + 1} / {STEPS.length} · {STEPS[step].toUpperCase()}
            </span>
            <h1>{suite.name || 'Nuova suite'}</h1>
            <p className="muted">{suite.objective}</p>
          </div>
          <button className="primary" onClick={() => downloadJSON('suite.json', suite)}>
            Esporta suite.json
          </button>
        </header>

        <section className="banner info">
          <strong>Modalità sicura.</strong> La dashboard esegue soltanto replay locali e non può
          chiamare API a pagamento né leggere segreti.
        </section>

        {message && (
          <section role="status" className="banner warn">
            {message}
          </section>
        )}

        {step === 0 && (
          <div className="card">
            <h2>01 Processo aziendale e risultato atteso</h2>
            <p className="muted">
              Parti dal processo reale e dall&apos;impatto di un errore, prima di scegliere modelli o
              prompt.
            </p>
            <div className="grid">
              <label className="field">
                <span>Nome suite / processo</span>
                <input
                  value={suite.name}
                  onChange={(e) => updateSuite({ name: e.target.value })}
                />
              </label>
              <label className="field">
                <span>Obiettivo misurabile</span>
                <input
                  value={suite.objective}
                  onChange={(e) => updateSuite({ objective: e.target.value })}
                />
              </label>
            </div>
            <div className="divider" />
            <h3>Riprendi una configurazione esistente</h3>
            <div className="actions">
              <label className="file">
                Importa suite.json
                <input
                  type="file"
                  accept=".json,application/json"
                  onChange={(e) => handleFileImport(e.target.files?.[0], 'suite')}
                />
              </label>
            </div>
          </div>
        )}

        {step === 1 && (
          <div className="card">
            <h2>02 Criteri di successo e soglie di rilascio</h2>
            <p className="muted">
              Le soglie entrano nell&apos;hash della policy: qualsiasi allentamento invalida il
              confronto con la baseline approvata.
            </p>
            <div className="grid triple">
              <label className="field">
                <span>Accuracy floor (%)</span>
                <input
                  type="number"
                  min={0}
                  max={100}
                  value={suite.accuracy_floor}
                  onChange={(e) => updateSuite({ accuracy_floor: Number(e.target.value) })}
                />
              </label>
              <label className="field">
                <span>Regressione max (p.p.)</span>
                <input
                  type="number"
                  min={0}
                  max={100}
                  value={suite.max_regression_pp}
                  onChange={(e) => updateSuite({ max_regression_pp: Number(e.target.value) })}
                />
              </label>
              <label className="field">
                <span>Limite P95 (ms, 0 = off)</span>
                <input
                  type="number"
                  min={0}
                  value={suite.max_p95_ms || 0}
                  onChange={(e) => updateSuite({ max_p95_ms: Number(e.target.value) })}
                />
              </label>
              <label className="field">
                <span>Costo max / corretto (USD)</span>
                <input
                  type="number"
                  step={0.0001}
                  min={0}
                  placeholder="nessun limite"
                  value={suite.max_cost_per_correct_usd ?? ''}
                  onChange={(e) =>
                    updateSuite({
                      max_cost_per_correct_usd:
                        e.target.value === '' ? undefined : Number(e.target.value),
                    })
                  }
                />
              </label>
              <label className="field">
                <span>Ripetizioni per caso</span>
                <input
                  type="number"
                  min={1}
                  max={20}
                  value={suite.repeats}
                  onChange={(e) => updateSuite({ repeats: Number(e.target.value) })}
                />
              </label>
              <label className="field">
                <span>Worker concorrenti</span>
                <input
                  type="number"
                  min={1}
                  max={32}
                  value={suite.workers}
                  onChange={(e) => updateSuite({ workers: Number(e.target.value) })}
                />
              </label>
              <label className="field">
                <span>Timeout richiesta (secondi)</span>
                <input
                  type="number"
                  min={1}
                  max={600}
                  value={suite.timeout_seconds}
                  onChange={(e) => updateSuite({ timeout_seconds: Number(e.target.value) })}
                />
              </label>
            </div>
          </div>
        )}

        {step === 2 && (
          <DatasetStep suite={suite} onChange={(cases) => updateSuite({ cases })} />
        )}

        {step === 3 && <MethodsStep suite={suite} onUpdate={updateSuite} />}

        {step === 4 && (
          <div className="card">
            <h2>05 Confronto tra baseline e candidato</h2>
            <p className="muted">
              Esegui un replay locale sui casi selezionati oppure importa report reali prodotti
              dalla CLI per analizzare regressioni per singolo caso.
            </p>
            <div className="actions">
              <select value={split} onChange={(e) => setSplit(e.target.value)}>
                <option value="holdout">holdout</option>
                <option value="dev">dev</option>
                <option value="all">all</option>
                <option value="live">live</option>
              </select>
              <button className="primary" disabled={busy} onClick={runReplay}>
                {busy ? 'Valutazione in corso…' : 'Esegui replay locale'}
              </button>
              <label className="file">
                Importa baseline.json
                <input
                  type="file"
                  accept=".json,application/json"
                  onChange={(e) => handleFileImport(e.target.files?.[0], 'baseline')}
                />
              </label>
              <label className="file">
                Importa report.json
                <input
                  type="file"
                  accept=".json,application/json"
                  onChange={(e) => handleFileImport(e.target.files?.[0], 'report')}
                />
              </label>
            </div>
            <div className="grid" style={{ marginTop: 12 }}>
              <label className="field">
                <span>Token Bearer API (solo in memoria, se serve usa --auth-token-env)</span>
                <input
                  type="password"
                  autoComplete="off"
                  placeholder="opzionale su loopback"
                  value={authToken}
                  onChange={(e) => setAuthToken(e.target.value)}
                />
              </label>
            </div>
            {baseline && (
              <div className="item-card row">
                <div>
                  <strong>Baseline attiva per /api/run:</strong> {baseline.suite} ({baseline.split}) ·{' '}
                  {baseline.stats
                    .map((st) => `${st.variant} ${st.accuracy.toFixed(1)}%`)
                    .join(' · ')}
                </div>
                <button className="quiet" onClick={() => setBaseline(null)}>
                  Rimuovi baseline
                </button>
              </div>
            )}
          </div>
        )}

        {step === 5 && (
          <ReportStep
            suite={suite}
            report={report}
            onDownloadReport={() => report && downloadJSON('report.json', report)}
            onExportSuite={() => downloadJSON('suite.json', suite)}
          />
        )}

        <footer>
          <button disabled={step === 0} onClick={() => setStep((s) => s - 1)}>
            Indietro
          </button>
          <button
            className="primary"
            onClick={() =>
              step < STEPS.length - 1
                ? setStep((s) => s + 1)
                : downloadJSON('suite.json', suite)
            }
          >
            {step < STEPS.length - 1 ? 'Continua' : 'Esporta suite.json'}
          </button>
        </footer>
      </main>
    </div>
  );
}

createRoot(document.getElementById('root')!).render(<App />);
