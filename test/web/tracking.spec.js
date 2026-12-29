import { DROPOFF, ORDER, PICKUP, TOKEN, expect, test } from './gateway.js';
import { PAGE_WITH_TILES, TILE_ORIGIN } from './playwright.config.js';

const between = (share) => ({
  latitude: PICKUP.latitude + (DROPOFF.latitude - PICKUP.latitude) * share,
  longitude: PICKUP.longitude + (DROPOFF.longitude - PICKUP.longitude) * share,
});

const title = (page) => page.getByRole('heading', { level: 1 });
const notice = (page) => page.getByRole('alert');
const connection = (page) => page.locator('#connection');
const driver = (page) => page.getByTitle('Entregador');
const stored = (page) => page.evaluate(() => JSON.parse(sessionStorage.getItem('larica.tracking')));

// Distance on the screen, which does not change if the camera moves the map.
async function distanceToHome(page) {
  const from = await driver(page).boundingBox();
  const to = await page.getByTitle('Seu endereço').boundingBox();
  return Math.hypot(from.x - to.x, from.y - to.y);
}

async function onTheWay(page, gateway) {
  await page.goto(gateway.link());
  const stream = await gateway.connection();
  stream.onTheWay();
  stream.location(between(0.2));
  await expect(driver(page)).toBeVisible();
  return stream;
}

test('shows the status and the progress of the order', async ({ page, gateway }) => {
  await page.goto(gateway.link());
  const stream = await gateway.connection();
  expect(stream.url).toBe(`/tracking/orders/${ORDER}`);
  stream.status('preparing');
  await expect(title(page)).toHaveText('Preparando o seu pedido');
  await expect(page.locator('[aria-current="step"]')).toHaveText('Preparo');
  await expect(connection(page)).toBeHidden();

  // A comment, and an event that arrives in pieces.
  stream.write(': keep-alive\n\nevent: sta');
  stream.write('tus\r\nid: driver_assigned\r\ndata: {"status":"driver_assigned"}\r\n\r\n');
  await expect(title(page)).toHaveText('Entregador a caminho do restaurante');
  stream.status('refunding', { cancel_reason: 'no_driver_available' });
  await expect(page.locator('#detail')).toHaveText('Não encontramos um entregador. Estamos devolvendo o seu dinheiro.');
  await expect(page.getByRole('list', { name: 'Andamento do pedido' })).toBeHidden();
});

test('the marker glides to each new position', async ({ page, gateway }) => {
  const stream = await onTheWay(page, gateway);
  const before = await distanceToHome(page);
  // Records where the marker is at every frame.
  await page.evaluate(() => {
    window.seen = new Set();
    const watch = () => {
      window.seen.add(document.querySelector('.pin-driver').style.transform);
      requestAnimationFrame(watch);
    };
    watch();
  });
  stream.location(between(0.8), 2);
  await expect.poll(() => distanceToHome(page)).toBeLessThan(before / 2);
  expect(await page.evaluate(() => window.seen.size)).toBeGreaterThan(5);
});

test('the marker jumps when motion is reduced', async ({ page, gateway }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const stream = await onTheWay(page, gateway);
  const before = await distanceToHome(page);
  await page.evaluate(() => {
    window.seen = new Set();
    new MutationObserver(() => window.seen.add(document.querySelector('.pin-driver').style.transform)).observe(
      document.querySelector('.pin-driver'),
      { attributeFilter: ['style'] },
    );
  });
  stream.location(between(0.8), 4);
  await expect.poll(() => distanceToHome(page)).toBeLessThan(before / 2);
  expect(await page.evaluate(() => window.seen.size)).toBe(1);
});

test('the arrival is announced once, across reconnections and reloads', async ({ page, gateway }) => {
  const first = await onTheWay(page, gateway);
  await page.evaluate(() => {
    window.announced = 0;
    new MutationObserver((changes) => {
      window.announced += changes.filter((c) => c.addedNodes.length).length;
    }).observe(document.getElementById('notice'), { childList: true });
  });
  first.nearby();
  await expect(notice(page)).toContainText('Seu entregador está chegando!');
  first.end();

  const second = await gateway.connection();
  expect(second.headers['last-event-id']).toBe('picked_up+nearby');
  second.nearby(); // as from a gateway that repeats it
  second.location(between(0.9), 8);
  await expect.poll(async () => (await stored(page)).position.latitude).toBe(between(0.9).latitude);
  expect(await page.evaluate(() => window.announced)).toBe(1);
  await page.getByRole('button', { name: 'Ok' }).click();
  await expect(notice(page)).toBeHidden();

  await page.reload();
  const third = await gateway.connection();
  // What is known comes back before the server says anything.
  await expect(title(page)).toHaveText('Seu pedido saiu para entrega');
  await expect(driver(page)).toBeVisible();
  expect(third.headers['last-event-id']).toBe('picked_up+nearby');
  third.nearby();
  third.status('delivered');
  await expect(title(page)).toHaveText('Pedido entregue');
  await expect(notice(page)).toBeHidden();
});

test('a camera moved by hand stays until it is asked back', async ({ page, gateway }) => {
  const stream = await onTheWay(page, gateway);
  const recenter = page.getByRole('button', { name: 'Centralizar' });
  await expect(recenter).toBeHidden();
  await page.getByRole('button', { name: 'Aproximar' }).click();
  await expect(recenter).toBeVisible();
  stream.location(between(0.5), 4);
  await expect(recenter).toBeVisible();
  await recenter.click();
  await expect(recenter).toBeHidden();
});

test('the distance to the driver is said', async ({ page, gateway }) => {
  const stream = await onTheWay(page, gateway);
  stream.location(between(0.9), 4);
  await expect(page.locator('#distance')).toHaveText('A 230 m de você, em linha reta');
});

