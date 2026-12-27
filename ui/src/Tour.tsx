import { CSSProperties, ReactNode, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { t } from './i18n';
import { Step, Steps, STEPS } from './steps';
import { Suite } from './types';
import { Icon, Owl } from './ui';
import type { PageID } from './main';

/** 0 is the welcome, 1 to 4 are the actions, 5 is what came out of them. */
export type TourStep = 0 | 1 | 2 | 3 | 4 | 5;
const ACTIONS = 4;

/** Where each step happens. Going elsewhere ends the tour. */
export const TOUR_PAGE: Record<Exclude<TourStep, 0>, PageID> = {
  1: 'panoramica',
  2: 'report',
  3: 'report',
  4: 'confronto',
  5: 'confronto',
};

/** The mistake the tour hides in the new version: one right answer becomes wrong. */
export function spoil(suite: Suite): Suite {
  return {
    ...suite,
    cases: suite.cases.map((c) =>
      c.id === '004' && c.replay?.candidate
        ? { ...c, replay: { ...c.replay, candidate: { ...c.replay.candidate, output: { sku: 'C50', quantity: 50 } } } }
        : c,
    ),
  };
}

export function Welcome({
  languages,
  onStart,
  onSkip,
}: {
  languages: ReactNode;
  onStart: () => void;
  onSkip: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const start = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    dialog.current!.showModal();
    start.current!.focus();
  }, []);
  return (
    <dialog ref={dialog} className="welcome" aria-labelledby="welcome" onClose={onSkip}>
      {languages}
      <Owl />
      <h1 id="welcome">{t('Ti diamo il benvenuto in EvalCircuit', 'Welcome to EvalCircuit')}</h1>
      <p>
        {t(
          'Hai cambiato un prompt o un modello? Scopri cosa si è rotto prima dei tuoi utenti.',
          'Changed a prompt or a model? Find out what broke before your users do.',
        )}
      </p>
      <div className="actions">
        <button ref={start} className="primary" onClick={onStart}>
          {t('Prova ora', 'Try it now')}
        </button>
        <button onClick={onSkip}>{t('Salta', 'Skip')}</button>
      </div>
      <small>
        {t('4 clic su un esempio pronto. Non costa niente.', '4 clicks on a ready example. It costs nothing.')}
      </small>
    </dialog>
  );
}

type Say = { target: string; title: string; text: string };
const say = (step: Exclude<TourStep, 0>): Say =>
  ({
    1: {
      target: '.run .primary',
      title: t('Premi "Esegui test"', 'Press "Run test"'),
      text: t(
        'Confronta la versione di oggi con quella nuova. Le risposte sono registrate: non spendi niente.',
        "It compares today's version with the new one. The answers are recorded: you spend nothing.",
      ),
    },
    2: {
      target: '.approval .primary',
      title: t('Approva il risultato', 'Approve the result'),
      text: t(
        'La nuova passa, quella di oggi sbaglia 2 casi critici. Approvala: diventa il tuo riferimento.',
        "The new one passes, today's gets 2 critical cases wrong. Approve it: it becomes your reference.",
      ),
    },
    3: {
      target: '.approval .primary',
      title: t('Vai al confronto', 'Go to compare'),
      text: t(
        'Ora abbiamo peggiorato apposta una risposta. Vediamo se EvalCircuit se ne accorge.',
        'We have just made one answer worse on purpose. Let us see if EvalCircuit notices.',
      ),
    },
    4: {
      target: '.run .primary',
      title: t('Ripeti lo stesso test', 'Run the same test again'),
      text: t(
        'È quello che succede quando una modifica rompe qualcosa senza che si veda.',
        'This is what happens when a change breaks something and nobody sees it.',
      ),
    },
    5: {
      target: '.verdict',
      title: t('Rilascio bloccato, in tempo', 'Release blocked, in time'),
      text: t(
        'Una risposta da 2 è diventata 50. EvalCircuit l’ha trovata e ti mostra quale, qui sotto.',
        'An answer went from 2 to 50. EvalCircuit found it and shows you which one, just below.',
      ),
    },
  })[step];

/** How long to look for the button to press before giving up. */
const PATIENCE = 4000;

