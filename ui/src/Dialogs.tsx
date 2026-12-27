import { ReactNode, useEffect, useRef, useState } from 'react';
import { t } from './i18n';
import { DENSITIES, density, setDensity, setTheme, theme, THEMES } from './look';
import { SHORTCUT } from './Palette';
import { Icon } from './ui';

/** A small window over the page. Escape, the cross and a click outside all close it. */
function Window({ title, children, onClose }: { title: string; children: ReactNode; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => dialog.current!.showModal(), []);
  return (
    <dialog
      ref={dialog}
      className="window"
      aria-label={title}
      onClose={onClose}
      onClick={(e) => e.target === dialog.current && onClose()}
    >
      <div className="inside">
        <div className="head">
          <h2>{title}</h2>
          <button className="plain" aria-label={t('Chiudi', 'Close')} onClick={onClose}>
            <Icon name="close" />
          </button>
        </div>
        {children}
      </div>
    </dialog>
  );
}

export function Look({ onClose }: { onClose: () => void }) {
  const [now, setNow] = useState({ theme: theme(), density: density() });
  const themes = { auto: t('Sistema', 'System'), light: t('Chiaro', 'Light'), dark: t('Scuro', 'Dark') };
  const tight = { comfortable: t('Comoda', 'Comfortable'), compact: t('Compatta', 'Compact') };
  return (
    <Window title={t('Aspetto', 'Appearance')} onClose={onClose}>
      <div className="field" role="group" aria-label={t('Tema', 'Theme')}>
        <span>{t('Tema', 'Theme')}</span>
        <div className="segments">
          {THEMES.map((x) => (
            <button key={x} aria-pressed={now.theme === x} onClick={() => (setTheme(x), setNow({ ...now, theme: x }))}>
              {themes[x]}
            </button>
          ))}
        </div>
      </div>
      <div className="field" role="group" aria-label={t('Elenchi e tabelle', 'Lists and tables')}>
        <span>{t('Elenchi e tabelle', 'Lists and tables')}</span>
        <div className="segments">
          {DENSITIES.map((x) => (
            <button
              key={x}
              aria-pressed={now.density === x}
              onClick={() => (setDensity(x), setNow({ ...now, density: x }))}
            >
              {tight[x]}
            </button>
          ))}
        </div>
        <small>
          {t(
            'Compatta mostra più righe. Vale con il mouse: sul telefono le righe restano comode da toccare.',
            'Compact shows more rows. It applies with a mouse: on a phone rows stay easy to touch.',
          )}
        </small>
      </div>
    </Window>
  );
}

const GUIDE = 'https://github.com/emanueledenaro/EvalCircuit#readme';

export function Help({ onClose, onTour }: { onClose: () => void; onTour: () => void }) {
  const keys = [
    [SHORTCUT, t('Cerca una pagina, un caso o un comando', 'Find a page, a case or a command')],
    ['1  2', t('Giusta o Sbagliata, in Revisione umana', 'Right or Wrong, in Human review')],
    ['←  →', t('Caso prima o dopo, in Revisione umana', 'Previous or next case, in Human review')],
    ['↑  ↓', t('Aumenta o riduci un numero', 'Raise or lower a number')],
  ];
  return (
    <Window title={t('Aiuto', 'Help')} onClose={onClose}>
      <p className="muted">
        {t(
          'Il tour usa una copia dell’esempio: il tuo lavoro non cambia.',
          'The tour uses a copy of the example: your work does not change.',
        )}
      </p>
      <div className="actions">
        <button className="primary" onClick={() => (onClose(), onTour())}>
          {t('Fai il tour', 'Take the tour')}
        </button>
        <a className="button" href={GUIDE} target="_blank" rel="noreferrer">
          {t('Apri la guida (in inglese)', 'Open the guide')}
        </a>
      </div>
      <dl className="keys">
        {keys.map(([key, what]) => (
          <div key={key}>
            <dt>
              <kbd>{key}</kbd>
            </dt>
            <dd>{what}</dd>
          </div>
        ))}
      </dl>
    </Window>
  );
}
