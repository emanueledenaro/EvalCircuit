import { useState } from 'react';
import { t } from '../i18n';
import { Suite, unsafeInTerminal } from '../types';

/** A command built from the suite. It is not shown when a value of the suite could run something else. */
export function SuiteCommand({ suite, text, primary }: { suite: Suite; text: string; primary?: boolean }) {
  const unsafe = unsafeInTerminal(suite);
  if (unsafe === null) return <Command text={text} primary={primary} />;
  return (
    <div className="notice error" role="alert">
      <div>
        <h2>{t('Comando non mostrato', 'Command not shown')}</h2>
        <p>
          {t(
            `Questo file contiene un nome o un indirizzo che nel terminale potrebbe eseguire altro: "${unsafe.slice(0, 80)}". Correggilo in Varianti e controlli. Se il file arriva da altri, non fidarti.`,
            `This file has a name or an address that could run something else in the terminal: "${unsafe.slice(0, 80)}". Correct it in Variants and checks. If the file came from someone else, do not trust it.`,
          )}
        </p>
      </div>
    </div>
  );
}

export function Command({ text, primary }: { text: string; primary?: boolean }) {
  const [state, setState] = useState<'idle' | 'ok' | 'failed'>('idle');
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setState('ok');
    } catch {
      setState('failed');
    }
    setTimeout(() => setState('idle'), 2500);
  };
  return (
    <div className="command">
      <pre tabIndex={0} aria-label={t('Comando da terminale', 'Terminal command')}>
        {text}
      </pre>
      <button className={primary ? 'primary' : undefined} onClick={copy}>
        <span aria-live="polite">
          {
            {
              idle: t('Copia comando', 'Copy command'),
              ok: t('Copiato', 'Copied'),
              failed: t('Copia non riuscita: seleziona il testo', 'Copy failed: select the text'),
            }[state]
          }
        </span>
      </button>
    </div>
  );
}
