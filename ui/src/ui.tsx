import { KeyboardEvent, ReactNode, useEffect, useId, useRef, useState } from 'react';
import { Lang, lang, number, t } from './i18n';

const PATHS = {
  overview: 'M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z',
  cases: 'M5 4h14v16H5zM8 9h8M8 13h8M8 17h5',
  methods: 'M12 3 3 8l9 5 9-5zM3 12l9 5 9-5M3 16l9 5 9-5',
  limits: 'M4 7h6m4 0h6M4 17h10m4 0h2M10 4v6M14 14v6',
  report: 'M4 4v16h16M9 16v-5M14 16V7M19 16v-3',
  compare: 'M4 7h13l-3-3m3 3-3 3M20 17H7l3 3m-3-3 3-3',
  review: 'M4 12l5 5L20 6',
  pencil: 'M4 20l1-5L16 4l4 4L9 19zM13 7l4 4',
  down: 'M12 4v11m-5-5 5 5 5-5M4 20h16',
  up: 'M12 15V4m-5 5 5-5 5 5M4 20h16',
  chevron: 'M6 9l6 6 6-6',
  plus: 'M12 5v14M5 12h14',
  minus: 'M5 12h14',
  close: 'M6 6l12 12M18 6 6 18',
  search: 'M10.5 4a6.5 6.5 0 1 1 0 13 6.5 6.5 0 0 1 0-13M15.5 15.5 21 21',
  trash: 'M4 7h16M9 7V4h6v3M6.5 7l1 13h9l1-13M10 11v5M14 11v5',
  menu: 'M4 7h16M4 12h16M4 17h16',
  copy: 'M9 9h11v11H9zM15 9V4H4v11h5',
  look: 'M12 4a8 8 0 1 0 0 16zM12 4a8 8 0 0 1 0 16',
  help: 'M8.5 9a3.5 3.5 0 1 1 5 3.2c-1 .5-1.5 1.1-1.5 2.3M12 18.5v.5',
};
export type IconName = keyof typeof PATHS;

export function Icon({ name }: { name: IconName }) {
  return (
    <svg className={`icon ${name}`} aria-hidden="true" viewBox="0 0 24 24">
      <path d={PATHS[name]} />
    </svg>
  );
}

/** The owl from the logo. It appears where the program works on a test or gives its result. */
export function Owl() {
  return (
    <svg className="owl" aria-hidden="true" viewBox="2 12 60 39">
      <path
        fillRule="evenodd"
        d="M3 13 23 21H42L61 13 53 25 57 34V40L48 50H33L39 37 37 38 32 46 27 38 25 37 31 50H16L7 40V34L11 25ZM15 27V33Q18 41 25 37ZM49 27V33Q46 41 39 37Z"
      />
      <path className="lid" d="M15 27V33Q18 41 25 37Z" />
      <path className="lid" d="M49 27V33Q46 41 39 37Z" />
    </svg>
  );
}

/** On a phone only the first word shows. Screen readers always get the whole text. */
export function FirstWord({ text }: { text: string }) {
  const cut = text.indexOf(' ');
  return (
    <span>
      {text.slice(0, cut)}
      <span className="rest">{text.slice(cut)}</span>
    </span>
  );
}

export function FileButton(props: {
  label: ReactNode;
  onFile: (file: File) => void;
  disabled?: boolean;
  primary?: boolean;
}) {
  return (
    <label className={props.primary ? 'file primary' : 'file'}>
      <Icon name="up" />
      {props.label}
      <input
        type="file"
        accept=".json,application/json"
        disabled={props.disabled}
        onChange={(e) => {
          const file = e.target.files?.[0];
          // Clearing first lets the same file be chosen twice in a row.
          e.target.value = '';
          if (file) props.onFile(file);
        }}
      />
    </label>
  );
}

export type Option = { value: string; label: string; hint?: string };

