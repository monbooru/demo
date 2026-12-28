import { chromium } from 'playwright';

const start = process.env.START;
const copyOrigin = new URL(start).origin;
const shots = process.env.SHOTS;
const pairs = Number(process.env.PAIRS);
const dropped = Number(process.env.DROPPED);
const failures = [];
const offline = 'monloader has no internet access in this demo.';

function fail(msg) {
  failures.push(msg);
  console.log(`FAIL ${msg}`);
}

async function watch(page, label, expected) {
  page.on('console', (m) => {
    if (m.type() !== 'error') return;
    if (expected.some((e) => m.text().includes(e))) return;
    fail(`${label}: console error: ${m.text()}`);
  });
  page.on('pageerror', (e) => fail(`${label}: page error: ${e.message}`));
  page.on('response', async (r) => {
    const u = new URL(r.url());
    if (u.origin !== copyOrigin) return;
    if (r.status() >= 500) fail(`${label}: ${r.status()} on ${r.request().method()} ${u.pathname}`);
    if (r.status() === 403) {
      const body = await r.text().catch(() => '');
      if (!body.includes(offline)) fail(`${label}: refused ${r.request().method()} ${u.pathname}: ${body.trim()}`);
    }
  });
}

async function visit(page, path, label) {
  const res = await page.goto(copyOrigin + path, { waitUntil: 'networkidle' });
  if (!res || res.status() !== 200) fail(`${label}: ${path} answered ${res && res.status()}`);
  const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  if (wide > 1) fail(`${label}: ${path} scrolls sideways by ${wide}px`);
  if (shots) await page.screenshot({ path: `${shots}/${label}-${path.replace(/[^a-z0-9]+/gi, '_') || 'home'}.png` });
}

async function begin(browser, label, ip, viewport) {
  const ctx = await browser.newContext({ viewport, extraHTTPHeaders: { 'X-Real-Ip': ip }, reducedMotion: 'reduce' });
  const page = await ctx.newPage();
  const expected = [];
  await watch(page, label, expected);
  await page.goto(start, { waitUntil: 'load' });
  if (!(await page.getByRole('button', { name: 'Start the demo' }).isVisible())) {
    fail(`${label}: no Start button on ${start}`);
    return { ctx, page, expected };
  }
  await page.getByRole('button', { name: 'Start the demo' }).click();
  await page.getByRole('button', { name: 'Start the demo' }).waitFor({ state: 'detached', timeout: 30000 }).catch(() => fail(`${label}: Start did not open a copy`));
  await page.waitForLoadState('networkidle');
  return { ctx, page, expected };
}

