/** What stays in this browser between visits, and what the address says. Nothing here reaches the server. */
import { lang } from './i18n';

export const SUITE_DRAFT = 'evalcircuit-draft';
export const REVIEW_DRAFT = 'evalcircuit-review';

export type Draft<T> = { at: number; unsaved: boolean; data: T };

export function readDraft<T>(key: string, valid: (data: T) => boolean): Draft<T> | null {
  try {
    const draft = JSON.parse(window.localStorage.getItem(key) || 'null') as Draft<T> | null;
    return draft && typeof draft.at === 'number' && valid(draft.data) ? draft : null;
  } catch {
    return null;
  }
}

/** The time it was saved, or null when the browser refuses: storage blocked, or a file too large for it. */
export function writeDraft<T>(key: string, data: T, unsaved: boolean): number | null {
  try {
    const at = Date.now();
    window.localStorage.setItem(key, JSON.stringify({ at, unsaved, data }));
    return at;
  } catch {
    // An old draft would come back in place of the newer work, so it goes too.
    dropDraft(key);
    return null;
  }
}

export function dropDraft(key: string) {
  try {
    window.localStorage.removeItem(key);
  } catch {
    // Nothing was stored.
  }
}

export function clock(at: number): string {
  const locale = lang() === 'it' ? 'it-IT' : 'en-US';
  const day = new Date(at);
  const time = day.toLocaleTimeString(locale, { hour: '2-digit', minute: '2-digit' });
  if (day.toDateString() === new Date().toDateString()) return time;
  return `${time}, ${day.toLocaleDateString(locale, { day: 'numeric', month: 'long' })}`;
}

/** The address looks like #casi?cerca=rimborso, so a view can be reloaded, kept or sent to someone. */
export function addressParam(name: string): string {
  return new URLSearchParams(window.location.hash.split('?')[1] || '').get(name) || '';
}

export function setAddressParam(name: string, value: string) {
  const [page, query] = window.location.hash.split('?');
  const params = new URLSearchParams(query || '');
  if (value === (params.get(name) || '')) return;
  if (value) params.set(name, value);
  else params.delete(name);
  const rest = params.toString();
  window.history.replaceState(null, '', `${page || '#panoramica'}${rest ? `?${rest}` : ''}`);
}
