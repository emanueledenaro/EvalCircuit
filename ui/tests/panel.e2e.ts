import { readFile } from 'node:fs/promises';
import { expect, Page, test as base } from '@playwright/test';

/** Every test fails on an uncaught error: a blank page often starts as one. */
const test = base.extend<{ page: Page }>({
  page: async ({ page }, use) => {
    const errors: string[] = [];
    page.on('pageerror', (e) => errors.push(e.message));
    await use(page);
    expect(errors).toEqual([]);
  },
});

const SECTIONS = [
  ['Casi di test', 'Casi di test'],
  ['Varianti e controlli', 'Varianti e controlli'],
  ['Requisiti', 'Requisiti'],
  ['Report', 'Report'],
  ['Confronto', 'Confronto'],
  ['Revisione umana', 'Revisione umana'],
  ['Panoramica', 'Ordini PDF'],
];

const go = (page: Page, name: string) => page.getByRole('navigation').getByRole('link', { name, exact: true }).click();
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
const json = (name: string, value: unknown) => ({
  name,
  mimeType: 'application/json',
  buffer: Buffer.from(JSON.stringify(value)),
});

async function start(page: Page) {
  await page.goto('/');
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Ordini PDF');
}

async function editCases(page: Page, change: (cases: any[]) => void) {
  await go(page, 'Casi di test');
  await button(page, 'Modifica come JSON').click();
  const editor = page.getByLabel('Tutti i casi');
  const cases = JSON.parse(await editor.inputValue());
  change(cases);
  await editor.fill(JSON.stringify(cases));
}

test('opens every section', async ({ page }) => {
  await start(page);
  for (const [link, title] of SECTIONS) {
    await go(page, link);
    await expect(page.getByRole('heading', { level: 1 })).toContainText(title);
  }
});

