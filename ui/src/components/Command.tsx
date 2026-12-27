import { useState } from 'react';
import { t } from '../i18n';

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
