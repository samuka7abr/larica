// The order made on the page: restaurants, menu, cart and address. Order and
// Restaurant are faked here; the gateway is the one of the other tests.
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
const tab = (page, name) => page.getByRole('navigation', { name: 'Principal' }).getByRole('button', { name });
const restaurant = (page) => page.getByRole('list', { name: 'Restaurantes' }).getByRole('button', { name: /Burger House/ });
const add = (page) => page.getByRole('button', { name: 'Adicionar um Classic burger' });
const toCart = (page) => page.getByRole('button', { name: /Ver carrinho/ });

// Opens the menu, chooses burgers and goes to the cart.
async function fill(page, quantity) {
  await restaurant(page).click();
  await burger(page).fill(String(quantity));
  await toCart(page).click();
}

test('orders from the menu and follows the order, without sending a price', async ({ page, gateway }) => {
  const orders = await fakeAPIs(page, {});
  await open(page, gateway);
  await expect(title(page)).toHaveText('Faça o seu pedido');
  await restaurant(page).click();
  await expect(title(page)).toHaveText('Burger House');
  await expect(page.getByRole('spinbutton', { name: /Milkshake/ })).toHaveCount(0);
  await expect(page.getByText('Indisponível')).toBeVisible();
  await expect(toCart(page)).toBeHidden();

  await add(page).click();
  await add(page).click();
  await expect(burger(page)).toHaveValue('2');
  await expect(toCart(page)).toContainText(/2 itens[\s\S]*R\$\s51,80/);
  await toCart(page).click();
  await expect(title(page)).toHaveText('Seu carrinho');
  await button(page).click();
  const stream = await gateway.connection();
  expect(stream.url).toBe(`/tracking/orders/${ORDER}`);
  stream.status('preparing');
  await expect(title(page)).toHaveText('Preparando o seu pedido');
  await expect(page.getByText(/Total: R\$\s51,80/)).toBeVisible();
  await expect(button(page)).toHaveCount(0);
  // As it is seen: a flex box drops the space between its parts.
  expect(await page.locator('#summary summary').innerText()).toBe('Itens do pedido · Burger House');

  expect(orders).toHaveLength(1);
  expect(orders[0].headers.authorization).toBe(`Bearer ${TOKEN}`);
  expect(orders[0].body).toEqual({
    restaurant_id: 'burger-house',
    items: [{ menu_item_id: 'classic-burger', quantity: 2 }],
    dropoff: { address: 'Praça da Sé, 1', latitude: -23.5489, longitude: -46.6237 },
  });
});

test('an item not chosen keeps the size of the others', async ({ page, gateway }) => {
  await fakeAPIs(page, {});
  await open(page, gateway);
  await restaurant(page).click();
  const row = page.getByRole('list', { name: 'Cardápio' }).getByRole('listitem').filter({ hasText: 'Classic burger' });
  await expect(burger(page)).toHaveValue('0');
  const unchosen = (await row.boundingBox()).height;
  await add(page).click();
  await expect(burger(page)).toHaveValue('1');
  expect((await row.boundingBox()).height).toBe(unchosen);
  expect(unchosen).toBeLessThan(100);
});

test('a double click makes one order', async ({ page, gateway }) => {
  let answer;
  const orders = await fakeAPIs(page, { wait: new Promise((resolve) => (answer = resolve)) });
  await open(page, gateway);
  await fill(page, 1);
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
  await fill(page, 1);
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

test('the cart survives a reload and can be emptied', async ({ page, gateway }) => {
  await fakeAPIs(page, {});
  await open(page, gateway);
  await fill(page, 1);
  await page.reload();
  await tab(page, /Carrinho/).click();
  await expect(burger(page)).toHaveValue('1');
  await page.getByRole('button', { name: 'Remover um Classic burger' }).click();
  await expect(page.getByText('O carrinho está vazio.')).toBeVisible();
  await expect(button(page)).toHaveCount(0);
});

test('after ordering, the menu is only read', async ({ page, gateway }) => {
  await fakeAPIs(page, {});
  await open(page, gateway);
  await fill(page, 2);
  await button(page).click();
  await gateway.connection();
  await page.getByText('Itens do pedido').click();
  await expect(page.getByText('2 × Classic burger')).toBeVisible();
  await tab(page, 'Início').click();
  await restaurant(page).click();
  await expect(page.getByText('Você já fez o seu pedido.')).toBeVisible();
  await expect(add(page)).toHaveCount(0);
});