/** Points at the real button. The page stays readable and works as always: only the real action moves on. */
export function TourCard({
  step,
  busy,
  onEnd,
}: {
  step: Exclude<TourStep, 0>;
  busy: boolean;
  onEnd: (done: boolean) => void;
}) {
  const card = useRef<HTMLDivElement>(null);
  const [box, setBox] = useState<CSSProperties | null>(null);
  const [place, setPlace] = useState<CSSProperties>({});
  const { target, title, text } = say(step);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && !document.querySelector('dialog[open]') && onEnd(false);
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  });

  // Follows the button frame by frame: the page may still be arriving, or be scrolled.
  useLayoutEffect(() => {
    let frame = 0;
    let last = '';
    let seen = 0;
    const from = performance.now();
    const follow = () => {
      frame = requestAnimationFrame(follow);
      const el = document.querySelector<HTMLElement>(`main ${target}`);
      if (!el || !card.current) {
        if (!seen && !busy && performance.now() - from > PATIENCE) onEnd(false);
        return;
      }
      seen ||= performance.now();
      // For a moment, because a page that has just opened goes back to its top.
      if (performance.now() - seen < 400) {
        const r = el.getBoundingClientRect();
        if (r.top < 80 || r.bottom > window.innerHeight - 200) el.scrollIntoView({ block: 'center' });
      }
      const r = el.getBoundingClientRect();
      const w = window.innerWidth;
      const h = window.innerHeight;
      const c = card.current.getBoundingClientRect();
      const lit = { top: r.top - 8, left: r.left - 8, width: r.width + 16, height: r.height + 16 };
      let where: CSSProperties = {};
      if (w >= 720) {
        const below = r.bottom + 24;
        const top = below + c.height <= h - 16 ? below : Math.max(16, r.top - 24 - c.height);
        where = { top, left: Math.min(Math.max(16, r.right - c.width), w - c.width - 32) };
      }
      const now = JSON.stringify([lit, where]);
      if (now === last) return;
      last = now;
      setBox(lit);
      setPlace(where);
    };
    follow();
    return () => cancelAnimationFrame(frame);
  }, [step, busy]);

  const done = step > ACTIONS;
  return (
    <>
      {box && !busy && <div className="light" style={box} />}
      <div ref={card} className="card" style={place} role="region" aria-label={t('Tour guidato', 'Guided tour')}>
        <div className="parts" aria-hidden="true">
          {Array.from({ length: ACTIONS }, (_, i) => (
            <i key={i} className={i < step ? 'on' : undefined} />
          ))}
        </div>
        <div aria-live="polite">
          <h2>{title}</h2>
          <p>{text}</p>
        </div>
        <div className="end">
          <span className="muted">
            {done ? t('Fatto', 'Done') : t(`${step} di ${ACTIONS}`, `${step} of ${ACTIONS}`)}
          </span>
          {done ? (
            <button className="primary" onClick={() => onEnd(true)}>
              {t('Inizia a usarlo', 'Start using it')}
            </button>
          ) : (
            <button className="quiet" onClick={() => onEnd(false)}>
              {t('Salta', 'Skip')}
            </button>
          )}
        </div>
      </div>
    </>
  );
}

/** What to do after the tour. It ticks itself and goes away with one click. */
export function NextSteps(props: { steps: Steps; onFile: () => void; onClose: () => void }) {
  const { steps, onFile, onClose } = props;
  const text: Record<Step, [string, string]> = {
    file: [t('Apri il tuo file di test', 'Open your test file'), '#panoramica'],
    case: [t('Aggiungi un caso da un errore vero', 'Add a case from a real mistake'), '#casi'],
    limits: [t('Scegli i tuoi requisiti', 'Choose your requirements'), '#requisiti'],
    ci: [t('Blocca i rilasci in automatico', 'Block releases automatically'), '#report?comando=ci'],
  };
  return (
    <section className="panel next">
      <div className="head">
        <h2>{t('Prossimi passi', 'Next steps')}</h2>
        <span className="muted">
          {t(`${steps.done.length} di ${STEPS.length} fatti`, `${steps.done.length} of ${STEPS.length} done`)}
        </span>
        <button className="plain" aria-label={t('Chiudi i prossimi passi', 'Close next steps')} onClick={onClose}>
          <Icon name="close" />
        </button>
      </div>
      <ul>
        {STEPS.map((s) => {
          const done = steps.done.includes(s);
          return (
            <li key={s} className={done ? 'done' : undefined}>
              <span className="tick" aria-hidden="true">
                {done && <Icon name="review" />}
              </span>
              {done ? (
                <span>{text[s][0]}</span>
              ) : s === 'file' ? (
                <button onClick={onFile}>{text[s][0]}</button>
              ) : (
                <a href={text[s][1]}>{text[s][0]}</a>
              )}
              {done && <span className="sr">{t('fatto', 'done')}</span>}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
