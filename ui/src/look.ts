/** How the panel looks on this device: colours and how tight the lists are. */
export const THEMES = ['auto', 'light', 'dark'] as const;
export const DENSITIES = ['comfortable', 'compact'] as const;
export type Theme = (typeof THEMES)[number];
export type Density = (typeof DENSITIES)[number];

const KEYS = { theme: 'evalcircuit-theme', density: 'evalcircuit-density' };

function read<T extends string>(key: string, allowed: readonly T[]): T {
  try {
    const saved = window.localStorage.getItem(key) as T;
    if (allowed.includes(saved)) return saved;
  } catch {
    // Storage can be blocked. The first choice is the usual one.
  }
  return allowed[0];
}

function keep(key: string, value: string) {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // The choice still holds until the page is closed.
  }
}

export const theme = () => read(KEYS.theme, THEMES);
export const density = () => read(KEYS.density, DENSITIES);

export function setTheme(next: Theme) {
  keep(KEYS.theme, next);
  document.documentElement.dataset.theme = next;
}

export function setDensity(next: Density) {
  keep(KEYS.density, next);
  document.documentElement.dataset.density = next;
}

/** Called before the first drawing, so the page never flashes in the wrong colours. */
export function applyLook() {
  document.documentElement.dataset.theme = theme();
  document.documentElement.dataset.density = density();
}
