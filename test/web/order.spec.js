// The order made on the page. Order and Restaurant are faked here; the gateway
// is the one of the other tests.
import { ORDER, TOKEN, expect, test } from './gateway.js';
import { API_ORIGIN, PAGE_WITH_APIS } from './playwright.config.js';

const MENU = {
  id: 'burger-house',
  name: 'Burger House',
  latitude: -23.5614,
  longitude: -46.6559,
  items: [
    { id: 'classic-burger', name: 'Classic burger', price_cents: 2590, available: true },
    { id: 'milkshake', name: 'Milkshake', price_cents: 1890, available: false },
  ],
};

// Answers the calls of the page to the two APIs. answers has one entry for each
// POST of an order, and the last one repeats.
async function fakeAPIs(page, ...answers) {
  const orders = [];
  const reply = (route, status, body) =>
    route.fulfill({ status, json: body, headers: { 'Access-Control-Allow-Origin': '*' } });
  await page.route(`${API_ORIGIN}/**`, async (route) => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (pathname === '/restaurants') return reply(route, 200, { restaurants: [MENU] });
    if (pathname === '/restaurants/burger-house/menu') return reply(route, 200, MENU);
    orders.push({ headers: request.headers(), body: request.postDataJSON() });
    const answer = answers[Math.min(orders.length, answers.length) - 1];
    await answer.wait;
    const body = answer.code ? { error: { code: answer.code } } : { id: ORDER, total_cents: 5180 };
    return reply(route, answer.status ?? 202, body);
  });
  return orders;
}

async function open(page, gateway) {
  gateway.page = PAGE_WITH_APIS;
  await page.goto(`${gateway.url}/tracking/#token=${TOKEN}`);
}

const title = (page) => page.getByRole('heading', { level: 1 });
const burger = (page) => page.getByRole('spinbutton', { name: /Classic burger/ });
const button = (page) => page.getByRole('button', { name: /Fazer pedido|Enviando/ });

test('orders from the menu and follows the order, without sending a price', async ({ page, gateway }) => {
  const orders = await fakeAPIs(page, {});
  await open(page, gateway);
  await expect(title(page)).toHaveText('Faça o seu pedido');
  await expect(button(page)).toBeDisabled();
  await expect(page.getByRole('spinbutton', { name: /Milkshake/ })).toBeDisabled();
  await expect(page.getByText('Indisponível')).toBeVisible();

  await burger(page).fill('2');
  await button(page).click();
  const stream = await gateway.connection();
  expect(stream.url).toBe(`/tracking/orders/${ORDER}`);
  stream.status('preparing');
  await expect(title(page)).toHaveText('Preparando o seu pedido');
  await expect(page.getByText(/Total: R\$\s51,80/)).toBeVisible();
  await expect(button(page)).toHaveCount(0);

  expect(orders).toHaveLength(1);
  expect(orders[0].headers.authorization).toBe(`Bearer ${TOKEN}`);
  expect(orders[0].body).toEqual({
    restaurant_id: 'burger-house',
    items: [{ menu_item_id: 'classic-burger', quantity: 2 }],
    dropoff: { address: 'Praça da Sé, 1', latitude: -23.5489, longitude: -46.6237 },
  });
});

test('a double click makes one order', async ({ page, gateway }) => {
  let answer;
  const orders = await fakeAPIs(page, { wait: new Promise((resolve) => (answer = resolve)) });
  await open(page, gateway);
  await burger(page).fill('1');
  await button(page).dblclick();
  await expect(button(page)).toBeDisabled();
  await burger(page).press('Enter');
  answer();
  await gateway.connection();
  expect(orders).toHaveLength(1);
});

test('a refusal is shown, and trying again keeps the key', async ({ page, gateway }) => {
  const orders = await fakeAPIs(
    page,
    { status: 503, code: 'menu_unavailable' },
    { status: 422, code: 'not_on_the_menu' },
    {},
  );
  await open(page, gateway);
  await burger(page).fill('1');
  await button(page).click();
  await expect(page.getByRole('alert').filter({ hasText: 'fora do ar' })).toBeVisible();
  await button(page).click();
  await expect(page.getByRole('alert').filter({ hasText: 'saiu do cardápio' })).toBeVisible();
  await expect(burger(page)).toHaveValue('1');

  // Another order, so another key.
  await burger(page).fill('2');
  await button(page).click();
  await gateway.connection();
  const keys = orders.map((order) => order.headers['idempotency-key']);
  expect(keys[1]).toBe(keys[0]);
  expect(keys[2]).not.toBe(keys[0]);
});
