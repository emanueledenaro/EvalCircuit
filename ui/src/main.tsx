import { ReactNode, useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import '@fontsource-variable/saira/wght.css';
import './style.css';
import { lang, setLang, t } from './i18n';
import { needsTerminal, Report, Suite } from './types';
import { casesIn, plural, Run, splitLabel } from './results';
import { downloadJSON, FileButton, Icon, IconName, LanguagePicker, Owl } from './ui';
import { Overview } from './Overview';
import { Review } from './Review';
import { LimitsStep } from './components/LimitsStep';
import { DatasetStep } from './components/DatasetStep';
import { MethodsStep } from './components/MethodsStep';
import { CompareStep } from './components/CompareStep';
import { ReportStep } from './components/ReportStep';

const PAGES = [
  { id: 'panoramica', label: () => t('Panoramica', 'Overview'), icon: 'overview' },
  { id: 'casi', label: () => t('Casi di test', 'Test cases'), icon: 'cases' },
  { id: 'varianti', label: () => t('Varianti e controlli', 'Variants and checks'), icon: 'methods' },
  { id: 'requisiti', label: () => t('Requisiti', 'Requirements'), icon: 'limits' },
  { id: 'report', label: () => 'Report', icon: 'report' },
  { id: 'confronto', label: () => t('Confronto', 'Compare'), icon: 'compare' },
  { id: 'revisione', label: () => t('Revisione umana', 'Human review'), icon: 'review' },
] as const satisfies readonly { id: string; label: () => string; icon: IconName }[];
export type PageID = (typeof PAGES)[number]['id'];
const GROUPS = [
  { from: 0, to: 4, label: () => t('Prepara il test', 'Set up the test') },
  { from: 4, to: 7, label: () => t('Leggi il risultato', 'Read the result') },
];

type Notice = { kind: 'ok' | 'error'; title?: string; text: string; action?: { label: string; run: () => void } };

function pageFromHash(): PageID {
  return PAGES.find((p) => `#${p.id}` === window.location.hash)?.id || 'panoramica';
}

function isSuite(x: Suite): boolean {
  const named = (list: unknown) =>
    Array.isArray(list) && list.length > 0 && list.every((v) => typeof v?.id === 'string');
  return x?.version === 1 && named(x.cases) && named(x.variants) && named(x.graders);
}

function isReport(x: Report): boolean {
  return (
    Array.isArray(x?.stats) &&
    Array.isArray(x.trials) &&
    x.trials.every((t) => Array.isArray(t?.grades) || t?.grades == null)
  );
}

function App() {
  const [page, setPage] = useState<PageID>(pageFromHash);
  const [language, setLanguage] = useState(lang);
  const [suite, setSuite] = useState<Suite | null>(null);
  const [isExample, setIsExample] = useState(true);
  const [split, setSplit] = useState('holdout');
  const [report, setReport] = useState<Report | null>(null);
  // The suite that produced the report, or null when the report was imported.
  const [source, setSource] = useState<Suite | null>(null);
  const [baseline, setBaseline] = useState<Run | null>(null);
  // What to go back to when the person takes back an approval.
  const [beforeApproval, setBeforeApproval] = useState<Run | null>(null);
  const [authToken, setAuthToken] = useState('');
  const [busy, setBusy] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const running = useRef<AbortController | null>(null);
  const [notice, setNotice] = useState<Notice | null>(null);
  const [suiteDirty, setSuiteDirty] = useState(false);
  const [reviewDirty, setReviewDirty] = useState(false);
  const main = useRef<HTMLElement>(null);
  const menuButton = useRef<HTMLButtonElement>(null);
  const firstPage = useRef(true);
  const pending = useRef<Notice | null>(null);

  const loadExample = () => {
    setNotice(null);
    fetch(t('./example.json', './example.en.json'))
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
      .then((data: Suite) => setSuite(data))
      .catch(() =>
        setNotice({
          kind: 'error',
          text: t(
            "L'esempio non si è caricato. Riprova, oppure apri il tuo file.",
            'The example did not load. Try again, or open your own file.',
          ),
        }),
      );
  };
  useEffect(() => {
    // Once the example has been changed or run, it is the person's work: leave it alone.
    if (isExample && !suiteDirty && !report && !baseline) loadExample();
  }, [language]);

  useEffect(() => {
    const onHash = () => {
      setPage(pageFromHash());
      setMenuOpen(false);
      setNotice(pending.current);
      pending.current = null;
    };
    window.addEventListener('hashchange', onHash);
    return () => window.removeEventListener('hashchange', onHash);
  }, []);

  // The menu covers the page only in small windows, so a larger one has to close it.
  useEffect(() => {
    if (!menuOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      setMenuOpen(false);
      menuButton.current?.focus();
    };
    const wide = window.matchMedia('(min-width: 1024px)');
    const onWide = () => setMenuOpen(false);
    window.addEventListener('keydown', onKey);
    wide.addEventListener('change', onWide);
    return () => {
      window.removeEventListener('keydown', onKey);
      wide.removeEventListener('change', onWide);
    };
  }, [menuOpen]);

  useEffect(() => {
    document.documentElement.lang = language;
    document.title = `${PAGES.find((p) => p.id === page)?.label()} | EvalCircuit`;
  }, [page, language]);

  useEffect(() => {
    if (firstPage.current) {
      firstPage.current = false;
      return;
    }
    // Recent browsers return a Promise from scrollTo. An effect must not return it.
    window.scrollTo(0, 0);
    main.current?.focus({ preventScroll: true });
  }, [page]);

  useEffect(() => {
    if (!suiteDirty && !reviewDirty) return;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [suiteDirty, reviewDirty]);

  const go = (id: PageID, message: Notice | null = null) => {
    if (pageFromHash() === id) {
      setNotice(message);
      return;
    }
    // Changing page clears old messages, so hand the new one to the listener.
    pending.current = message;
    window.location.hash = id;
  };

  const updateSuite = (patch: Partial<Suite>) => {
    setSuite((prev) => (prev ? { ...prev, ...patch } : prev));
    setSuiteDirty(true);
    setReport(null);
    setNotice(null);
  };

  const readJSON = async (file: File): Promise<unknown> => {
    try {
      return JSON.parse(await file.text());
    } catch {
      return null;
    }
  };

  const openSuite = async (file: File) => {
    const data = (await readJSON(file)) as Suite;
    if (!isSuite(data)) {
      setNotice({
        kind: 'error',
        text: t(
          `"${file.name}" non è un file di test di EvalCircuit. Serve un JSON con version 1, cases, variants e graders.`,
          `"${file.name}" is not an EvalCircuit test file. It must be JSON with version 1, cases, variants and graders.`,
        ),
      });
      return;
    }
    setSuite(data);
    setIsExample(false);
    setSplit(['holdout', 'dev', 'live'].find((s) => casesIn(data, s).length > 0) || 'holdout');
    setReport(null);
    setBaseline(null);
    setSuiteDirty(false);
    go('panoramica', { kind: 'ok', text: t(`"${file.name}" è aperto.`, `"${file.name}" is open.`) });
  };

  const openReport = async (file: File, as: 'report' | 'baseline') => {
    const data = (await readJSON(file)) as Report;
    if (!isReport(data)) {
      setNotice({
        kind: 'error',
        text: t(
          `"${file.name}" non è un report di EvalCircuit. Scegli il file creato con --out.`,
          `"${file.name}" is not an EvalCircuit report. Choose the file created with --out.`,
        ),
      });
      return;
    }
    const clean = { ...data, trials: data.trials.map((t) => ({ ...t, grades: t.grades || [] })) };
    if (as === 'baseline') {
      setBaseline({ report: clean, suite: null });
      setReport(null);
      go('confronto', {
        kind: 'ok',
        text: t(
          `"${file.name}" è il report approvato. Ora esegui il test.`,
          `"${file.name}" is the approved report. Now run the test.`,
        ),
      });
      return;
    }
    setReport(clean);
    setSource(null);
    go('report');
  };

  const saveSuite = () => {
    downloadJSON('suite.json', suite);
    setSuiteDirty(false);
  };

  const approve = () => {
    if (!report) return;
    setBeforeApproval(baseline);
    setBaseline({ report, suite: source });
  };

  const runTest = async () => {
    if (!suite) return;
    const failed = (text: string, action?: Notice['action']) =>
      setNotice({
        kind: 'error',
        title: t('Il test non è partito', 'The test did not start'),
        text,
        action: action || { label: t('Riprova', 'Try again'), run: runTest },
      });
    const startedFrom = pageFromHash();
    const control = new AbortController();
    running.current = control;
    setBusy(true);
    setNotice(null);
    try {
      const res = await fetch('/api/run', {
        method: 'POST',
        signal: control.signal,
        headers: {
          'Content-Type': 'application/json',
          ...(authToken.trim() ? { Authorization: `Bearer ${authToken.trim()}` } : {}),
        },
        body: JSON.stringify({ suite, split, ...(baseline ? { baseline: baseline.report } : {}) }),
      });
      if (!res.ok) {
        const why = (await res.text()).trim();
        if (res.status === 401) {
          failed(
            t(
              'Questo server chiede un token di accesso. Scrivilo in Confronto e riprova.',
              'This server asks for an access token. Enter it in Compare and try again.',
            ),
            {
              label: t('Vai a Confronto', 'Go to Compare'),
              run: () => go('confronto'),
            },
          );
        } else if (why.includes('baseline')) {
          failed(
            t(
              `Il report approvato non si può confrontare con questo test. Motivo: ${why}`,
              `The approved report cannot be compared with this test. Reason: ${why}`,
            ),
            {
              label: t('Vai a Confronto', 'Go to Compare'),
              run: () => go('confronto'),
            },
          );
        } else {
          failed(
            t(`EvalCircuit ha rifiutato il file. Motivo: ${why}`, `EvalCircuit rejected the file. Reason: ${why}`),
          );
        }
        return;
      }
      setReport((await res.json()) as Report);
      setSource(suite);
      go(baseline && startedFrom === 'confronto' ? 'confronto' : 'report');
    } catch {
      if (control.signal.aborted)
        setNotice({
          kind: 'ok',
          text: t('Test fermato. Non è cambiato niente.', 'Test stopped. Nothing has changed.'),
        });
      else {
        failed(
          t(
            'EvalCircuit non risponde. Controlla che "evalcircuit serve" sia ancora attivo nel terminale, poi riprova. I tuoi casi non sono andati persi.',
            'EvalCircuit is not responding. Check that "evalcircuit serve" is still running in the terminal, then try again. Your cases are not lost.',
          ),
        );
      }
    } finally {
      setBusy(false);
    }
  };

  const noticeBar = (
    <div role={notice?.kind === 'error' ? 'alert' : 'status'}>
      {notice && (
        <div className={`notice ${notice.kind}`}>
          <div>
            {notice.title && <h2>{notice.title}</h2>}
            <p>{notice.text}</p>
          </div>
          {notice.action && <button onClick={notice.action.run}>{notice.action.label}</button>}
          <button className="plain" aria-label={t('Chiudi messaggio', 'Close message')} onClick={() => setNotice(null)}>
            <Icon name="close" />
          </button>
        </div>
      )}
    </div>
  );

  if (!suite) {
    return (
      <main className="start">
        <img src="/logo.png" alt="EvalCircuit" width="420" height="60" />
        {notice ? (
          <>
            {noticeBar}
            <div className="actions">
              <button className="primary" onClick={loadExample}>
                {t('Riprova', 'Try again')}
              </button>
              <FileButton label={t('Apri file', 'Open file')} onFile={openSuite} />
            </div>
          </>
        ) : (
          <p role="status">{t("Apro l'esempio…", 'Opening the example…')}</p>
        )}
      </main>
    );
  }

  const unsaved = t('Modifiche da salvare', 'Unsaved changes');
  const inTerminal = needsTerminal(suite);
  const picked = casesIn(suite, split).length;
  const splitButtons = (
    <div className="field" role="group" aria-label={t('Casi da provare', 'Cases to run')}>
      <span>{t('Casi da provare', 'Cases to run')}</span>
      <div className="segments">
        {['holdout', 'dev', 'all', 'live']
          .filter((s) => s !== 'live' || casesIn(suite, s).length > 0)
          .map((s) => {
            const n = casesIn(suite, s).length;
            return (
              <button key={s} aria-pressed={split === s} disabled={busy || n === 0} onClick={() => setSplit(s)}>
                {s === 'all' ? t('Tutti', 'All') : splitLabel(s)} <span>{n}</span>
              </button>
            );
          })}
      </div>
    </div>
  );
  const runControls = (
    <div className="run">
      {splitButtons}
      {!inTerminal && (
        <button className="primary" onClick={runTest} disabled={busy || picked === 0}>
          {busy ? t('Test in corso…', 'Running…') : t('Esegui test', 'Run test')}
        </button>
      )}
    </div>
  );
  const progress = busy && (
    <section className="panel progress-panel" role="status">
      <Owl />
      <div>
        <h2>
          {t(
            `Sto provando ${plural(picked, 'caso', 'casi')} su ${plural(suite.variants.length, 'variante', 'varianti')}`,
            `Running ${plural(picked, 'case', 'cases')} on ${plural(suite.variants.length, 'variant', 'variants')}`,
          )}
        </h2>
        <div className="working" aria-hidden="true">
          <i />
        </div>
        <p className="muted">
          {t('Il risultato si apre da solo appena finisce.', 'The result opens by itself when it is done.')}
        </p>
      </div>
      <button onClick={() => running.current?.abort()}>{t('Ferma test', 'Stop test')}</button>
    </section>
  );
  const removed = (what: string, undo: () => void) =>
    setNotice({
      kind: 'ok',
      text: t(`Hai rimosso ${what}.`, `You removed ${what}.`),
      action: { label: t('Annulla', 'Undo'), run: () => (undo(), setNotice(null)) },
    });

  const views: Record<Exclude<PageID, 'revisione'>, () => ReactNode> = {
    panoramica: () => (
      <Overview
        suite={suite}
        split={split}
        report={report}
        isExample={isExample}
        runControls={runControls}
        onOpen={openSuite}
        onUpdate={updateSuite}
        onSave={saveSuite}
        onReport={(f) => openReport(f, 'report')}
      />
    ),
    casi: () => (
      <DatasetStep suite={suite} onChange={(cases) => updateSuite({ cases })} onRemoved={removed} onOpen={openSuite} />
    ),
    varianti: () => <MethodsStep suite={suite} onUpdate={updateSuite} onRemoved={removed} />,
    requisiti: () => <LimitsStep suite={suite} onUpdate={updateSuite} />,
    report: () => (
      <ReportStep
        suite={suite}
        source={source}
        report={report}
        approved={report !== null && report === baseline?.report}
        onRun={runTest}
        busy={busy}
        onApprove={approve}
        onUndoApprove={() => setBaseline(beforeApproval)}
        onOpen={(f) => openReport(f, 'report')}
        onDownload={() => downloadJSON('report.json', report)}
      />
    ),
    confronto: () => (
      <CompareStep
        baseline={baseline}
        run={report && { report, suite: source }}
        busy={busy}
        onRun={runTest}
        authToken={authToken}
        inTerminal={inTerminal}
        runControls={runControls}
        onToken={setAuthToken}
        onBaseline={(f) => openReport(f, 'baseline')}
        onClear={() => setBaseline(null)}
      />
    ),
  };

  return (
    <div className="shell">
      <a className="skip" href="#contenuto" onClick={(e) => (e.preventDefault(), main.current?.focus())}>
        {t('Vai al contenuto', 'Skip to content')}
      </a>
      {menuOpen && <div className="scrim" onClick={() => setMenuOpen(false)} />}
      <aside className={menuOpen ? 'open' : undefined}>
        <div className="brand">
          <img src="/logo.png" alt="EvalCircuit" width="420" height="60" />
          <button
            ref={menuButton}
            className="toggle"
            aria-expanded={menuOpen}
            aria-controls="menu"
            onClick={() => setMenuOpen(!menuOpen)}
          >
            <Icon name={menuOpen ? 'close' : 'menu'} />
            Menu
            {suiteDirty && !menuOpen && <span className="dot" title={unsaved} />}
          </button>
        </div>
        <div className="sheet" id="menu">
          <nav aria-label={t('Sezioni', 'Sections')}>
            {GROUPS.map((group) => (
              <div key={group.from} role="group" aria-label={group.label()}>
                <span className="group" aria-hidden="true">
                  {group.label()}
                </span>
                {PAGES.slice(group.from, group.to).map((p) => (
                  <a
                    key={p.id}
                    href={`#${p.id}`}
                    className="nav"
                    aria-current={page === p.id ? 'page' : undefined}
                    onClick={() => setMenuOpen(false)}
                  >
                    <Icon name={p.icon} />
                    {p.label()}
                  </a>
                ))}
              </div>
            ))}
          </nav>
          <div className="files">
            <FileButton
              label={t('Apri file', 'Open file')}
              onFile={(file) => {
                setMenuOpen(false);
                void openSuite(file);
              }}
              disabled={busy}
            />
            <button onClick={saveSuite}>
              <Icon name="down" />
              {t('Salva file', 'Save file')}
              {suiteDirty && <span className="dot" title={unsaved} role="img" aria-label={unsaved} />}
            </button>
          </div>
        </div>
        <LanguagePicker
          onChange={(next) => {
            setLang(next);
            setLanguage(next);
          }}
        />
      </aside>
      <main ref={main} id="contenuto" tabIndex={-1} inert={menuOpen}>
        {noticeBar}
        {page !== 'revisione' && progress}
        {page !== 'revisione' && views[page]()}
        {/* Kept mounted so a half-finished review survives a change of page. */}
        <div hidden={page !== 'revisione'}>
          <Review active={page === 'revisione'} onDirty={setReviewDirty} />
        </div>
      </main>
    </div>
  );
}

createRoot(document.getElementById('root')!).render(<App />);
