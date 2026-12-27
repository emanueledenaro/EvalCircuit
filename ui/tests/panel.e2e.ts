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
  await button(page, 'Modifica JSON').click();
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

test('a file from someone else cannot put a command in the terminal', async ({ page }) => {
  await start(page);
  const suite = JSON.parse(await (await page.request.get('/example.json')).text());
  suite.variants[1] = { ...suite.variants[1], provider: 'openai', model: 'm', key_env: 'K;touch pwned;echo ' };
  await page.locator('aside input[type=file]').setInputFiles(json('evil.json', suite));
  await expect(page.getByRole('heading', { name: 'Comando non mostrato' })).toBeVisible();
  await expect(page.getByText('--bind-key')).toHaveCount(0);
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
  await page.getByLabel('Apri report del giudice').setInputFiles(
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

  test('the menu covers the page and closes in every way', async ({ page }) => {
    await start(page);
    const nav = page.getByRole('navigation');
    const menu = button(page, 'Menu');
    await expect(menu.locator('svg')).toBeVisible();
    await menu.click();
    await expect(nav.getByRole('link')).toHaveCount(7);
    const files = await page.getByRole('button', { name: 'Salva file' }).boundingBox();
    expect(files!.y + files!.height).toBeLessThanOrEqual(740);
    // Nothing behind an open menu can be reached.
    await expect(page.locator('main')).toHaveAttribute('inert');

    await page.keyboard.press('Escape');
    await expect(nav).toBeHidden();
    await expect(menu).toBeFocused();

    await menu.click();
    await go(page, 'Panoramica'); // The page already open.
    await expect(nav).toBeHidden();

    await menu.click();
    await page.setViewportSize({ width: 1100, height: 740 });
    await expect(page.locator('main')).not.toHaveAttribute('inert');
    await button(page, 'Esegui test').click();

    await page.setViewportSize({ width: 768, height: 900 });
    await menu.click();
    await page.mouse.click(400, 860);
    await expect(nav).toBeHidden();
  });

  test('every section can be reached from the menu', async ({ page }) => {
    await start(page);
    await button(page, 'Esegui test').click();
    for (const [link] of SECTIONS) {
      await button(page, 'Menu').click();
      await go(page, link);
      await expect(page.getByRole('navigation')).toBeHidden();
    }
    await button(page, 'English').click();
    await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  });
});

/** What a person would call broken: things off the screen, cut or too small to touch. */
function layoutFaults(): string[] {
  const faults: string[] = [];
  const width = window.innerWidth;
  const name = (e: Element) =>
    `${e.tagName.toLowerCase()}.${e.className} "${(e.textContent || '').trim().slice(0, 30)}"`;
  const shown = (e: Element) => {
    const r = e.getBoundingClientRect();
    return (
      r.width > 1 && r.height > 1 && !e.closest('thead') && (e.closest('summary') || !e.closest('details:not([open])'))
    );
  };
  if (document.documentElement.scrollWidth > width) faults.push('the page scrolls sideways');
  for (const e of document.querySelectorAll('main *, aside *')) {
    if (!shown(e)) continue;
    const r = e.getBoundingClientRect();
    if (r.right > width + 0.5 || r.left < -0.5) faults.push(`off the screen: ${name(e)}`);
    if (e.matches('.tablewrap') && e.scrollWidth > e.clientWidth + 1) faults.push('the table scrolls sideways');
    if (width < 1024 && e.matches('button, .button, .file, summary, .head > a, .nav, select') && r.height < 43.5) {
      faults.push(`${Math.round(r.height)}px tall: ${name(e)}`);
    }
    // A last row with an empty space next to it looks like a mistake.
    if (e.matches('.needs, .grid, .facts, .pair, tbody tr')) {
      const items = [...e.children].filter(shown).map((c) => c.getBoundingClientRect());
      const last = Math.max(...items.map((i) => i.top));
      const rows = new Set(items.map((i) => Math.round(i.top)));
      const right = Math.max(...items.filter((i) => Math.abs(i.top - last) < 2).map((i) => i.right));
      const edge = Math.max(...items.map((i) => i.right));
      if (rows.size > 1 && right < edge - 2) faults.push(`half empty row: ${name(e)}`);
    }
  }
  return [...new Set(faults)];
}

test('nothing breaks between a small phone and a large screen', async ({ page }) => {
  test.setTimeout(90_000);
  await start(page);
  // Long names are where a layout gives way first.
  const long = JSON.parse(await (await page.request.get('/example.json')).text());
  const [baseline, candidate] = ['modello-di-produzione-2026-12-27', 'candidato-con-nuovo-recupero-documenti'];
  long.name = 'Classificazione automatica delle richieste di assistenza';
  long.max_cost_per_correct_usd = 0.0125;
  long.variants[0].id = baseline;
  long.variants[1].id = candidate;
  for (const c of long.cases) c.replay = { [baseline]: c.replay.baseline, [candidate]: c.replay.candidate };
  long.cases[2].input = 'Vorrei il rimborso https://esempio.it/ordini/2026/12/27/000000000000000000000000000000001';

  const check = async (name: string) => {
    for (const width of [320, 360, 390, 480, 600, 680, 768, 860, 1000, 1023, 1024, 1100, 1180, 1280, 1440, 1920]) {
      await page.setViewportSize({ width, height: 900 });
      expect(await page.evaluate(layoutFaults), `${name} at ${width}px`).toEqual([]);
    }
  };
  for (const suite of [null, long]) {
    if (suite) await page.locator('aside input[type=file]').setInputFiles(json('long.json', suite));
    const kind = suite ? 'long names, ' : '';
    await go(page, 'Panoramica');
    await button(page, 'Esegui test').click();
    await expect(page.locator('.verdict')).toBeVisible();
    await check(`${kind}report`);
    for (const [link] of SECTIONS) {
      await go(page, link);
      const current = page.getByRole('navigation').locator('[aria-current]');
      await expect(current).toHaveText(link);
      const line = page.locator('details.line').first();
      if (await line.count()) await line.locator('> summary').click();
      await check(kind + link);
    }
  }
});

test('a number field moves by one step with buttons and arrow keys, inside its limits', async ({ page }) => {
  await start(page);
  await go(page, 'Requisiti');
  const cost = page.getByLabel('Costo massimo (USD)');
  await cost.fill('0,1');
  const plus = page.locator('.number', { has: cost }).locator('button').last();
  await plus.click();
  await plus.click();
  await expect(cost).toHaveValue('0,12');
  await cost.press('ArrowDown');
  await expect(cost).toHaveValue('0,11');

  const drop = page.getByLabel('Calo massimo (punti percentuali)');
  await expect(page.locator('.number', { has: drop }).locator('button').first()).toBeDisabled();
  await drop.press('ArrowDown');
  await expect(drop).toHaveValue('0');
  await go(page, 'Panoramica');
  await expect(page.locator('.needs')).toContainText('0,11');
});

test('names separated by commas can be typed one key at a time', async ({ page }) => {
  const suite = JSON.parse(await readFile('public/example.json', 'utf8'));
  suite.graders.push({ id: 'azioni', type: 'tool_calls', required_tools: [] });
  await start(page);
  await page.locator('aside input[type=file]').setInputFiles(json('tools.json', suite));
  await go(page, 'Varianti e controlli');
  await page.locator('details.line', { hasText: 'azioni' }).locator('summary').click();
  const required = page.getByLabel('Azioni obbligatorie, separate da virgola');
  await required.pressSequentially('cerca, invia');
  await expect(required).toHaveValue('cerca, invia');
  const [file] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: 'Salva file' }).click()]);
  const saved = JSON.parse(await readFile(await file.path(), 'utf8'));
  expect(saved.graders.at(-1).required_tools).toEqual(['cerca', 'invia']);
});

