// An order followed on the page, with every service running.
import { expect, test } from '@playwright/test';

import { restart, run, slowDrivers, usualDrivers } from './system.js';

// Slow enough to see the driver on the way, and to restart services before the
// arrival.
test.beforeAll(() => slowDrivers('6'));
test.afterAll(() => usualDrivers());

// The trip takes a few minutes at most.
const onTheWay = { timeout: 4 * 60_000 };

// Opens the page of a new order, from the link that "make demo" prints, and
// counts the times that the arrival is announced.
async function follow(page) {
  // The background of the map is not part of this system.
  await page.route(
    (url) => url.hostname !== 'localhost',
    (route) => route.abort(),
  );
  await page.addInitScript(() => {
    document.addEventListener('DOMContentLoaded', () => {
      new MutationObserver((changes) => {
        if (!changes.some((change) => change.addedNodes.length)) return;
        const count = Number(sessionStorage.getItem('test.arrivals') ?? 0);
        sessionStorage.setItem('test.arrivals', count + 1);
      }).observe(document.getElementById('notice'), { childList: true });
    });
  });
  await page.goto(await run('sh', ['scripts/demo.sh']));
  await expect(page.getByTitle('Entregador')).toBeVisible(onTheWay);
}

const arrivals = (page) => page.evaluate(() => Number(sessionStorage.getItem('test.arrivals') ?? 0));
const title = (page) => page.getByRole('heading', { level: 1 });
const notice = (page) => page.getByRole('alert');

test('the marker moves and the arrival is announced once', async ({ page }) => {
  await follow(page);
  const marker = page.getByTitle('Entregador');
  const before = await marker.boundingBox();
  await expect.poll(() => marker.boundingBox(), onTheWay).not.toEqual(before);

  await expect(notice(page)).toContainText('Seu entregador está chegando!', onTheWay);
  await expect(title(page)).toHaveText('Pedido entregue', onTheWay);
  expect(await arrivals(page)).toBe(1);
});

test('restarts during the delivery neither lose nor repeat the arrival', async ({ page }) => {
  await follow(page);
  expect(await arrivals(page)).toBe(0);
  await restart('realtime', 'delivery');
  // The driver is still on the way, so the warning was not given to a service
  // that was about to stop.
  expect(await arrivals(page)).toBe(0);

  await expect(notice(page)).toContainText('Seu entregador está chegando!', onTheWay);
  // The new gateway reads the arrival again from Kafka.
  await restart('realtime');
  await expect(title(page)).toHaveText('Pedido entregue', onTheWay);
  expect(await arrivals(page)).toBe(1);
});
