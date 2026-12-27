import {Review} from './Review';
import {Overview,Icon} from './Overview';
import { useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { DatasetStep } from './components/DatasetStep';
import { MethodsStep } from './components/MethodsStep';
import { ReportStep } from './components/ReportStep';
import { Report, Suite } from './types';
import './style.css';

const STEPS = [
  'Panoramica',
  'Soglie',
  'Dataset',
  'Varianti e controlli',
  'Confronto',
  'Report',
  'Revisione',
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
  const [brand,setBrand]=useState(0);

  const [suite, setSuite] = useState<Suite | null>(null);
  const [step, setStep] = useState(0);
  useEffect(()=>window.scrollTo(0,0),[step]);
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
        setSplit(parsed.cases.some((x:{split:string})=>x.split==="holdout")?"holdout":parsed.cases[0]?.split||"dev");setSuite(parsed as Suite); setBaseline(null); setStep(0);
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
    if(suite.judge){setMessage('Il giudice AI richiede la CLI. Per valutare manualmente i casi apri Revisione.');return}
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
        <div className="brand"><div className={'identity logo'+brand} role="img" aria-label="EvalCircuit"/></div>
        <nav aria-label="Valutazione">
        {STEPS.map((label, idx) => <div key={label}>
          {idx===0&&<div className="workspace">Configurazione</div>}
          {idx===4&&<div className="workspace">Analisi</div>}
          <button disabled={busy} className={step===idx?'nav active':'nav'} aria-current={step===idx?'page':undefined} onClick={()=>setStep(idx)}>
            <Icon i={idx===6?9:idx}/>{label}{idx===2&&<small>{suite.cases.length}</small>}
          </button></div>)}
        </nav>
        <div className="asidefoot">
          <label className="picker">Identità visiva
           <select aria-label="Identità visiva" value={brand} onChange={e=>setBrand(Number(e.target.value))}>
           {['Gufo + lettering','Percorsi','Lettering','Gufo'].map((name,i)=><option value={i} key={i}>{name}</option>)}
           </select></label>
          <div className="status"><i/>Replay locale <small>v0.3.0</small></div>
        </div>
      </aside>
      <main>
        <header><div className="crumb"><Icon i={step===6?9:step}/> {STEPS[step]}</div>
          <div className="tools">
           <button onClick={()=>document.getElementById('loadSuite')?.click()} disabled={busy}><Icon i={7}/>Importa</button>
           <input hidden id="loadSuite" type="file" accept=".json,application/json" onChange={(e)=>{handleFileImport(e.target.files?.[0],'suite');e.target.value=''}}/>
           <button onClick={()=>downloadJSON('suite.json',suite)}><Icon i={6}/>Esporta</button>
          </div>
        </header>
        <div className="page">
        {step!==0&&<h1 className="pageTitle">{STEPS[step]} <small>/ {suite.name}</small></h1>}
        {message && (
          <section role="status" className="banner warn">
            {message}
          </section>
        )}

        {step===0&&<>
        <div className="run">
          <select aria-label="Gruppo da valutare" value={split} onChange={e=>setSplit(e.target.value)}>
            <option value="holdout">Verifica</option><option value="dev">Sviluppo</option><option value="all">Tutti tranne live</option><option value="live">Live</option>
          </select>
          <button className="primary" onClick={runReplay} disabled={busy}><Icon i={8}/>{busy?'In corso…':'Esegui test'}</button>
        </div>
        <Overview suite={suite} go={setStep} update={updateSuite}/>
        </>}
        {step === 1 && (
          <div className="card">
            <h2>Requisiti per il rilascio</h2>
            <p className="muted">
              Le soglie entrano nell&apos;hash della policy: qualsiasi allentamento invalida il
              confronto con la baseline approvata.
            </p>
            <div className="grid triple">
              <label className="field">
                <span>Accuratezza minima (%)</span>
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
                <span>Test in parallelo</span>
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
            <h2>Confronta le varianti</h2>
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
                <span>Token del server locale (facoltativo)</span>
                <input
                  type="password"
                  autoComplete="off"
                  placeholder="Solo per server protetti"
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

        <div hidden={step!==6}><Review save={downloadJSON}/></div>
        {step!==0&&step!==6&&<footer>
          <button disabled={step === 0} onClick={() => setStep((s) => s - 1)}>
            Indietro
          </button>
          <button
            className="primary"
            onClick={() =>
              step < 5
                ? setStep((s) => s + 1)
                : downloadJSON('suite.json', suite)
            }
          >
            {step < 5 ? STEPS[step+1]+' →' : 'Esporta suite.json'}
          </button>
        </footer>}
        </div>
      </main>
    </div>
  );
}

createRoot(document.getElementById('root')!).render(<App />);
