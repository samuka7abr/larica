// Temporary: pictures of the running system. Removed before the merge.
import { chromium, devices } from '@playwright/test';

const [orderLink, menuLink, out] = process.argv.slice(2);
const order = new URLSearchParams(new URL(orderLink).hash.slice(1)).get('order');
const browser = await chromium.launch();
const problems = [];

async function open(options, link) {
  const context = await browser.newContext(options);
  const page = await context.newPage();
  page.on('console', (m) => m.type() === 'error' && problems.push(m.text()));
  page.on('pageerror', (e) => problems.push(e.message));
  await page.goto(link);
  return page;
}
const shoot = async (page, name) => {
  await page.waitForTimeout(2500);
  await page.screenshot({ path: `${out}/${name}.png` });
};

try {
  const phone = await open(devices['Pixel 7'], orderLink);
  await phone.getByText('Seu pedido saiu para entrega').waitFor({ timeout: 240_000 });
  await phone.waitForTimeout(6000);
  await shoot(phone, 'live-tracking');
  const menu = await open(devices['Pixel 7'], menuLink);
  await shoot(menu, 'live-home');
  await phone.getByText('Pedido entregue').first().waitFor({ timeout: 240_000 });
  await shoot(phone, 'live-delivered');

  const desk = { viewport: { width: 1440, height: 900 }, colorScheme: 'dark' };
  const traces = `http://localhost:3000/d/larica-traces?var-order_id=${order}&from=now-15m&to=now&kiosk`;
  await phone.waitForTimeout(30_000); // the last spans reach Tempo
  const trace = await open({ viewport: { width: 1440, height: 1100 }, colorScheme: 'dark' }, traces);
  const id = trace.getByRole('link', { name: /^[0-9a-f]{16,32}$/ }).first();
  await id.waitFor({ timeout: 60_000 });
  const trace_id = (await id.textContent()).trim();
  await trace.goto(`${traces}&var-trace_id=${trace_id}`);
  await trace.waitForTimeout(8000);
  await shoot(trace, 'trace');
  for (const [uid, name, height] of [['larica', 'dashboard', 760], ['larica-realtime', 'dashboard-realtime', 1120]]) {
    const page = await open({ ...desk, viewport: { width: 1440, height } }, `http://localhost:3000/d/${uid}?from=now-10m&to=now&kiosk`);
    await page.waitForTimeout(8000);
    await shoot(page, name);
  }
} finally {
  console.log('console errors:', JSON.stringify([...new Set(problems)].slice(0, 20), null, 2));
  await browser.close();
}