test('runs the replay and says how much the result can be trusted', async ({ page }) => {
  await start(page);
  await button(page, 'Esegui test').click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('candidate passa, ma con poche prove');
  await expect(page.getByText('tra 51% e 100%')).toBeVisible();
  await expect(page.getByText('almeno 35 casi')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Dove sbaglia baseline' })).toBeVisible();
});

test('approves a report, then shows what got worse and what got better', async ({ page }) => {
  await start(page);
  await go(page, 'Confronto');
  await expect(page.getByRole('heading', { name: 'Prima approva un report' })).toBeVisible();
  await go(page, 'Panoramica');
  await button(page, 'Esegui test').click();
  await button(page, 'Approva report').click();
  await expect(page.getByRole('heading', { name: 'Report approvato' })).toBeVisible();

  await editCases(page, (cases) => {
    cases.find((c) => c.id === '004').replay.candidate.output.quantity = 50;
    const fixed = cases.find((c) => c.id === '005');
    fixed.replay.baseline.output = fixed.expected;
  });
  await go(page, 'Confronto');
  await button(page, 'Esegui test').click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('candidate è peggiorata in 1 caso');

  const worse = page.getByRole('article').filter({ hasText: 'Acquisto C50' });
  await expect(worse.locator('dd')).toHaveText(['2', '2', '50']);
  const better = page.getByRole('article').filter({ hasText: 'Codice assente' });
  await expect(better.getByText('prima sbagliato, adesso giusto')).toBeVisible();
});

test('an approval can be taken back', async ({ page }) => {
  await start(page);
  await button(page, 'Esegui test').click();
  await button(page, 'Approva report').click();
  await button(page, 'Annulla').click();
  await expect(button(page, 'Approva report')).toBeVisible();
  await go(page, 'Confronto');
  await expect(page.getByRole('heading', { name: 'Prima approva un report' })).toBeVisible();
});

test('a blocked result cannot be approved', async ({ page }) => {
  await start(page);
  await editCases(page, (cases) => cases.forEach((c) => (c.replay.candidate.output = { sku: 'X', quantity: 0 })));
  await go(page, 'Panoramica');
  await button(page, 'Esegui test').click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Nessuna variante passa');
  await expect(button(page, 'Approva report')).toHaveCount(0);
  await expect(button(page, 'Ripeti il test')).toBeVisible();
});

test('switches language and remembers it', async ({ page }) => {
  await start(page);
  await button(page, 'English').click();
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  await expect(page.getByRole('heading', { level: 1 })).toContainText('PDF orders');
  await expect(button(page, 'Run test')).toBeVisible();
  await page.reload();
  await button(page, 'Run test').click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('candidate passes, but on few trials');
  await button(page, 'Italiano').click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('candidate passa, ma con poche prove');
});

test('explains a server that does not answer, and lets the person try again', async ({ page }) => {
  await start(page);
  await page.route('**/api/run', (route) => route.abort());
  await button(page, 'Esegui test').click();
  await expect(page.getByRole('alert')).toContainText('EvalCircuit non risponde');
  await page.unroute('**/api/run');
  await button(page, 'Riprova').click();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('candidate passa');
});

test('a running test can be stopped', async ({ page }) => {
  await start(page);
  await page.route('**/api/run', () => {});
  await button(page, 'Esegui test').click();
  await button(page, 'Ferma test').click();
  await expect(page.getByText('Test fermato')).toBeVisible();
  await expect(button(page, 'Esegui test')).toBeEnabled();
});

test('live answers show the command instead of a button that would fail', async ({ page }) => {
  await start(page);
  await go(page, 'Varianti e controlli');
  await page.getByRole('group').filter({ hasText: 'candidate' }).locator('summary').first().click();
  await page.getByRole('button', { name: /Da dove arrivano le risposte/ }).press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await page.getByRole('link', { name: 'Vedi il comando' }).click();
  await expect(button(page, 'Esegui test')).toHaveCount(0);
  await expect(page.getByLabel('Comando da terminale').first()).toContainText('--allow-official-anthropic');
  await button(page, 'Tutti 6').click();
  await expect(page.getByLabel('Comando da terminale').first()).toContainText('--split all');
});

test('a removed case can be restored', async ({ page }) => {
  await start(page);
  await go(page, 'Casi di test');
  await page.getByText('Acquisto C50').click();
  await button(page, 'Rimuovi caso').click();
  await expect(page.getByText('Acquisto C50')).toHaveCount(0);
  await button(page, 'Annulla').click();
  await expect(page.getByText('Acquisto C50')).toBeVisible();
});

test('a wrong number is explained and never reaches the test', async ({ page }) => {
  await start(page);
  await go(page, 'Requisiti');
  const repeats = page.getByLabel('Ripetizioni per caso');
  await repeats.fill('50');
  await expect(page.getByText('Scrivi un numero intero da 1 a 20. Per ora resta 2.')).toBeVisible();
  await go(page, 'Requisiti');
  await go(page, 'Panoramica');
  await button(page, 'Esegui test').click();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('candidate passa');
});

test('finds a case in a long list', async ({ page }) => {
  await start(page);
  await editCases(page, (cases) => {
    const model = cases[0];
    for (let i = 0; i < 12; i++) cases.push({ ...model, id: `extra-${i}`, input: `Domanda numero ${i}` });
  });
  await button(page, 'Torna alla lista').click();
  await page.getByRole('searchbox').fill('numero 7');
  await expect(page.locator('details.line')).toHaveCount(1);
  await expect(page.getByText('1 casi su 18')).toBeVisible();
});

test('reviews answers and exports labels bound to the hash in the report', async ({ page }) => {
  // SHA-256 of the JSON string "Sì", as the Go engine writes it.
  const hash = '389be6d2c53e1687383da6ac756351d218346677e6cd6ee3c8d351947ef7383d';
  const items = ['a', 'b'].map((id) => ({
    id,
    domanda: `Domanda ${id}`,
    documenti: ['Documento'],
    risposta: 'Sì',
    verdetto_umano: null,
  }));
  const trial = (id: string, output_hash: string) => ({
    variant: 'v',
    case: id,
    repeat: 0,
    passed: true,
    output_hash,
    grades: [{ grader: 'giudice', verdict: 'correct' }],
  });
  await start(page);
  await go(page, 'Revisione umana');
  await page
    .getByLabel('Apri file di revisione')
    .setInputFiles(json('x-revisione-umana.json', { dataset: 'x', casi: items }));
  await expect(button(page, 'Prossimo caso')).toBeDisabled();
  await page.keyboard.press('1');
  await button(page, 'Prossimo caso').click();
  await page.keyboard.press('2');
  await button(page, 'Concludi').click();
  await expect(page.getByRole('heading', { name: 'Hai valutato tutti i 2 casi' })).toBeVisible();

  const saved = page.waitForEvent('download');
  await button(page, 'Salva voti').click();
  const file = JSON.parse(await readFile(await (await saved).path(), 'utf8'));
  expect(file.casi.map((c: any) => c.verdetto_umano)).toEqual(['correct', 'incorrect']);

  // The second answer is not the one that was read, so its label must stay out.
  await page
    .getByLabel('Apri report del giudice')
    .setInputFiles(
      json('judged.json', {
        suite: 'x',
        split: 'holdout',
        floor: 90,
        stats: [],
        trials: [trial('a', hash), trial('b', 'other')],
      }),
    );
  await expect(page.getByText('1 voto pronto.')).toBeVisible();
  const labels = page.waitForEvent('download');
  await button(page, 'Scarica voti per calibrate').click();
  expect(JSON.parse(await readFile(await (await labels).path(), 'utf8'))).toEqual({
    'v/a/0/giudice': { hash, verdict: 'correct' },
  });
});

test.describe('on a phone', () => {
  test.use({ viewport: { width: 360, height: 740 }, hasTouch: true });

  test('every section fits the screen and the menu closes by itself', async ({ page }) => {
    await start(page);
    await button(page, 'Esegui test').click();
    for (const [link] of SECTIONS) {
      await button(page, 'Menu').click();
      await go(page, link);
      await expect(page.getByRole('navigation')).toBeHidden();
      const extra = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
      expect(extra, `${link} scrolls sideways`).toBeLessThanOrEqual(0);
    }
    await button(page, 'English').click();
    await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  });
});
