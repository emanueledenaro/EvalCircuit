import { readFile } from 'node:fs/promises';
import { expect, Page, test as base } from '@playwright/test';

/** Every test fails on an uncaught error: a blank page often starts as one. */
const test = base.extend<{ page: Page }>({
  page: async ({ page }, use) => {
    const errors: string[] = [];
    page.on('pageerror', (e) => errors.push(e.message));
    // The welcome has its own tests. Here the person has already seen it.
    await page.addInitScript(() => localStorage.getItem('nuovo') || localStorage.setItem('evalcircuit-welcome', '1'));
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
      if (link === 'Casi di test') {
        await button(page, 'Seleziona più casi').click();
        await check(`${kind}several cases`);
        await button(page, 'Fine').click();
      }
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
  const [file] = await Promise.all([
    page.waitForEvent('download'),
    page.getByRole('button', { name: 'Salva file' }).click(),
  ]);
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

/** The first time someone opens the panel. */
async function firstVisit(page: Page) {
  await page.addInitScript(() => {
    if (localStorage.getItem('nuovo')) return;
    localStorage.setItem('nuovo', '1');
    localStorage.removeItem('evalcircuit-welcome');
  });
  await page.goto('/');
}

test('the tour shows a release being blocked, then gives the work back', async ({ page }) => {
  await firstVisit(page);
  await expect(page.getByRole('heading', { name: 'Ti diamo il benvenuto in EvalCircuit' })).toBeVisible();
  await button(page, 'Prova ora').click();
  const card = page.getByRole('region', { name: 'Tour guidato' });
  await expect(card).toContainText('1 di 4');
  await button(page, 'Esegui test').click();
  await expect(card).toContainText('2 di 4');
  await button(page, 'Approva report').click();
  await expect(card).toContainText('3 di 4');
  await page.getByRole('link', { name: 'Vai al confronto' }).click();
  await expect(card).toContainText('4 di 4');
  await button(page, 'Esegui test').click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('candidate è peggiorata in 1 caso');
  await expect(card).toContainText('Rilascio bloccato, in tempo');
  await button(page, 'Inizia a usarlo').click();
  await expect(card).toHaveCount(0);

  const next = page.locator('.next');
  await expect(next).toContainText('0 di 4 fatti');
  await go(page, 'Confronto');
  await expect(page.getByRole('heading', { name: 'Prima approva un report' })).toBeVisible();
  await go(page, 'Requisiti');
  await page.getByLabel('Risposte corrette, minimo (%)').fill('80');
  await go(page, 'Panoramica');
  await expect(next).toContainText('1 di 4 fatti');
  await next.getByRole('link', { name: 'Blocca i rilasci in automatico' }).click();
  await expect(page.getByLabel('Testo del file')).toBeVisible();
  await page.reload();
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('the tour ends in every way and never comes back by itself', async ({ page }) => {
  await firstVisit(page);
  await button(page, 'Salta').click();
  await page.reload();
  await expect(button(page, 'Esegui test')).toBeVisible();
  await expect(page.getByRole('dialog')).toHaveCount(0);

  // The person has work of their own, with a result.
  await go(page, 'Requisiti');
  await page.getByLabel('Risposte corrette, minimo (%)').fill('77');
  await go(page, 'Panoramica');
  await button(page, 'Esegui test').click();
  await expect(page.locator('.verdict')).toBeVisible();
  const card = page.getByRole('region', { name: 'Tour guidato' });
  const begin = async () => {
    await button(page, 'Aiuto').click();
    await button(page, 'Fai il tour').click();
    await expect(card).toContainText('1 di 4');
  };
  const back = async () => {
    await expect(card).toHaveCount(0);
    await go(page, 'Report');
    await expect(page.locator('.verdict')).toBeVisible();
    await go(page, 'Requisiti');
    await expect(page.getByLabel('Risposte corrette, minimo (%)')).toHaveValue('77');
  };
  await begin();
  await page.keyboard.press('Escape');
  await back();
  await begin();
  await button(page, 'Esegui test').click();
  await expect(card).toContainText('2 di 4');
  await go(page, 'Casi di test');
  await back();
  await begin();
  await page.route('**/api/run', (route) => route.abort());
  await button(page, 'Esegui test').click();
  await expect(page.getByRole('alert')).toContainText('EvalCircuit non risponde');
  await back();
});

test('a report and its approval survive a reload', async ({ page }) => {
  await start(page);
  await button(page, 'Esegui test').click();
  await button(page, 'Approva report').click();
  await expect(page.getByText('Bozza salvata qui alle')).toBeVisible();
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Report approvato' })).toBeVisible();
  await expect(page.getByRole('article').filter({ hasText: 'SKU K-2' })).toBeVisible();
  await go(page, 'Confronto');
  await expect(page.getByRole('heading', { name: 'Test da confrontare' })).toBeVisible();
});

test('changes several cases at once, and takes it back', async ({ page }) => {
  await start(page);
  await go(page, 'Casi di test');
  await button(page, 'Seleziona più casi').click();
  await page.getByText('Solo critici').click();
  await button(page, 'Scegli tutti i 3').click();
  await page.getByText('Solo critici').click();
  await button(page, 'Segna normali').click();
  await expect(page.getByText('3 casi sono ora normali.')).toBeVisible();
  await expect(page.locator('.critical-tag')).toHaveCount(0);
  await button(page, 'Annulla').click();
  await expect(page.locator('.critical-tag')).toHaveCount(3);
  await button(page, 'Sposta in Sviluppo').click();
  await expect(button(page, 'Sviluppo 5')).toBeVisible();
  await button(page, 'Rimuovi').click();
  await expect(page.locator('details.line')).toHaveCount(3);
  await button(page, 'Annulla').click();
  await expect(page.locator('details.line')).toHaveCount(6);
});

test('filters stay in the address', async ({ page }) => {
  await start(page);
  await go(page, 'Casi di test');
  await button(page, 'Verifica 4').click();
  await page.getByText('Solo critici').click();
  await expect(page.locator('details.line')).toHaveCount(3);
  await page.reload();
  await expect(page.locator('details.line')).toHaveCount(3);
  await expect(page.getByText('3 casi su 6')).toBeVisible();
  await button(page, 'Sviluppo 2').click();
  await button(page, 'Mostra tutti i casi').click();
  await expect(page.locator('details.line')).toHaveCount(6);
});

test('a very long list arrives a part at a time and is not sent when it is too long', async ({ page }) => {
  await start(page);
  const suite = JSON.parse(await (await page.request.get('/example.json')).text());
  suite.cases = Array.from({ length: 3000 }, (_, i) => ({ ...suite.cases[3], id: `c${i}` }));
  await page.locator('aside input[type=file]').setInputFiles(json('big.json', suite));
  await go(page, 'Casi di test');
  await expect(page.locator('details.line')).toHaveCount(100);
  await button(page, 'Mostra altri 100 di 2.900').click();
  await expect(page.locator('details.line')).toHaveCount(200);
  await page.goto('/#casi?caso=c2500');
  await expect(page.locator('details.line[open]')).toContainText('c2500');
  let sent = 0;
  await page.route('**/api/run', (route) => (sent++, route.abort()));
  await go(page, 'Panoramica');
  await button(page, 'Esegui test').click();
  await expect(page.getByRole('alert')).toContainText('al massimo 5.000 risposte');
  expect(sent).toBe(0);
});

test('says what the token can do', async ({ page }) => {
  await page.route('**/api/session', (route) => {
    const token = route.request().headers().authorization;
    if (token === 'Bearer sbagliato') return route.fulfill({ status: 401, body: 'unauthorized' });
    return route.fulfill({
      json: token ? { access: 'token', role: 'viewer', can_run: false } : { access: 'token', can_run: false },
    });
  });
  await page.route('**/api/run', (route) =>
    route.fulfill({ status: 403, body: 'forbidden: role viewer cannot execute evaluations' }),
  );
  await start(page);
  await go(page, 'Confronto');
  await expect(page.getByText('Questo server chiede un token di accesso')).toBeVisible();
  await page.getByLabel('Token').fill('sbagliato');
  await expect(page.locator('main').getByText('Il server non riconosce questo token.')).toBeVisible();
  await page.getByLabel('Token').fill('buono');
  await expect(page.locator('main').getByText('Il tuo ruolo è viewer')).toBeVisible();
  await go(page, 'Panoramica');
  await button(page, 'Esegui test').click();
  await expect(page.getByRole('alert')).toContainText('Il tuo token può solo leggere');
});

test('says when the program stops, and stops saying it when it is back', async ({ page }) => {
  await page.clock.install();
  await start(page);
  await page.route('**/healthz', (route) => route.abort());
  await page.clock.runFor(21_000);
  await expect(page.getByText('EvalCircuit si è fermato.')).toHaveCount(0);
  await page.clock.runFor(4_000);
  await expect(page.getByText('EvalCircuit si è fermato.')).toBeVisible();
  await page.unroute('**/healthz');
  await page.clock.runFor(4_000);
  await expect(page.getByText('EvalCircuit si è fermato.')).toHaveCount(0);
});

test('another review file can be undone', async ({ page }) => {
  const file = (name: string) =>
    json(`${name}-revisione-umana.json`, {
      dataset: name,
      casi: [1, 2].map((n) => ({
        id: `${n}`,
        domanda: `${name} ${n}`,
        documenti: ['D'],
        risposta: 'R',
        verdetto_umano: null,
      })),
    });
  await start(page);
  await go(page, 'Revisione umana');
  await page.getByLabel('Apri file di revisione').setInputFiles(file('primo'));
  await page.keyboard.press('1');
  await page.getByLabel('Apri altro file').setInputFiles(file('secondo'));
  await expect(page.getByRole('heading', { name: 'secondo 1' })).toBeVisible();
  await button(page, 'Annulla').click();
  await expect(page.getByRole('heading', { name: 'primo 1' })).toBeVisible();
  await expect(page.getByText('1 di 2 valutati')).toBeVisible();
});

test('downloads carry the name of the test and the day', async ({ page }) => {
  await start(page);
  await button(page, 'Esegui test').click();
  for (const [name, ending] of [
    ['Scarica JSON', 'json'],
    ['Scarica CSV', 'csv'],
  ]) {
    const file = page.waitForEvent('download');
    await button(page, name).click();
    expect((await file).suggestedFilename()).toMatch(
      new RegExp(`^report-ordini-pdf-\\d{4}-\\d{2}-\\d{2}\\.${ending}$`),
    );
  }
});

test('dark theme and compact lists are kept, and paper stays white', async ({ page }) => {
  await start(page);
  await button(page, 'Aspetto').click();
  await button(page, 'Scuro').click();
  await button(page, 'Compatta').click();
  await page.keyboard.press('Escape');
  await page.reload();
  const colour = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
  expect(await colour()).toBe('rgb(21, 21, 20)');
  expect((await page.locator('.caserow').first().boundingBox())!.height).toBeLessThan(40);
  await page.emulateMedia({ media: 'print' });
  expect(await colour()).toBe('rgb(255, 255, 255)');
});

/** Text that is hard to read on what lies behind it. */
function faintText(): string[] {
  const parts = (c: string) => (c.match(/[\d.]+/g) || []).map(Number);
  const light = (c: number[]) => {
    const [r, g, b] = c.map((v) => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4));
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const faults = new Set<string>();
  const words = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  while (words.nextNode()) {
    const e = words.currentNode.parentElement!;
    const text = words.currentNode.textContent!.trim();
    const box = e.getBoundingClientRect();
    if (!text || box.width < 2 || box.height < 2 || e.closest(':disabled, .sr, [hidden], script, style')) continue;
    let back: number[] | null = null;
    for (let p: Element | null = e; p && !back; p = p.parentElement) {
      const s = getComputedStyle(p);
      // Where the sweep has come in, its colour is the one behind the text.
      const swept = s.backgroundImage.startsWith('linear-gradient') && s.backgroundPosition === '0px 0px';
      const c = parts(swept ? s.backgroundImage.match(/rgba?\([^)]+\)/)![0] : s.backgroundColor);
      if (c.length === 3 || c[3] === 1) back = c.slice(0, 3);
    }
    const [a, b] = [light(parts(getComputedStyle(e).color).slice(0, 3)), light(back || [255, 255, 255])];
    const ratio = (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
    if (ratio < 4.5) faults.add(`${ratio.toFixed(1)} "${text.slice(0, 30)}" ${e.tagName}.${e.className}`);
  }
  return [...faults];
}

for (const scheme of ['light', 'dark'] as const) {
  test(`every text can be read in the ${scheme} theme`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
    await start(page);
    await button(page, 'Esegui test').click();
    await expect(page.locator('.verdict')).toBeVisible();
    expect(await page.evaluate(faintText), 'report').toEqual([]);
    await button(page, 'Approva report').hover();
    expect(await page.evaluate(faintText), 'pointed at').toEqual([]);
    for (const [link] of SECTIONS) {
      await go(page, link);
      // The old page is still there until the new one is drawn.
      await expect(page).toHaveTitle(`${link} | EvalCircuit`);
      const line = page.locator('details.line').first();
      if (await line.count()) await line.locator('> summary').click();
      expect(await page.evaluate(faintText), link).toEqual([]);
    }
    await go(page, 'Casi di test');
    await button(page, 'Seleziona più casi').click();
    await button(page, 'Scegli tutti i 6').click();
    expect(await page.evaluate(faintText), 'several cases').toEqual([]);
    for (const name of ['Aspetto', 'Aiuto']) {
      await button(page, name).click();
      expect(await page.evaluate(faintText), name).toEqual([]);
      await page.keyboard.press('Escape');
    }
  });
}

test('gives the files that block releases on GitHub', async ({ page }) => {
  await start(page);
  await go(page, 'Report');
  await page.getByText('Blocca i rilasci in automatico').click();
  await expect(button(page, 'approved.json')).toBeDisabled();
  await button(page, 'Esegui test').click();
  await button(page, 'Approva report').click();
  await page.getByText('Blocca i rilasci in automatico').click();
  await expect(page.getByLabel('Testo del file')).toContainText('baseline: approved.json');
  const saved = page.waitForEvent('download');
  await button(page, 'approved.json').click();
  expect((await saved).suggestedFilename()).toBe('approved.json');
  expect(JSON.parse(await readFile(await (await saved).path(), 'utf8')).gate_passed).toBe(false);
});
