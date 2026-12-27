import { Message, useCopy } from '../ui';
import { t } from '../i18n';
import { Suite, unsafeInTerminal } from '../types';

type Props = { text: string; label?: 'file'; primary?: boolean; onCopied?: () => void };

/** A command built from the suite. It is not shown when a value of the suite could run something else. */
export function SuiteCommand({ suite, ...command }: Props & { suite: Suite }) {
  const unsafe = unsafeInTerminal(suite);
  if (unsafe === null) return <Command {...command} />;
  return (
    <Message kind="error" role="alert" title={t('Comando non mostrato', 'Command not shown')}>
      <p>
        {t(
          `Questo file contiene un nome o un indirizzo che nel terminale potrebbe eseguire altro: "${unsafe.slice(0, 80)}". Correggilo in Varianti e controlli. Se il file arriva da altri, non fidarti.`,
          `This file has a name or an address that could run something else in the terminal: "${unsafe.slice(0, 80)}". Correct it in Variants and checks. If the file came from someone else, do not trust it.`,
        )}
      </p>
    </Message>
  );
}

export function Command({ text, label, primary, onCopied }: Props) {
  const [state, copy] = useCopy();
  return (
    <div className="command">
      <pre
        tabIndex={0}
        aria-label={label ? t('Testo del file', 'Text of the file') : t('Comando da terminale', 'Terminal command')}
      >
        {text}
      </pre>
      <button className={primary ? 'primary' : undefined} onClick={() => (void copy(text), onCopied?.())}>
        <span aria-live="polite">
          {
            {
              idle: label ? t('Copia testo', 'Copy text') : t('Copia comando', 'Copy command'),
              ok: t('Copiato', 'Copied'),
              failed: t('Copia non riuscita: seleziona il testo', 'Copy failed: select the text'),
            }[state]
          }
        </span>
      </button>
    </div>
  );
}
