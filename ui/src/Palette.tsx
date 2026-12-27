import { useEffect, useMemo, useRef, useState } from 'react';
import { t } from './i18n';
import { score } from './search';
import { Icon, IconName } from './ui';

export type Entry = { group: string; label: string; hint?: string; icon: IconName; run: () => void };

/** Enough to choose from without scrolling for long. */
const LONGEST = 24;

export const SHORTCUT = /Mac|iPhone|iPad/.test(typeof navigator === 'undefined' ? '' : navigator.platform)
  ? '⌘K'
  : 'Ctrl K';

/** Finds pages, actions and what is inside the test. Entries without words typed are the ones marked as first. */
export function Palette({ entries, first, onClose }: { entries: Entry[]; first: number; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const [query, setQuery] = useState('');
  const [at, setAt] = useState(0);

  useEffect(() => {
    dialog.current!.showModal();
  }, []);

  const found = useMemo(() => {
    if (query.trim() === '') return entries.slice(0, first);
    const best = entries
      .map((entry) => ({ entry, points: score(query, `${entry.label} ${entry.hint || ''}`) }))
      .filter((x) => x.points > 0)
      .sort((a, b) => b.points - a.points)
      .slice(0, LONGEST)
      .map((x) => x.entry);
    // Kept together by group, in the order of the best answer of each.
    const groups = [...new Set(best.map((e) => e.group))];
    return groups.flatMap((g) => best.filter((e) => e.group === g));
  }, [query, entries, first]);

  const choose = (entry: Entry | undefined) => {
    if (!entry) return;
    onClose();
    entry.run();
  };
  const move = (to: number) => {
    const next = (to + found.length) % found.length;
    setAt(next);
    list.current?.querySelectorAll('[role=option]')[next]?.scrollIntoView({ block: 'nearest' });
  };

  return (
    <dialog
      ref={dialog}
      className="palette"
      aria-label={t('Cerca o esegui', 'Search or run')}
      onClose={onClose}
      onClick={(e) => e.target === dialog.current && onClose()}
    >
      <div className="ask">
        <Icon name="search" />
        <input
          role="combobox"
          aria-expanded="true"
          aria-controls="found"
          aria-activedescendant={found[at] ? `found-${at}` : undefined}
          aria-label={t('Cerca una pagina, un caso o un comando', 'Find a page, a case or a command')}
          placeholder={t('Cerca una pagina, un caso o un comando', 'Find a page, a case or a command')}
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setAt(0);
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') choose(found[at]);
            else if (e.key === 'ArrowDown' && found.length) move(at + 1);
            else if (e.key === 'ArrowUp' && found.length) move(at - 1);
            else return;
            e.preventDefault();
          }}
        />
        <button className="plain" aria-label={t('Chiudi ricerca', 'Close search')} onClick={onClose}>
          <Icon name="close" />
        </button>
      </div>
      <div ref={list} id="found" role="listbox" aria-label={t('Risultati', 'Results')} className="found">
        {found.map((entry, i) => (
          <div key={`${entry.group}-${entry.label}-${i}`} role="presentation">
            {entry.group !== found[i - 1]?.group && (
              <span className="group" role="presentation">
                {entry.group}
              </span>
            )}
            <button
              id={`found-${i}`}
              type="button"
              role="option"
              tabIndex={-1}
              aria-selected={i === at}
              onMouseMove={() => i !== at && setAt(i)}
              onClick={() => choose(entry)}
            >
              <Icon name={entry.icon} />
              <span>
                <strong>{entry.label}</strong>
                {entry.hint && <small>{entry.hint}</small>}
              </span>
            </button>
          </div>
        ))}
      </div>
      <p role="status" className={found.length ? 'sr' : 'muted none'}>
        {found.length
          ? t(`${found.length} risultati`, `${found.length} results`)
          : t(
              `Niente per "${query}". Prova con il nome di un caso o di una pagina.`,
              `Nothing for "${query}". Try the name of a case or a page.`,
            )}
      </p>
    </dialog>
  );
}