test('the token leaves the address bar and only goes in the header', async ({ page, gateway }) => {
  await page.goto(gateway.link());
  const stream = await gateway.connection();
  expect(page.url()).toBe(`${gateway.url}/tracking/`);
  expect(stream.headers.authorization).toBe(`Bearer ${TOKEN}`);
  expect(await page.evaluate(() => performance.getEntriesByType('resource').map((e) => e.name).join())).not.toContain(TOKEN);
  // The fixtures check the URLs, the Referer and the console.
});

test('a link opened in the same tab replaces the order', async ({ page, gateway }) => {
  const first = await onTheWay(page, gateway);
  first.nearby();
  await expect(notice(page)).toBeVisible();
  const other = '0b7d8c2a-51f4-4c8e-9d3e-2f1a6b7c8d90';
  await page.goto(gateway.link(other));
  await expect.poll(() => gateway.streams.at(-1).url).toBe(`/tracking/orders/${other}`);
  expect(gateway.streams.at(-1).headers['last-event-id']).toBeUndefined();
  await expect(notice(page)).toBeHidden();
  expect(page.url()).toBe(`${gateway.url}/tracking/`);
});

for (const status of ['delivered', 'cancelled']) {
  test(`does not reconnect after ${status}`, async ({ page, gateway }) => {
    await page.clock.install();
    const stream = await onTheWay(page, gateway);
    stream.status(status);
    stream.end();
    await expect(driver(page)).toBeHidden();
    await page.clock.fastForward('05:00');
    await page.reload();
    await expect(title(page)).toHaveText(status === 'delivered' ? 'Pedido entregue' : 'Pedido cancelado');
    await page.clock.fastForward('05:00');
    expect(gateway.streams).toHaveLength(1);
    expect((await stored(page)).token).toBeUndefined();
  });
}

test('an expired token is said clearly and ends the attempts', async ({ page, gateway }) => {
  await page.clock.install();
  gateway.answer = 401;
  await page.goto(gateway.link());
  await expect(title(page)).toHaveText('Seu link expirou');
  await expect(connection(page)).toBeHidden();
  await page.clock.fastForward('05:00');
  await page.reload();
  await expect(title(page)).toHaveText('Seu link expirou');
  await page.clock.fastForward('05:00');
  expect(gateway.streams).toHaveLength(1);
});

test('reconnects after failures, waiting longer each time', async ({ page, gateway }) => {
  await page.clock.install();
  await page.addInitScript(() => {
    Math.random = () => 1; // the longest wait of the jitter
  });
  gateway.answer = 503;
  await page.goto(gateway.link());
  await gateway.connection();
  await expect(connection(page)).toHaveText('Reconectando…');
  for (const wait of [1000, 2000, 4000]) {
    const before = gateway.streams.length;
    await page.clock.runFor(wait - 500);
    expect(gateway.streams).toHaveLength(before);
    await page.clock.runFor(600);
    await gateway.connection();
    await expect(connection(page)).toHaveText('Reconectando…');
  }
  gateway.answer = 200;
  await page.clock.runFor(8100);
  const stream = await gateway.connection();
  stream.status('preparing');
  await expect(title(page)).toHaveText('Preparando o seu pedido');
  await expect(connection(page)).toBeHidden();
});

test('reconnects when the server goes silent', async ({ page, gateway }) => {
  await page.clock.install();
  const stream = await onTheWay(page, gateway);
  await page.clock.fastForward('00:45');
  await expect(connection(page)).toHaveText('Reconectando…');
  await page.clock.runFor(2000);
  await gateway.connection();
  await expect.poll(() => stream.response.destroyed).toBe(true);
});

test('an order that does not exist is said, and tried again', async ({ page, gateway }) => {
  gateway.answer = 404;
  await page.goto(gateway.link());
  await expect(title(page)).toHaveText('Não encontramos este pedido');
  gateway.answer = 200;
  await gateway.connection();
  const stream = await gateway.connection();
  stream.status('preparing');
  await expect(title(page)).toHaveText('Preparando o seu pedido');
});

test('without a link, asks for it', async ({ page, gateway }) => {
  await page.goto(`${gateway.url}/tracking/`);
  await expect(title(page)).toHaveText('Abra o link do seu pedido');
  expect(gateway.streams).toHaveLength(0);
});

test('without a background, works alone and still credits OpenStreetMap', async ({ page, gateway, external }) => {
  const stream = await onTheWay(page, gateway);
  stream.location(between(0.6), 4);
  stream.nearby();
  await expect(notice(page)).toBeVisible();
  await expect(page.getByRole('link', { name: '© OpenStreetMap' })).toBeVisible();
  await expect(page.locator('.leaflet-tile')).toHaveCount(0);
  expect(external).toEqual([]);
});

test('takes the tiles from the configured server, which only learns the origin', async ({ page, gateway, external }) => {
  gateway.page = PAGE_WITH_TILES;
  await onTheWay(page, gateway);
  await expect.poll(() => external.length).toBeGreaterThan(0);
  for (const { url, headers } of external) {
    expect(new URL(url).origin).toBe(TILE_ORIGIN);
    expect(headers.referer).toBe(`${gateway.url}/`);
  }
});

for (const scheme of ['light', 'dark']) {
  test(`fits a phone in ${scheme} mode`, async ({ page, gateway }) => {
    await page.emulateMedia({ colorScheme: scheme });
    const stream = await onTheWay(page, gateway);
    stream.nearby();
    await expect(notice(page)).toBeVisible();
    expect(await page.evaluate(() => [document.documentElement.scrollWidth <= innerWidth, document.documentElement.scrollHeight <= innerHeight])).toEqual([true, true]);
  });
}
