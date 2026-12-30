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
  const readme = (await import('node:fs')).readFileSync('../../README.md', 'utf8');
  const badges = [...readme.matchAll(/https:\/\/img\.shields\.io\/[^)]+/g)].map((m) => m[0]);
  const sheet = await (await browser.newContext({ viewport: { width: 1000, height: 120 } })).newPage();
  for (const url of badges) {
    const svg = await (await sheet.request.get(url)).text();
    console.log('badge', url.split('/badge/')[1], 'logo:', svg.includes('<image'));
  }
  await sheet.setContent(badges.map((u) => `<img src="${u}">`).join(' '), { waitUntil: 'networkidle' });
  await sheet.screenshot({ path: `${out}/badges.png` });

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
  const q = encodeURIComponent(`{ span.order_id = "${order}" }`);
  const found = await trace.request.get(`http://localhost:3000/api/datasources/proxy/uid/tempo/api/search?q=${q}`);
  const body = await found.json();
  console.log('tempo:', found.status(), body.traces?.length);
  const trace_id = body.traces[0].traceID;
  await trace.goto(`${traces}&var-trace_id=${trace_id}`);
  await trace.waitForTimeout(8000);
  await shoot(trace, 'trace');
  for (const [uid, name, height] of [['larica', 'dashboard', 810], ['larica-realtime', 'dashboard-realtime', 1120]]) {
    const page = await open({ ...desk, viewport: { width: 1440, height } }, `http://localhost:3000/d/${uid}?from=now-10m&to=now&kiosk`);
    await page.waitForTimeout(8000);
    await shoot(page, name);
  }
} finally {
  console.log('console errors:', JSON.stringify([...new Set(problems)].slice(0, 20), null, 2));
  await browser.close();
}
