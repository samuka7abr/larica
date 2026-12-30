// One order from the list of restaurants to the arrival, with made up
// restaurants and positions.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { expect, test } from '@playwright/test';

import { Gateway, ORDER, TOKEN } from '../gateway.js';
import { API_ORIGIN } from '../playwright.config.js';
import { OUTPUT, PAGE_FOR_PICTURES, TILES } from '../screenshots.config.js';

const PICKUP = { latitude: -23.5614, longitude: -46.6559 };
const DROPOFF = { latitude: -23.5489, longitude: -46.6237 };
const RESTAURANTS = [
  { id: 'burger-house', name: 'Burger House', ...PICKUP },
  { id: 'pizza-place', name: 'Pizza Place', latitude: -23.5505, longitude: -46.6333 },
];
const ITEMS = [
  { id: 'classic-burger', name: 'Classic burger', price_cents: 2590, available: true },
  { id: 'fries', name: 'French fries', price_cents: 1290, available: true },
  { id: 'soda', name: 'Soda', price_cents: 700, available: true },
  { id: 'milkshake', name: 'Milkshake', price_cents: 1890, available: false },
];
// The recorded way from the restaurant to the address, with the driver most of
// the way there.
const { routes } = JSON.parse(readFileSync('../../internal/simulator/domain/routes.json', 'utf8'));
const route = routes.find((r) => r.from === 'burger-house' && r.to === 'c09').points;
const WAY = route.slice(0, Math.ceil(route.length * 0.7));

async function start(page) {
  const gateway = new Gateway();
  await gateway.start();
  gateway.page = PAGE_FOR_PICTURES;
  await page.route(`${API_ORIGIN}/**`, (route) => {
    const { pathname } = new URL(route.request().url());
    const reply = (json) => route.fulfill({ json, headers: { 'Access-Control-Allow-Origin': '*' } });
    if (pathname === '/restaurants') return reply({ restaurants: RESTAURANTS });
    if (pathname === '/orders') return reply({ id: ORDER, total_cents: 6470 });
    return reply({ ...RESTAURANTS[0], items: ITEMS });
  });
  return gateway;
}

async function order(page, scheme, suffix, { wide = false } = {}) {
  // Without motion, the driver jumps from point to point and the trail keeps to
  // the streets.
  await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
  const gateway = await start(page);
  // On a phone, the map is not on every screen.
  const shoot = async (name, map = true) => {
    if (TILES && (map || wide)) {
      await expect(page.locator('.leaflet-tile-loaded').first()).toBeVisible({ timeout: 15_000 });
    }
    await page.waitForTimeout(1500); // the other tiles, and the camera
    await page.screenshot({ path: resolve(OUTPUT, `web-${name}${suffix}.png`), animations: 'disabled' });
  };
  const restaurants = page.getByRole('list', { name: 'Restaurantes' }).getByRole('button');
  const add = (item) => page.getByRole('button', { name: `Adicionar um ${item}` }).click();

  await page.goto(`${gateway.url}/tracking/#token=${TOKEN}`);
  await expect(restaurants).toHaveCount(2);
  await shoot('home', false);
  await restaurants.filter({ hasText: 'Burger House' }).click();
  await add('Classic burger');
  await add('Classic burger');
  await add('French fries');
  await shoot('menu', false);
  await page.getByRole('button', { name: /Ver carrinho/ }).click();
  await shoot('cart');
  await page.getByRole('button', { name: 'Fazer pedido' }).click();
  const stream = await gateway.connection();
  stream.status('preparing', { pickup: PICKUP, dropoff: DROPOFF });
  await shoot('preparing');
  stream.onTheWay();
  for (const [i, [latitude, longitude]] of WAY.entries()) {
    stream.location({ latitude, longitude }, i);
  }
  await shoot('tracking');
  stream.nearby();
  await expect(page.getByRole('alert').filter({ hasText: 'chegando' })).toBeVisible();
  await shoot('arrival');
  await gateway.stop();
}

test('phone, light', async ({ page }) => order(page, 'light', ''));
test('phone, dark', async ({ page }) => order(page, 'dark', '-dark'));

test.describe('desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 }, deviceScaleFactor: 1, isMobile: false, hasTouch: false });
  test('light', async ({ page }) => order(page, 'light', '-desktop', { wide: true }));
  test('dark', async ({ page }) => order(page, 'dark', '-desktop-dark', { wide: true }));
});
