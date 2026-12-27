/** The first things to do with a test of one's own, and which are done on this device. */
export const STEPS = ['file', 'case', 'limits', 'ci'] as const;
export type Step = (typeof STEPS)[number];
export type Steps = { open: boolean; done: Step[] };

const KEY = 'evalcircuit-steps';

export function readSteps(): Steps {
  try {
    const saved = JSON.parse(window.localStorage.getItem(KEY) || 'null') as Steps | null;
    if (saved && Array.isArray(saved.done))
      return { open: saved.open === true, done: STEPS.filter((s) => saved.done.includes(s)) };
  } catch {
    // Not readable: the list simply starts closed.
  }
  return { open: false, done: [] };
}

export function writeSteps(steps: Steps) {
  try {
    window.localStorage.setItem(KEY, JSON.stringify(steps));
  } catch {
    // It still works until the page is closed.
  }
}