test('nothing moves for people who ask for less motion', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await start(page);
  await button(page, 'Esegui test').click();
  await expect(page.locator('.verdict')).toBeVisible();
  expect(await page.evaluate(() => document.getAnimations().length)).toBe(0);
});

test('search finds a case in spite of a typo and opens it with the keyboard', async ({ page }) => {
  await start(page);
  await page.keyboard.press('Control+k');
  const search = page.getByRole('combobox');
  await expect(search).toBeFocused();
  await search.fill('aqcuisto');
  await expect(page.getByRole('option')).toHaveCount(1);
  await search.press('Enter');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.locator('details.line[open]')).toContainText('Acquisto C50');
  // The address keeps the same case open after a reload.
  expect(page.url()).toContain('caso=004');
  await page.reload();
  await expect(page.locator('details.line[open]')).toContainText('Acquisto C50');

  await page.keyboard.press('Control+k');
  await search.fill('xyzxyz');
  await expect(page.getByText('Niente per "xyzxyz"')).toBeVisible();
  await search.fill('esegui');
  await search.press('Enter');
  await expect(page.locator('.verdict')).toBeVisible();
});

test('changes survive a closed page, and the example can come back', async ({ page }) => {
  await start(page);
  await go(page, 'Requisiti');
  await page.getByLabel('Risposte corrette, minimo (%)').fill('77');
  await expect(page.getByText('Bozza salvata qui alle')).toBeVisible();
  await page.reload();
  await expect(page.getByText('Hai ritrovato "Ordini PDF"')).toBeVisible();
  await expect(page.getByLabel('Risposte corrette, minimo (%)')).toHaveValue('77');
  await button(page, "Torna all'esempio").click();
  await expect(page.getByLabel('Risposte corrette, minimo (%)')).toHaveValue('90');
  await button(page, 'Annulla').click();
  await expect(page.getByLabel('Risposte corrette, minimo (%)')).toHaveValue('77');
});

test('the action of a message is at its far right', async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  await start(page);
  const message = (await page.locator('.notice').boundingBox())!;
  const action = (await page.locator('.notice .file').boundingBox())!;
  expect(message.x + message.width - (action.x + action.width)).toBeLessThan(24);
});

test('the scroll map marks sections and critical mistakes, and a click goes there', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 700 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await start(page);
  await button(page, 'Esegui test').click();
  await expect(page.locator('.verdict')).toBeVisible();
  const map = page.locator('.sc-map');
  await expect(map.locator('i.fail')).toHaveCount(2);
  const mark = (await map.locator('i.fail').first().boundingBox())!;
  await page.mouse.move(mark.x + 4, mark.y + 4);
  await expect(map.locator('.tip')).toHaveText('SKU K-2, quantità non indicata');
  await page.mouse.down();
  await page.mouse.up();
  await expect(page.locator('.mistake').first()).toBeInViewport({ ratio: 1 });

  // Dragging the thumb to the bottom reaches the end of the page.
  const thumb = (await map.locator('.thumb').boundingBox())!;
  await page.mouse.move(thumb.x + 4, thumb.y + thumb.height / 2);
  await page.mouse.down();
  await page.mouse.move(thumb.x + 4, 900, { steps: 5 });
  await page.mouse.up();
  const left = await page.evaluate(() => document.documentElement.scrollHeight - innerHeight - scrollY);
  expect(left).toBeLessThan(2);

  // A page that fits has no map.
  await page.setViewportSize({ width: 1280, height: 4000 });
  await expect(map).toBeHidden();
});
