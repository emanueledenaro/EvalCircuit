import { ReactNode, useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import '@fontsource-variable/saira/wght.css';
import './stylecircuit.css';
import './style.css';
import { lang, setLang, t } from './i18n';
import { needsTerminal, Report, Suite } from './types';
import { caseQuestion, casesIn, plural, reportName, Run, splitLabel } from './results';
import { downloadJSON, FileButton, Icon, IconName, LanguagePicker, Message, Owl } from './ui';
import { Overview } from './Overview';
import { Review } from './Review';
import { ScrollMap, ScrollMark } from './ScrollMap';
import { applyLook } from './look';
import { Help, Look } from './Dialogs';
import { explainRefusal, refusedBefore, useSession, useStopped } from './server';
import { dropResults, isReport, readResults, Results, writeResults } from './saved';
import { NextSteps, spoil, TourCard, TOUR_PAGE, TourStep, Welcome } from './Tour';
import { readSteps, Step, writeSteps } from './steps';
import { Entry, Palette, SHORTCUT } from './Palette';
import { addressParam, clock, dropDraft, readDraft, setAddressParam, SUITE_DRAFT, writeDraft } from './browser';
import { LimitsStep } from './components/LimitsStep';
import { DatasetStep } from './components/DatasetStep';
import { MethodsStep } from './components/MethodsStep';
import { accessLine, CompareStep } from './components/CompareStep';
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

/** What a person looks for in a long page: its parts, what is open and the critical mistakes. */
const MARKS: ScrollMark[] = [
  { selector: 'main h2, main h3.muted', kind: 'section' },
  {
    selector: 'main .line[open] > summary',
    kind: 'here',
    name: (e) => e.querySelector('.question')?.textContent || '',
  },
  { selector: 'main .mistake:has(.critical)', kind: 'fail', name: (e) => e.querySelector('h3')?.textContent || '' },
];

type Notice = { kind: 'ok' | 'error'; title?: string; text: string; action?: { label: string; run: () => void } };

function pageFromHash(): PageID {
  const id = window.location.hash.slice(1).split('?')[0];
  return PAGES.find((p) => p.id === id)?.id || 'panoramica';
}

function isSuite(x: Suite): boolean {
  const named = (list: unknown) =>
    Array.isArray(list) && list.length > 0 && list.every((v) => typeof v?.id === 'string');
  return x?.version === 1 && named(x.cases) && named(x.variants) && named(x.graders);
}

const WELCOME = 'evalcircuit-welcome';
/** Only on the first visit, and never where the browser cannot remember that it was seen. */
function isFirstVisit(): boolean {
  if (window.location.hash && window.location.hash !== '#panoramica') return false;
  try {
    if (window.localStorage.getItem(WELCOME)) return false;
    window.localStorage.setItem(`${WELCOME}-try`, '1');
    window.localStorage.removeItem(`${WELCOME}-try`);
    return true;
  } catch {
    return false;
  }
}

/** What the person was working on when the tour started. */
type Work = Results & { suite: Suite; suiteDirty: boolean; isExample: boolean; split: string };
type Tour = { step: TourStep; work: Work };

const SPLITS = ['holdout', 'dev', 'all', 'live'];
/** The group of cases in the address, if this test has any case in it. */
function splitFromAddress(suite: Suite): string | null {
  const wanted = addressParam('gruppo');
  return SPLITS.includes(wanted) && casesIn(suite, wanted).length > 0 ? wanted : null;
}

function App() {
  const [draft] = useState(() => readDraft<Suite>(SUITE_DRAFT, isSuite));
  const [kept] = useState(() => readResults(draft?.data));
  const [page, setPage] = useState<PageID>(pageFromHash);
  const [language, setLanguage] = useState(lang);
  const [suite, setSuite] = useState<Suite | null>(draft?.data ?? null);
  const [isExample, setIsExample] = useState(!draft);
  const [split, setSplit] = useState(() => (draft && splitFromAddress(draft.data)) || 'holdout');
  const [report, setReport] = useState<Report | null>(kept.report);
  // The suite that produced the report, or null when the report was imported.
  const [source, setSource] = useState<Suite | null>(kept.source);
  const [baseline, setBaseline] = useState<Run | null>(kept.baseline);
  // What to go back to when the person takes back an approval.
  const [beforeApproval, setBeforeApproval] = useState<Run | null>(null);
  const [authToken, setAuthToken] = useState('');
  const [busy, setBusy] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const running = useRef<AbortController | null>(null);
  const [notice, setNotice] = useState<Notice | null>(null);
  const [suiteDirty, setSuiteDirty] = useState(draft?.unsaved ?? false);
  // Once the example has been changed or run, it is the person's work: leave it alone.
  const [mine, setMine] = useState(Boolean(draft));
  // Undefined until the browser has been asked, null when it refused.
  const [savedAt, setSavedAt] = useState<number | null | undefined>(draft?.at);
  const [resultsKept, setResultsKept] = useState(true);
  const [searching, setSearching] = useState(false);
  const [dialog, setDialog] = useState<'look' | 'help' | null>(null);
  const [welcome, setWelcome] = useState(() => !draft && isFirstVisit());
  const [tour, showTour] = useState<Tour | null>(null);
  // The address can change before React draws again, so what decides reads the tour from here.
  const touring = useRef<Tour | null>(null);
  const setTour = (next: Tour | null) => {
    touring.current = next;
    showTour(next);
  };
  const [steps, setSteps] = useState(readSteps);
  const session = useSession(authToken);
  const stopped = useStopped();
  // Goes up when the address asks for something inside a page, so that page opens it.
  const [visit, setVisit] = useState(0);
  const filePicker = useRef<HTMLInputElement>(null);
  const [reviewDirty, setReviewDirty] = useState(false);
  const main = useRef<HTMLElement>(null);
  const menuButton = useRef<HTMLButtonElement>(null);
  const firstPage = useRef(true);
  const pending = useRef<Notice | null>(null);

  const loadExample = () => {
    setNotice(null);
    fetch(t('./example.json', './example.en.json'))
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error(String(r.status)))))
      .then((data: Suite) => {
        setSuite(data);
        setSplit((now) => splitFromAddress(data) || now);
      })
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
    if (!mine && !report && !baseline) loadExample();
  }, [language]);

  const startOver = () => {
    const before = { suite, suiteDirty, isExample, split, report, source, baseline };
    dropDraft(SUITE_DRAFT);
    dropResults();
    setMine(false);
    setSavedAt(undefined);
    setIsExample(true);
    setSuiteDirty(false);
    setSplit('holdout');
    setReport(null);
    setBaseline(null);
    loadExample();
    setNotice({
      kind: 'ok',
      text: t("Sei tornato all'esempio.", 'You are back to the example.'),
      action: {
        label: t('Annulla', 'Undo'),
        run: () => {
          setSuite(before.suite);
          setSuiteDirty(before.suiteDirty);
          setIsExample(before.isExample);
          setSplit(before.split);
          setReport(before.report);
          setSource(before.source);
          setBaseline(before.baseline);
          setMine(true);
          setNotice(null);
        },
      },
    });
  };
  useEffect(() => {
    if (!draft) return;
    setNotice({
      kind: 'ok',
      text: t(
        `Hai ritrovato "${draft.data.name}", salvato in questo browser alle ${clock(draft.at)}.`,
        `Here is "${draft.data.name}" again, saved in this browser at ${clock(draft.at)}.`,
      ),
      action: { label: t("Torna all'esempio", 'Back to the example'), run: startOver },
    });
  }, []);

  // Work is kept in this browser as it changes, so closing the page by mistake loses nothing.
  // The tour works on a copy, which must never take its place.
  useEffect(() => {
    if (!mine || !suite || tour) return;
    const write = () => {
      const at = writeDraft(SUITE_DRAFT, suite, suiteDirty);
      // A result makes no sense without the test it belongs to.
      if (at === null) dropResults();
      return { at, results: at !== null && writeResults({ report, source, baseline }, suite) };
    };
    const timer = setTimeout(() => {
      const done = write();
      setSavedAt(done.at);
      setResultsKept(done.results);
    }, 400);
    window.addEventListener('pagehide', write);
    return () => {
      clearTimeout(timer);
      window.removeEventListener('pagehide', write);
    };
  }, [mine, suite, suiteDirty, report, source, baseline, tour]);

  useEffect(() => {
    if (page === 'panoramica' || page === 'confronto') setAddressParam('gruppo', split === 'holdout' ? '' : split);
  }, [page, split]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() !== 'k' || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return;
      e.preventDefault();
      setMenuOpen(false);
      setSearching((open) => !open);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  useEffect(() => {
    const onHash = () => {
      const next = pageFromHash();
      arrive.current(next);
      setPage(next);
      if (window.location.hash.includes('?')) setVisit((n) => n + 1);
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
    // With a copy in this browser there is nothing to lose.
    if (!(suiteDirty && savedAt === null) && !reviewDirty) return;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [suiteDirty, savedAt, reviewDirty]);

  const go = (id: PageID, message: Notice | null = null) => {
    if (pageFromHash() === id) {
      setNotice(message);
      return;
    }
    // Changing page clears old messages, so hand the new one to the listener.
    pending.current = message;
    window.location.hash = id;
  };

  const mark = (step: Step) => {
    if (tour || steps.done.includes(step)) return;
    const next = { ...steps, done: [...steps.done, step] };
    setSteps(next);
    writeSteps(next);
  };

  const closeWelcome = () => {
    setWelcome(false);
    try {
      window.localStorage.setItem(WELCOME, String(Date.now()));
    } catch {
      // isFirstVisit already checked that this works.
    }
  };

  const startTour = async () => {
    closeWelcome();
    if (!suite || busy) return;
    const work = tour?.work ?? { suite, suiteDirty, isExample, split, report, source, baseline };
    const example = await fetch(t('./example.json', './example.en.json'))
      .then((r) => (r.ok ? (r.json() as Promise<Suite>) : null))
      .catch(() => null);
    if (!example) {
      setNotice({
        kind: 'error',
        text: t('Il tour non si è aperto. Riprova tra poco.', 'The tour did not open. Try again in a moment.'),
        action: { label: t('Riprova', 'Try again'), run: () => void startTour() },
      });
      return;
    }
    setTour({ step: 1, work });
    setSuite(example);
    setIsExample(true);
    setSuiteDirty(false);
    setSplit('holdout');
    setReport(null);
    setSource(null);
    setBaseline(null);
    go('panoramica');
  };

  /** Puts back the work of the person, exactly as it was. */
  const leaveTour = () => {
    if (!touring.current) return;
    running.current?.abort('tour');
    const { work } = touring.current;
    setSuite(work.suite);
    setSuiteDirty(work.suiteDirty);
    setIsExample(work.isExample);
    setSplit(work.split);
    setReport(work.report);
    setSource(work.source);
    setBaseline(work.baseline);
    setTour(null);
  };
  const endTour = (done: boolean) => {
    leaveTour();
    if (done) {
      const next = { ...steps, open: true };
      setSteps(next);
      writeSteps(next);
    }
    go('panoramica');
  };
  // The listener of the address is made once, so it reaches the latest version of this through a ref.
  const arrive = useRef<(page: PageID) => void>(() => {});
  arrive.current = (next) => {
    const tour = touring.current;
    if (!tour || tour.step === 0 || next === TOUR_PAGE[tour.step]) return;
    if (tour.step === 3 && next === 'confronto') setTour({ ...tour, step: 4 });
    else leaveTour();
  };

  const updateSuite = (patch: Partial<Suite>) => {
    if (tour) {
      leaveTour();
      // The change was meant for the example. It must not land on a test of the person.
      if (mine) return;
    }
    setSuite((prev) => (prev ? { ...prev, ...patch } : prev));
    setSuiteDirty(true);
    setMine(true);
    setReport(null);
    setSource(null);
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
    leaveTour();
    mark('file');
    setSuite(data);
    setIsExample(false);
    setSplit(['holdout', 'dev', 'live'].find((s) => casesIn(data, s).length > 0) || 'holdout');
    setReport(null);
    setBaseline(null);
    setSuiteDirty(false);
    setMine(true);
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
    leaveTour();
    setMine(true);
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
    if (tour && suite) {
      setSuite(spoil(suite));
      setTour({ ...tour, step: 3 });
    }
  };
  const undoApprove = () => {
    setBaseline(beforeApproval);
    if (tour) setTour({ ...tour, step: 2 });
  };

  const runTest = async (): Promise<boolean> => {
    if (!suite) return false;
    const inTour = tour !== null;
    const failed = (text: string, action?: Notice['action'], title?: string) => {
      leaveTour();
      setNotice({
        kind: 'error',
        title: title || t('Il test non è partito', 'The test did not start'),
        text,
        action: action || { label: t('Riprova', 'Try again'), run: () => void (inTour ? startTour() : runTest()) },
      });
    };
    const body = JSON.stringify({ suite, split, ...(baseline ? { baseline: baseline.report } : {}) });
    const refused = refusedBefore(suite, body);
    if (refused) {
      failed(
        refused,
        { label: t('Salva file', 'Save file'), run: saveSuite },
        t('Test troppo grande per il pannello', 'Test too large for the panel'),
      );
      return false;
    }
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
        body,
      });
      if (!res.ok) {
        const why = (await res.text()).trim();
        if (res.status === 401) {
          failed(
            authToken.trim()
              ? t(
                  'Il server non riconosce il token. Controllalo in Confronto e riprova.',
                  'The server does not know this token. Check it in Compare and try again.',
                )
              : t(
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
          failed(explainRefusal(res.status, why, suite));
        }
        return false;
      }
      setReport((await res.json()) as Report);
      setSource(suite);
      const now = touring.current;
      if (now) setTour({ ...now, step: now.step === 4 ? 5 : 2 });
      else setMine(true);
      go(baseline && startedFrom === 'confronto' ? 'confronto' : 'report');
      return true;
    } catch {
      if (control.signal.reason === 'tour') return false;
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
      return false;
    } finally {
      setBusy(false);
    }
  };

  const stoppedBar = (
    <div role="status">
      {stopped && notice?.kind !== 'error' && (
        <Message kind="warning">
          <p>
            <strong>{t('EvalCircuit si è fermato.', 'EvalCircuit has stopped.')}</strong>{' '}
            {t(
              'Riavvialo dal terminale con "evalcircuit serve". Quello che hai fatto resta qui.',
              'Start it again from the terminal with "evalcircuit serve". Your work stays here.',
            )}
          </p>
        </Message>
      )}
    </div>
  );
  const noticeBar = (
    <div role={notice?.kind === 'error' ? 'alert' : 'status'}>
      {notice && (
        <Message
          kind={notice.kind}
          title={notice.title}
          onClose={() => setNotice(null)}
          action={notice.action && <button onClick={notice.action.run}>{notice.action.label}</button>}
        >
          <p>{notice.text}</p>
        </Message>
      )}
    </div>
  );

  if (!suite) {
    return (
      <main className="start">
        <img src="/evalcircuit.png" alt="EvalCircuit" width="1029" height="137" />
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
        {SPLITS.filter((s) => s !== 'live' || casesIn(suite, s).length > 0).map((s) => {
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
        <button className="primary" onClick={() => void runTest()} disabled={busy || picked === 0}>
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
  const changed = (text: string, undo: () => void) =>
    setNotice({ kind: 'ok', text, action: { label: t('Annulla', 'Undo'), run: () => (undo(), setNotice(null)) } });
  const removed = (what: string, undo: () => void) => changed(t(`Hai rimosso ${what}.`, `You removed ${what}.`), undo);

  const views: Record<Exclude<PageID, 'revisione'>, () => ReactNode> = {
    panoramica: () => (
      <Overview
        suite={suite}
        split={split}
        report={report}
        isExample={isExample && !tour}
        runControls={runControls}
        nextSteps={
          steps.open &&
          !tour && (
            <NextSteps
              steps={steps}
              onFile={() => filePicker.current?.click()}
              onClose={() => {
                const next = { ...steps, open: false };
                setSteps(next);
                writeSteps(next);
              }}
            />
          )
        }
        onOpen={openSuite}
        onUpdate={updateSuite}
        onSave={saveSuite}
        onReport={(f) => openReport(f, 'report')}
      />
    ),
    casi: () => (
      <DatasetStep
        key={visit}
        suite={suite}
        onChange={(cases) => updateSuite({ cases })}
        onRemoved={removed}
        onChanged={changed}
        onAdded={() => mark('case')}
        onOpen={openSuite}
      />
    ),
    varianti: () => <MethodsStep key={visit} suite={suite} onUpdate={updateSuite} onRemoved={removed} />,
    requisiti: () => <LimitsStep suite={suite} onUpdate={(patch) => (mark('limits'), updateSuite(patch))} />,
    report: () => (
      <ReportStep
        key={visit}
        suite={suite}
        source={source}
        report={report}
        approved={report !== null && report === baseline?.report}
        onRun={() => void runTest()}
        busy={busy}
        onApprove={approve}
        onUndoApprove={undoApprove}
        onCommand={() => mark('ci')}
        onSave={saveSuite}
        onApproved={() => baseline && downloadJSON('approved.json', baseline.report)}
        onOpen={(f) => openReport(f, 'report')}
        onDownload={() => report && downloadJSON(`${reportName(report)}.json`, report)}
      />
    ),
    confronto: () => (
      <CompareStep
        baseline={baseline}
        run={report && { report, suite: source }}
        busy={busy}
        onRun={() => void runTest()}
        authToken={authToken}
        session={session}
        inTerminal={inTerminal}
        runControls={runControls}
        onToken={setAuthToken}
        onBaseline={(f) => openReport(f, 'baseline')}
        onClear={() => setBaseline(null)}
      />
    ),
  };

  const languages = (
    <LanguagePicker
      onChange={(next) => {
        setLang(next);
        setLanguage(next);
      }}
    />
  );
  const inside = (page: PageID, name: string, value: string) => () => {
    window.location.hash = `${page}?${name}=${encodeURIComponent(value)}`;
  };
  const places: Entry[] = PAGES.map((p) => ({
    group: t('Pagine', 'Pages'),
    label: p.label(),
    icon: p.icon,
    run: () => go(p.id),
  }));
  const commands: Entry[] = [
    ...(inTerminal || busy || picked === 0
      ? []
      : [{ label: t('Esegui test', 'Run test'), icon: 'report' as const, run: () => void runTest() }]),
    { label: t('Apri file', 'Open file'), icon: 'up' as const, run: () => filePicker.current?.click() },
    { label: t('Salva file', 'Save file'), icon: 'down' as const, run: saveSuite },
    { label: t('Aspetto', 'Appearance'), icon: 'look' as const, run: () => setDialog('look') },
    { label: t('Fai il tour', 'Take the tour'), icon: 'help' as const, run: () => void startTour() },
    { label: t('Aiuto', 'Help'), icon: 'help' as const, run: () => setDialog('help') },
  ].map((c) => ({ ...c, group: t('Comandi', 'Commands') }));
  // With thousands of cases this list costs time, so it is made only while someone is searching.
  const records = (): Entry[] => [
    ...suite.cases.map((c) => ({
      group: t('Casi', 'Cases'),
      label: c.id,
      hint: caseQuestion(c).slice(0, 140),
      icon: 'cases' as const,
      run: inside('casi', 'caso', c.id),
    })),
    ...suite.variants.map((v) => ({
      group: t('Varianti', 'Variants'),
      label: v.id,
      hint: v.model || undefined,
      icon: 'methods' as const,
      run: inside('varianti', 'variante', v.id),
    })),
    ...suite.graders.map((g) => ({
      group: t('Controlli', 'Checks'),
      label: g.id,
      icon: 'review' as const,
      run: inside('varianti', 'controllo', g.id),
    })),
  ];

  const access = accessLine(session);

  return (
    <div className="shell">
      {welcome && <Welcome languages={languages} onStart={() => void startTour()} onSkip={closeWelcome} />}
      {tour && tour.step > 0 && <TourCard step={tour.step as Exclude<TourStep, 0>} busy={busy} onEnd={endTour} />}
      {dialog === 'look' && <Look onClose={() => setDialog(null)} />}
      {dialog === 'help' && <Help onClose={() => setDialog(null)} onTour={() => void startTour()} />}
      {searching && (
        <Palette
          entries={[...places, ...commands, ...records()]}
          first={places.length + commands.length}
          onClose={() => setSearching(false)}
        />
      )}
      <input
        ref={filePicker}
        type="file"
        accept=".json,application/json"
        hidden
        onChange={(e) => {
          const file = e.target.files?.[0];
          e.target.value = '';
          if (file) void openSuite(file);
        }}
      />
      <a className="skip" href="#contenuto" onClick={(e) => (e.preventDefault(), main.current?.focus())}>
        {t('Vai al contenuto', 'Skip to content')}
      </a>
      <ScrollMap marks={MARKS} />
      {menuOpen && <div className="scrim" onClick={() => setMenuOpen(false)} />}
      <aside className={menuOpen ? 'open' : undefined}>
        <div className="brand">
          <img src="/evalcircuit.png" alt="EvalCircuit" width="1029" height="137" />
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
          <button
            className="find"
            onClick={() => {
              setMenuOpen(false);
              setSearching(true);
            }}
          >
            <Icon name="search" />
            {t('Cerca', 'Search')}
            <kbd aria-hidden="true">{SHORTCUT}</kbd>
          </button>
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
            {mine && savedAt !== undefined && (
              <small>
                {savedAt
                  ? t(`Bozza salvata qui alle ${clock(savedAt)}`, `Draft saved here at ${clock(savedAt)}`)
                  : t('Bozza non salvata: usa Salva file', 'Draft not saved: use Save file')}
                {savedAt && !resultsKept && t('. Report troppo grande: scaricalo', '. Report too large: download it')}
              </small>
            )}
            {access && <small className={session === 'refused' ? 'bad' : undefined}>{access}</small>}
          </div>
          <div className="extras">
            <button onClick={() => (setMenuOpen(false), setDialog('look'))}>
              <Icon name="look" />
              {t('Aspetto', 'Appearance')}
            </button>
            <button onClick={() => (setMenuOpen(false), setDialog('help'))}>
              <Icon name="help" />
              {t('Aiuto', 'Help')}
            </button>
          </div>
        </div>
        {languages}
      </aside>
      <main ref={main} id="contenuto" tabIndex={-1} inert={menuOpen}>
        {stoppedBar}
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

applyLook();
createRoot(document.getElementById('root')!).render(<App />);