const browser = await chromium.launch();
try {
  const { ctx, page, expected } = await begin(browser, 'desktop', '10.9.0.1', { width: 1440, height: 900 });
  const banner = await page.evaluate(() => getComputedStyle(document.body, '::before').content);
  if (!banner.includes('monbooru demo')) fail(`desktop: no demo banner (${banner})`);
  const tagHref = await page.locator('a[href^="/tags/"]').first().getAttribute('href').catch(() => null);
  const there = [];
  for (const id of [73, 55, 64, 1, 2, 3, 6, 7]) {
    if ((await page.request.get(`${copyOrigin}/images/${id}`)).status() === 200) there.push(id);
    else if (dropped === 0) fail(`desktop: image ${id} is missing`);
  }
  if (8 - there.length > dropped) fail(`desktop: ${8 - there.length} images are missing, ${dropped} were dropped`);
  const main = there[0];
  const spare = there.findLast((id) => id < 8);
  const images = [`/images/${main}`, `/images/${main}/relations`];
  if (there.includes(64)) images.push('/images/64', '/images/64/read');
  if (there.includes(55) && main !== 55) images.push('/images/55');
  for (const path of ['/', '/?q=inbox:true', '/?q=konpaku_youmu', '/tags', tagHref || '/tags', '/categories', '/collections',
    '/relations', '/relations/browse', '/relations/session', '/settings', ...images]) {
    await visit(page, path, 'desktop');
  }
  const upload = await page.goto(`${copyOrigin}/?q=inbox:true`).then(() => page.locator('#inbox-upload').isVisible().catch(() => false));
  if (upload) fail('desktop: the upload box shows');

  await visit(page, `/images/${main}`, 'desktop');
  const input = page.locator('input[placeholder^="Add tags"]').first();
  const suggest = page.waitForResponse((r) => r.url().includes('/suggest') && r.status() === 200, { timeout: 10000 }).catch(() => null);
  await input.click();
  await input.pressSequentially('konp', { delay: 60 });
  if (!(await suggest)) fail('desktop: no tag suggestions while typing');
  await input.fill('demo_test_tag');
  await input.press('Enter');
  await page.getByText('demo_test_tag').first().waitFor({ timeout: 10000 }).catch(() => fail('desktop: the added tag does not show'));

  expected.push('403');
  const lookup = page.getByRole('button', { name: /Lookup online boorus/i });
  if (await lookup.isVisible().catch(() => false)) {
    await lookup.click();
    const confirm = page.locator('dialog[open]').getByRole('button', { name: /Lookup online boorus/i });
    await confirm.waitFor({ timeout: 5000 }).then(() => confirm.click()).catch(() => {});
    await page.getByText(offline).first().waitFor({ timeout: 10000 }).catch(() => fail('desktop: the lookup refusal does not say monloader is offline'));
  } else {
    fail('desktop: no monloader lookup button on an image page');
  }
  expected.pop();

  if (process.env.PTR === 'on') {
    await page.getByText('connected to monloader').first().waitFor({ timeout: 30000 }).catch(() => {});
    await visit(page, `/images/${main}`, 'desktop');
    await page.locator('#ptr-contrib-panel .ptr-contrib-title').waitFor({ timeout: 15000 }).catch(() => fail('desktop: no PTR panel on an image page'));
  }

  await visit(page, '/relations/session', 'desktop');
  const skip = page.getByRole('button', { name: /Skip/ }).first();
  if (await skip.isVisible().catch(() => false)) {
    await Promise.all([page.waitForLoadState('networkidle'), skip.click()]);
    if (pairs >= 2) await page.getByText(/danbooru_8419750|danbooru_7966590/).first().waitFor({ timeout: 10000 }).catch(() => fail('desktop: the Youmu pair is not next in the relations session'));
  } else if (pairs > 0) {
    fail('desktop: no relations session to skip');
  }

  const del = await page.request.delete(`${copyOrigin}/images/${spare}`, { headers: { 'Hx-Request': 'true', 'Sec-Fetch-Site': 'same-origin', Origin: copyOrigin } });
  if (del.status() >= 400) fail(`desktop: deleting an image answered ${del.status()}`);
  const gone = await page.request.get(`${copyOrigin}/images/${spare}`);
  if (gone.status() !== 404) fail(`desktop: a deleted image still answers ${gone.status()}`);

  for (const [method, path] of [['GET', '/api/v1/images/search'], ['POST', '/settings/auth/password'], ['POST', '/upload'], ['GET', '/settings/galleries/default/export']]) {
    const r = await page.request.fetch(copyOrigin + path, { method, headers: { Origin: copyOrigin } });
    if (r.status() !== 403) fail(`desktop: ${method} ${path} answered ${r.status()}, not 403`);
  }

  const phone = await begin(browser, 'phone', '10.9.1.1', { width: 390, height: 844 });
  for (const path of ['/', '/tags', `/images/${main}`, '/relations/session', '/settings']) await visit(phone.page, path, 'phone');
  const other = await phone.page.request.get(`${copyOrigin}/?q=demo_test_tag`);
  if ((await other.text()).includes(`href="/images/${main}"`)) fail("phone: sees the desktop visitor's tag");
  await phone.ctx.close();
  await ctx.close();
} finally {
  await browser.close();
}

console.log(failures.length ? `${failures.length} failures` : 'all good');
process.exit(failures.length ? 1 : 0);
