export type Lang = 'it' | 'en';

const KEY = 'evalcircuit-lang';

function firstLang(): Lang {
  if (typeof window === 'undefined') return 'it';
  try {
    const saved = window.localStorage.getItem(KEY);
    if (saved === 'it' || saved === 'en') return saved;
  } catch {
    // Storage can be blocked. The browser language is a good guess.
  }
  return window.navigator.language.toLowerCase().startsWith('it') ? 'it' : 'en';
}

let current: Lang = firstLang();

export function lang(): Lang {
  return current;
}

export function setLang(next: Lang) {
  current = next;
  try {
    window.localStorage.setItem(KEY, next);
  } catch {
    // The choice still holds until the page is closed.
  }
}

/** Both languages sit side by side, so a sentence cannot be changed in one and forgotten in the other. */
export function t<A>(it: A, en: A): A {
  return current === 'it' ? it : en;
}

export function number(n: number, options?: Intl.NumberFormatOptions): string {
  // Italian drops the separator in 1.000 unless asked. TypeScript's ES2022 types do not know "always" yet.
  const grouping = { useGrouping: 'always' } as unknown as Intl.NumberFormatOptions;
  return n.toLocaleString(current === 'it' ? 'it-IT' : 'en-US', { ...grouping, ...options });
}