/** A dropdown that can explain each choice, which a native select cannot. */
export function Pick(props: {
  label: string;
  value: string;
  options: Option[];
  inline?: boolean;
  onChange: (value: string) => void;
}) {
  const { label, value, options, onChange } = props;
  const [open, setOpen] = useState(false);
  const id = useId();
  const button = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const current = options.find((o) => o.value === value);

  useEffect(() => {
    if (!open) return;
    const items = list.current!;
    (items.querySelector<HTMLElement>('[aria-selected="true"]') || (items.firstElementChild as HTMLElement)).focus();
  }, [open]);

  const close = () => {
    setOpen(false);
    button.current?.focus();
  };
  const onKeys = (e: KeyboardEvent) => {
    const items = [...list.current!.querySelectorAll<HTMLElement>('[role="option"]')];
    const at = items.indexOf(document.activeElement as HTMLElement);
    const next = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: items.length - 1 }[e.key];
    if (e.key === 'Escape') close();
    else if (next === undefined) return;
    else items[Math.max(0, Math.min(items.length - 1, next))].focus();
    e.preventDefault();
  };

  return (
    <div
      className={props.inline ? 'field pick inline' : 'field pick'}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget)) setOpen(false);
      }}
    >
      <span id={`${id}-label`}>{label}</span>
      <button
        ref={button}
        type="button"
        // Safari gives focus to a clicked button only when tabIndex is explicit.
        tabIndex={0}
        className="picker"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-labelledby={`${id}-label ${id}-value`}
        onClick={() => setOpen(!open)}
        onKeyDown={(e) => {
          if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
          e.preventDefault();
          setOpen(true);
        }}
      >
        <span id={`${id}-value`}>{current?.label ?? value}</span>
        <Icon name="chevron" />
      </button>
      {open && (
        <div ref={list} role="listbox" aria-labelledby={`${id}-label`} className="options" onKeyDown={onKeys}>
          {options.map((o) => (
            <button
              key={o.value}
              type="button"
              role="option"
              tabIndex={-1}
              aria-selected={o.value === value}
              onClick={() => {
                if (o.value !== value) onChange(o.value);
                close();
              }}
            >
              <Icon name="review" />
              <span>
                <strong>{o.label}</strong>
                {o.hint && <small>{o.hint}</small>}
              </span>
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

/** Every message has the same shape: mark, text, its action right after the text, close in the corner. */
export function Message(props: {
  kind: 'ok' | 'info' | 'warning' | 'error';
  title?: string;
  children: ReactNode;
  action?: ReactNode;
  onClose?: () => void;
  role?: string;
}) {
  const { kind, title, children, action, onClose, role } = props;
  return (
    <div className={`notice ${kind}`} role={role}>
      <span className="mark" aria-hidden="true">
        {kind === 'ok' ? <Icon name="review" /> : kind === 'info' ? 'i' : '!'}
      </span>
      <div className="say">
        <div>
          {title && <h2>{title}</h2>}
          {children}
        </div>
        {action}
      </div>
      {onClose && (
        <button className="plain" aria-label={t('Chiudi messaggio', 'Close message')} onClick={onClose}>
          <Icon name="close" />
        </button>
      )}
    </div>
  );
}

/** Last row of an open item. Removing stays apart from the fields, on the far side. */
export function EditorFoot(props: { children?: ReactNode; label: string; onRemove?: () => void }) {
  if (!props.children && !props.onRemove) return null;
  return (
    <div className="foot">
      {props.children}
      {props.onRemove && (
        <button className="danger" onClick={props.onRemove}>
          <Icon name="trash" />
          {props.label}
        </button>
      )}
    </div>
  );
}

/** First thing a person sees where there is nothing to show yet: what goes here and how to start. */
export function Empty({ title, children, actions }: { title: string; children: ReactNode; actions: ReactNode }) {
  return (
    <section className="panel empty">
      <h2>{title}</h2>
      <p className="muted">{children}</p>
      <div className="actions">{actions}</div>
    </section>
  );
}

/** Copies a text and says so for a moment on the button that was pressed. */
export function useCopy() {
  const [state, setState] = useState<'idle' | 'ok' | 'failed'>('idle');
  const timer = useRef(0);
  useEffect(() => () => clearTimeout(timer.current), []);
  const copy = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setState('ok');
    } catch {
      setState('failed');
    }
    clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState('idle'), 2500);
  };
  return [state, copy] as const;
}

/** How many rows a long list adds at a time. Drawing thousands at once stops the page for seconds. */
export const BLOCK = 100;

export function MoreRows({ hidden, step = BLOCK, onMore }: { hidden: number; step?: number; onMore: () => void }) {
  if (hidden <= 0) return null;
  const next = Math.min(step, hidden);
  return (
    <>
      <button className="more-rows" onClick={onMore}>
        {next === hidden
          ? t(`Mostra ${next === 1 ? "l'ultimo" : `gli ultimi ${next}`}`, `Show the last ${next === 1 ? 'one' : next}`)
          : t(`Mostra altri ${next} di ${number(hidden)}`, `Show ${next} more of ${number(hidden)}`)}
      </button>
      <p className="printonly">{t(`Altri ${number(hidden)} non stampati.`, `${number(hidden)} more not printed.`)}</p>
    </>
  );
}

/** A long list of cards, a few at a time. */
export function Cards<T>({ items, children }: { items: T[]; children: (item: T) => ReactNode }) {
  const step = 50;
  const [limit, setLimit] = useState(step);
  return (
    <>
      {items.slice(0, limit).map(children)}
      <MoreRows hidden={items.length - limit} step={step} onMore={() => setLimit(limit + step)} />
    </>
  );
}

const NAME = /^[a-zA-Z0-9._:-]{1,128}$/;

/** A name used as a key by the engine. A wrong one stays on screen but never reaches the test. */
export function NameField(props: { label: string; value: string; taken: string[]; onChange: (value: string) => void }) {
  const [text, setText] = useState(props.value);
  const [copied, copy] = useCopy();
  const id = useId();
  const problem = (name: string) => {
    if (name === '') return t('Scrivi un nome.', 'Write a name.');
    if (!NAME.test(name)) {
      return t(
        'Usa solo lettere senza accenti, numeri, punto, trattino e due punti.',
        'Use only plain letters, numbers, dots, dashes and colons.',
      );
    }
    if (props.taken.includes(name)) return t('Questo nome è già usato.', 'This name is already taken.');
    return '';
  };
  const error = problem(text);
  const input = `${id}-input`;
  return (
    <div className="field">
      <label htmlFor={input}>{props.label}</label>
      <span className="number">
        <input
          id={input}
          value={text}
          aria-invalid={error !== ''}
          aria-describedby={error ? id : undefined}
          onChange={(e) => {
            setText(e.target.value);
            if (!problem(e.target.value)) props.onChange(e.target.value);
          }}
        />
        <span>
          <button
            type="button"
            className="alone"
            aria-label={t('Copia il nome', 'Copy the name')}
            title={t('Copia', 'Copy')}
            onClick={() => copy(props.value)}
          >
            <Icon name={copied === 'ok' ? 'review' : 'copy'} />
          </button>
        </span>
      </span>
      <small role="status">
        {copied === 'ok' && t('Copiato', 'Copied')}
        {copied === 'failed' && t('Copia non riuscita: seleziona il testo.', 'Copy failed: select the text.')}
      </small>
      {error && (
        <small id={id} className="fail">
          {error} {t(`Per ora resta "${props.value}".`, `Keeping "${props.value}" for now.`)}
        </small>
      )}
    </div>
  );
}

type NumberProps = {
  label: string;
  hint?: string;
  value: number | undefined;
  min: number;
  max?: number;
  step?: number;
  whole?: boolean;
  required?: boolean;
  placeholder?: string;
  onChange: (value: number | undefined) => void;
};

/** A number with its own buttons. A wrong one stays on screen but never reaches the test. */
export function NumberField(props: NumberProps) {
  const { label, hint, value, min, max, step = 1, whole, required, placeholder, onChange } = props;
  // Italian writes decimals with a comma. Both signs are understood in both languages.
  const show = (n: number | undefined) => (n === undefined ? '' : String(n).replace('.', t(',', '.')));
  const parse = (raw: string) => Number(raw.trim().replace(',', '.'));
  const [text, setText] = useState(show(value));
  const id = useId();
  const input = useRef<HTMLInputElement>(null);

  // The value can change from outside, for example with Undo. What is being typed is left alone.
  useEffect(() => {
    if (document.activeElement !== input.current) setText(show(value));
  }, [value, lang()]);

  const problem = (raw: string) => {
    if (raw.trim() === '') return Boolean(required);
    const n = parse(raw);
    return !Number.isFinite(n) || n < min || (max !== undefined && n > max) || Boolean(whole && !Number.isInteger(n));
  };
  const write = (raw: string) => {
    setText(raw);
    if (!problem(raw)) onChange(raw.trim() === '' ? undefined : parse(raw));
  };
  const now = Number.isFinite(parse(text)) ? parse(text) : (value ?? min);
  const move = (by: 1 | -1) => {
    // Rounded because 0.1 + 0.2 is not 0.3 for a computer.
    const next = Number((now + by * step).toFixed(6));
    write(show(Math.max(min, Math.min(max ?? Infinity, next))));
  };
  const range =
    max === undefined
      ? t(`Scrivi un numero da ${min} in su.`, `Enter a number, ${min} or more.`)
      : whole
        ? t(`Scrivi un numero intero da ${min} a ${max}.`, `Enter a whole number from ${min} to ${max}.`)
        : t(`Scrivi un numero da ${min} a ${max}.`, `Enter a number from ${min} to ${max}.`);
  const wrong = problem(text);
  const note = wrong
    ? `${range} ${value === undefined ? '' : t(`Per ora resta ${show(value)}.`, `Keeping ${value} for now.`)}`
    : hint;
  // The arrow keys do the same as the buttons, so these stay out of the way of Tab and screen readers.
  const stepper = (by: 1 | -1, off: boolean) => (
    <button type="button" tabIndex={-1} disabled={off} onMouseDown={(e) => e.preventDefault()} onClick={() => move(by)}>
      <Icon name={by === 1 ? 'plus' : 'minus'} />
    </button>
  );
  return (
    <label className="field">
      {label}
      <span className="number">
        <input
          ref={input}
          inputMode="decimal"
          value={text}
          placeholder={placeholder}
          aria-invalid={wrong}
          aria-describedby={note ? id : undefined}
          onChange={(e) => write(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return;
            e.preventDefault();
            move(e.key === 'ArrowUp' ? 1 : -1);
          }}
        />
        <span aria-hidden="true">
          {stepper(-1, now <= min)}
          {stepper(1, max !== undefined && now >= max)}
        </span>
      </span>
      {note && (
        <small id={id} className={wrong ? 'fail' : undefined}>
          {note}
        </small>
      )}
    </label>
  );
}

type ListProps = { label: string; value: string[]; placeholder?: string; onChange: (value: string[]) => void };

/** Names separated by commas. The text is kept as typed, or the comma would vanish while writing it. */
export function ListField({ label, value, placeholder, onChange }: ListProps) {
  const [text, setText] = useState(value.join(', '));
  return (
    <label className="field">
      {label}
      <input
        value={text}
        placeholder={placeholder}
        onChange={(e) => {
          setText(e.target.value);
          onChange(
            e.target.value
              .split(',')
              .map((s) => s.trim())
              .filter(Boolean),
          );
        }}
      />
    </label>
  );
}

export function downloadJSON(filename: string, value: unknown) {
  download(filename, JSON.stringify(value, null, 2), 'application/json');
}

export function download(filename: string, content: string, type: string) {
  const url = URL.createObjectURL(new Blob([content], { type }));
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

/** Drawn here because Windows shows flag emoji as two letters. */
function Flag({ code }: { code: Lang }) {
  return code === 'it' ? (
    <svg className="flag" aria-hidden="true" viewBox="0 0 24 16">
      <path fill="#fff" d="M0 0h24v16H0z" />
      <path fill="#008c45" d="M0 0h8v16H0z" />
      <path fill="#cd212a" d="M16 0h8v16h-8z" />
    </svg>
  ) : (
    <svg className="flag" aria-hidden="true" viewBox="0 0 24 16">
      <path fill="#012169" d="M0 0h24v16H0z" />
      <path stroke="#fff" strokeWidth="3.2" d="m0 0 24 16M24 0 0 16" />
      <path stroke="#c8102e" strokeWidth="1.4" d="m0 0 24 16M24 0 0 16" />
      <path stroke="#fff" strokeWidth="5.4" d="M12 0v16M0 8h24" />
      <path stroke="#c8102e" strokeWidth="3.2" d="M12 0v16M0 8h24" />
    </svg>
  );
}

/** Each language is named in itself, so people can find theirs without reading the other one. */
export function LanguagePicker({ onChange }: { onChange: (next: Lang) => void }) {
  return (
    <div className="languages" role="group" aria-label={t('Lingua', 'Language')}>
      {(['it', 'en'] as const).map((code) => (
        <button key={code} lang={code} aria-pressed={lang() === code} onClick={() => onChange(code)}>
          <Flag code={code} />
          <span>{code === 'it' ? 'Italiano' : 'English'}</span>
        </button>
      ))}
    </div>
  );
}
