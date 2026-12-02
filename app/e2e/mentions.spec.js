const { test, expect } = require('@playwright/test');

// Synthetic SMS group seeded by cmd/e2e-server. Names are fixture data only.
const NB = '\u00a0';

test.use({ viewport: { width: 1400, height: 900 } });

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem('tm.settings', JSON.stringify({
      carMode: false,
      zoom: 100,
      appearance: 'dark',
    }));
  });
  await page.goto('/app/');
  await page.locator('#convItems .conv').filter({ hasText: 'Harbor Picnic' }).click();
  await expect(page.locator('#threadTitle')).toHaveText('Harbor Picnic');
  await expect(page.locator('#input')).toBeVisible();
});

async function pickMention(page, query, label) {
  const input = page.locator('#input');
  await input.click();
  await input.pressSequentially(query, { delay: 25 });
  const picker = page.locator('#mentionPicker');
  await expect(picker).toBeVisible();
  await expect(picker.locator('.mention-opt.sel')).toContainText(label);
  await input.press('Enter');
  await expect(picker).toBeHidden();
}

async function composerValue(page) {
  return page.locator('#input').evaluate((el) => el.value);
}

function parseRGB(rgb) {
  const m = String(rgb).match(/rgba?\((\d+),\s*(\d+),\s*(\d+)/);
  if (!m) return null;
  return [Number(m[1]), Number(m[2]), Number(m[3])];
}

async function chipLook(page) {
  return page.locator('#input .mention-chip').evaluate((el) => {
    const chip = getComputedStyle(el);
    const box = getComputedStyle(el.parentElement);
    return {
      bg: chip.backgroundColor,
      color: chip.color,
      radius: chip.borderRadius,
      editable: el.getAttribute('contenteditable'),
      spellcheck: el.spellcheck,
      pageBg: getComputedStyle(document.documentElement).backgroundColor,
      boxBg: getComputedStyle((el.closest(".compose-pill") || el.parentElement)).backgroundColor,
    };
  });
}

function expectPill(look) {
  const bg = parseRGB(look.bg);
  const fg = parseRGB(look.color);
  expect(bg, look.bg).toBeTruthy();
  expect(fg, look.color).toBeTruthy();
  // Filled accent (blue), not the old gray text, and light label text.
  expect(bg[2]).toBeGreaterThan(bg[0]);
  expect(bg[2]).toBeGreaterThan(120);
  expect((fg[0] + fg[1] + fg[2]) / 3).toBeGreaterThan(220);
  expect(parseFloat(look.radius)).toBeGreaterThan(8);
  expect(look.editable).toBe('false');
  expect(look.spellcheck).toBe(false);
}

test('picks a mention chip, shortens it with Backspace, and sends the no-break-space token', async ({ page }) => {
  const input = page.locator('#input');
  await input.click();
  await input.pressSequentially('hey ', { delay: 15 });
  await pickMention(page, '@Ni', '@Nick Giarman');

  const chip = page.locator('#input .mention-chip');
  await expect(chip).toHaveCount(1);
  await expect(chip).toHaveText('@Nick Giarman');
  expectPill(await chipLook(page));
  expect(await composerValue(page)).toBe(`hey ${NB}@Nick Giarman${NB} `);

  // The caret cannot sit inside the chip. Place it there once, then wait
  // for the selection to step back out.
  const tokenStart = 'hey '.length;
  const tokenEnd = tokenStart + `${NB}@Nick Giarman${NB}`.length;
  await page.evaluate(() => {
    const node = document.querySelector('#input .mention-chip');
    const text = node.firstChild;
    const range = document.createRange();
    range.setStart(text, 1);
    range.collapse(true);
    const sel = getSelection();
    sel.removeAllRanges();
    sel.addRange(range);
  });
  await expect.poll(() => page.evaluate(() => {
    const node = document.querySelector('#input .mention-chip');
    const sel = getSelection();
    if (!sel.rangeCount || !sel.anchorNode) return 'outside';
    return node.contains(sel.anchorNode) && sel.anchorNode.nodeType === 3 ? 'inside' : 'outside';
  })).toBe('outside');
  await input.press('End');
  for (let i = 0; i < 8; i++) {
    await input.press('ArrowLeft');
    const pos = await input.evaluate((el) => el.selectionStart);
    expect(pos <= tokenStart || pos >= tokenEnd).toBe(true);
  }
  expect(await input.evaluate((el) => el.selectionStart)).toBeLessThanOrEqual(tokenStart);
  await input.press('End');

  // One Backspace drops the last name word. The chip and the value stay in step.
  await input.press('Backspace');
  await expect(chip).toHaveText('@Nick');
  expect(await composerValue(page)).toBe(`hey ${NB}@Nick${NB}`);

  await input.pressSequentially(' there', { delay: 15 });
  expect(await composerValue(page)).toBe(`hey ${NB}@Nick${NB} there`);

  // Text before the chip still edits.
  await input.evaluate((el) => el.setSelectionRange(0, 0));
  await input.pressSequentially('Yo ', { delay: 15 });
  expect(await composerValue(page)).toBe(`Yo hey ${NB}@Nick${NB} there`);

  let sent = '';
  await page.route('**/api/send', async (route) => {
    const url = new URL(route.request().url());
    if (url.pathname !== '/api/send') {
      await route.continue();
      return;
    }
    sent = route.request().postDataJSON().message;
    await route.continue();
  });
  await input.press('Enter');
  await expect.poll(() => sent).toBe(`Yo hey ${NB}@Nick${NB} there`);
  await expect(page.locator('#input .mention-chip')).toHaveCount(0);
  await expect(page.locator('#messages .mention').last()).toHaveText('@Nick');
});

test('Backspace deletes a whole mention chip once the name is one word', async ({ page }) => {
  const input = page.locator('#input');
  await pickMention(page, '@Ni', '@Nick Giarman');
  const chip = page.locator('#input .mention-chip');
  await expect(chip).toHaveText('@Nick Giarman');
  await input.press('Backspace');
  await expect(chip).toHaveText('@Nick');
  expect(await composerValue(page)).toBe(`${NB}@Nick${NB}`);
  await input.press('Backspace');
  await expect(chip).toHaveCount(0);
  expect((await composerValue(page)).trim()).toBe('');
});

test('keeps a mention chip across draft save and restore', async ({ page }) => {
  await pickMention(page, '@Sa', '@Sam Taylor');
  await expect(page.locator('#input .mention-chip')).toHaveText('@Sam Taylor');
  const saved = await composerValue(page);
  expect(saved).toBe(`${NB}@Sam Taylor${NB} `);

  await page.locator('#convItems .conv').filter({ hasText: 'Sarah Chen' }).click();
  await expect(page.locator('#threadTitle')).toHaveText('Sarah Chen');
  await expect(page.locator('#input .mention-chip')).toHaveCount(0);

  await page.locator('#convItems .conv').filter({ hasText: 'Harbor Picnic' }).click();
  await expect(page.locator('#threadTitle')).toHaveText('Harbor Picnic');
  await expect(page.locator('#input .mention-chip')).toHaveText('@Sam Taylor');
  expect(await composerValue(page)).toBe(saved);
});

test('pastes a mention token as a chip and leaves surrounding text editable', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  const input = page.locator('#input');
  await input.click();
  await input.pressSequentially('see ', { delay: 15 });
  const token = `${NB}@Sam Taylor${NB} tomorrow`;
  await page.evaluate(async (text) => {
    await navigator.clipboard.writeText(text);
  }, token);
  await input.press('Control+v');
  await expect(page.locator('#input .mention-chip')).toHaveText('@Sam Taylor');
  expect(await composerValue(page)).toBe(`see ${token}`);
  await input.pressSequentially('!', { delay: 15 });
  expect(await composerValue(page)).toBe(`see ${token}!`);
});

test('mention chip stays light text on accent in the light appearance', async ({ page }) => {
  await pickMention(page, '@Ni', '@Nick Giarman');
  expectPill(await chipLook(page));
  const darkPage = (await chipLook(page)).pageBg;

  await page.evaluate(() => {
    const raw = JSON.parse(localStorage.getItem('tm.settings') || '{}');
    raw.appearance = 'light';
    localStorage.setItem('tm.settings', JSON.stringify(raw));
    document.documentElement.setAttribute('data-appearance', 'light');
  });
  const light = await chipLook(page);
  expectPill(light);
  const darkRGB = parseRGB(darkPage);
  const lightPage = parseRGB(light.pageBg);
  const lightBox = parseRGB(light.boxBg);
  expect(lightPage).toBeTruthy();
  expect((lightPage[0] + lightPage[1] + lightPage[2]) / 3).toBeGreaterThan((darkRGB[0] + darkRGB[1] + darkRGB[2]) / 3);
  expect((lightBox[0] + lightBox[1] + lightBox[2]) / 3).toBeGreaterThan(200);
});
