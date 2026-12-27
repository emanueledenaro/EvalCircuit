import { useEffect, useState } from 'react';
import { number, t } from './i18n';
import { Suite } from './types';

export const MOST_BYTES = 4 * 1024 * 1024;
export const MOST_TRIALS = 5000;

export type Session = { access: 'open' | 'token'; role?: 'viewer' | 'runner' | 'admin'; can_run: boolean };

/** Who the server thinks is asking. `null` while unknown, `'refused'` when the token is wrong. */
export function useSession(token: string): Session | 'refused' | null {
  const [session, setSession] = useState<Session | 'refused' | null>(null);
  useEffect(() => {
    const control = new AbortController();
    const clean = token.trim();
    // Waits for the end of typing: each wrong token is written in the audit log.
    const timer = setTimeout(
      () => {
        fetch('/api/session', {
          signal: control.signal,
          headers: clean ? { Authorization: `Bearer ${clean}` } : {},
        })
          .then(async (r) => setSession(r.status === 401 ? 'refused' : r.ok ? ((await r.json()) as Session) : null))
          .catch(() => {});
      },
      clean ? 700 : 0,
    );
    return () => {
      clearTimeout(timer);
      control.abort();
    };
  }, [token]);
  return session;
}

/** Whether the program has stopped answering. One missed answer is not enough to say so. */
export function useStopped(): boolean {
  const [stopped, setStopped] = useState(false);
  useEffect(() => {
    let timer = 0;
    let missed = 0;
    let over = false;
    const ask = async () => {
      clearTimeout(timer);
      if (document.visibilityState === 'visible') {
        const alive = await fetch('/healthz', { cache: 'no-store' }).then(
          (r) => r.ok,
          () => false,
        );
        if (over) return;
        missed = alive ? 0 : missed + 1;
        setStopped(missed > 1);
      }
      timer = window.setTimeout(ask, missed ? 3000 : 20_000);
    };
    const back = () => document.visibilityState === 'visible' && void ask();
    timer = window.setTimeout(ask, 20_000);
    document.addEventListener('visibilitychange', back);
    window.addEventListener('offline', back);
    return () => {
      over = true;
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', back);
      window.removeEventListener('offline', back);
    };
  }, []);
  return stopped;
}

export const trialsOf = (suite: Suite) => suite.cases.length * suite.variants.length * suite.repeats;

const tooMany = (n: number) =>
  t(
    `Il pannello prova al massimo ${number(MOST_TRIALS)} risposte per volta e qui sono ${number(n)}: casi per varianti per ripetizioni. Riduci le ripetizioni o i casi, oppure usa il terminale.`,
    `The panel tries at most ${number(MOST_TRIALS)} answers at a time and these are ${number(n)}: cases by variants by repeats. Use fewer repeats or cases, or use the terminal.`,
  );
const tooLarge = (bytes: number) =>
  t(
    `Il test pesa ${number(bytes / 1024 / 1024, { maximumFractionDigits: 1 })} MB e il pannello arriva a 4 MB. Salva il file e lancialo dal terminale con "evalcircuit run --config suite.json".`,
    `The test is ${number(bytes / 1024 / 1024, { maximumFractionDigits: 1 })} MB and the panel stops at 4 MB. Save the file and run it from the terminal with "evalcircuit run --config suite.json".`,
  );

/** What would be refused, said before sending it. */
export function refusedBefore(suite: Suite, body: string): string | null {
  const trials = trialsOf(suite);
  if (trials > MOST_TRIALS) return tooMany(trials);
  // Counted in bytes, because an accent takes two.
  const bytes = new TextEncoder().encode(body).length;
  return bytes > MOST_BYTES ? tooLarge(bytes) : null;
}

/** The server answers in short English for scripts. A person needs what happened and what to do. */
export function explainRefusal(status: number, why: string, suite: Suite): string {
  if (status === 403 && why.includes('role'))
    return t(
      'Il tuo token può solo leggere. Per eseguire i test serve un token con ruolo runner o admin: chiedilo a chi gestisce il server.',
      'Your token can only read. Running tests needs a token with the runner or admin role: ask whoever manages the server.',
    );
  if (status === 403)
    return t(
      `EvalCircuit non accetta richieste da questo indirizzo. Apri il pannello dall'indirizzo che il terminale mostra all'avvio.`,
      'EvalCircuit does not accept requests from this address. Open the panel from the address the terminal shows at start.',
    );
  if (status === 413) return tooLarge(MOST_BYTES);
  if (status === 503)
    return t(
      'Ci sono già altri test in corso. Aspetta qualche secondo e riprova.',
      'Other tests are already running. Wait a few seconds and try again.',
    );
  if (why.includes('max 5000')) return tooMany(trialsOf(suite));
  if (why.includes('CLI for'))
    return t(
      'Questo test chiama modelli dal vivo, quindi parte solo dal terminale. Trovi il comando in Panoramica.',
      'This test calls live models, so it only starts from the terminal. The command is in Overview.',
    );
  if (why.includes('deadline') || why.includes('canceled'))
    return t(
      'Il test è durato troppo e si è fermato. Prova meno casi per volta, oppure usa il terminale.',
      'The test took too long and stopped. Try fewer cases at a time, or use the terminal.',
    );
  if (why.includes('audit'))
    return t(
      'Il server non è riuscito a scrivere il registro, quindi non ha consegnato il risultato. Controlla lo spazio su disco del server.',
      'The server could not write its log, so it did not hand over the result. Check the disk space of the server.',
    );
  return t(
    `Nel test c'è qualcosa da correggere. EvalCircuit dice, in inglese: "${why}".`,
    `Something in the test needs fixing. EvalCircuit says: "${why}".`,
  );
}
