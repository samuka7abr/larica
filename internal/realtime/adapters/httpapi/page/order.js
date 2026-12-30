// The screens that make an order: the restaurants, a menu, the cart and the
// address on the map. They never send a price: Order asks the restaurant for
// them.

import { foodIcon, icon } from './icons.js';

const TIMEOUT = 10_000;
const RETRY = 3000;
const LIMIT = 99;
// Praça da Sé, until the customer points at another place on the map.
const HOME = { latitude: -23.5489, longitude: -46.6237 };

// Why the API refused an order, by the code of its error.
const REFUSALS = {
  not_on_the_menu: 'Um item saiu do cardápio. Confira o pedido.',
  menu_unavailable: 'O cardápio está fora do ar. Tente de novo em instantes.',
  invalid_order: 'O pedido não foi aceito. Confira os itens e o endereço.',
};

const byId = (id) => document.getElementById(id);
export const reais = (cents) => (cents / 100).toLocaleString('pt-BR', { style: 'currency', currency: 'BRL' });

// Straight line between two points, in words.
export function meters(a, b) {
  const rad = Math.PI / 180;
  const x = (b.longitude - a.longitude) * rad * Math.cos(((a.latitude + b.latitude) / 2) * rad);
  const y = (b.latitude - a.latitude) * rad;
  const m = Math.hypot(x, y) * 6_371_000;
  if (m < 1000) return `${Math.round(m / 10) * 10} m`;
  return `${(m / 1000).toLocaleString('pt-BR', { maximumFractionDigits: 1 })} km`;
}

// Not randomUUID, which needs HTTPS outside localhost.
const newKey = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');

function element(tag, properties, ...children) {
  const created = Object.assign(document.createElement(tag), properties);
  created.append(...children);
  return created;
}

function drawing(className, html) {
  const box = element('span', { className });
  box.innerHTML = html;
  return box;
}

// One of the colors of the style sheet, always the same for a restaurant.
const tone = (id) => [...id].reduce((hash, c) => (hash * 31 + c.charCodeAt(0)) >>> 0, 0) % 4;

// show changes the screen, and onPlaced is called once an order was accepted.
export function createShop({ apis, state, save, map, show, onPlaced, onExpired }) {
  const address = byId('address');
  const button = byId('place');
  let restaurants;
  let menu; // of the restaurant that is open
  let listed = false;
  let sending = false;
  let asked = 0; // to drop the answer of a restaurant that is no longer open

  state.point ??= HOME;
  address.value = state.address ?? address.value;

  const locked = () => Boolean(state.order);
  const cart = () => Object.entries(state.cart?.items ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const count = () => cart().reduce((sum, [, item]) => sum + item.quantity, 0);
  const subtotal = () => cart().reduce((sum, [, item]) => sum + item.quantity * item.price, 0);
  const quantity = (restaurant, id) => (state.cart?.restaurant.id === restaurant ? (state.cart.items[id]?.quantity ?? 0) : 0);

  const fail = (where, text) => {
    byId(where).textContent = text;
  };

  async function read(path) {
    const response = await fetch(apis.restaurant + path, { cache: 'no-store', signal: AbortSignal.timeout(TIMEOUT) });
    if (!response.ok) throw new Error(`status ${response.status}`);
    return response.json();
  }

  // Tries until it gets an answer that is still wanted.
  async function load(path, where, wanted) {
    while (wanted()) {
      try {
        const content = await read(path);
        if (!wanted()) return;
        fail(where, '');
        return content;
      } catch {
        fail(where, 'Não conseguimos carregar. Tentando de novo…');
        await new Promise((resolve) => setTimeout(resolve, RETRY));
      }
    }
  }

  // The amounts around the screens: the badge, the bar of the menu and the cart.
  function update() {
    const items = count();
    byId('badge').textContent = items || '';
    byId('cart-bar').hidden = locked() || !items;
    byId('cart-bar-count').textContent = items === 1 ? '1 item' : `${items} itens`;
    byId('cart-bar-total').textContent = reais(subtotal());
    byId('subtotal').textContent = reais(subtotal());
    byId('deliver-to').textContent = address.value.trim() || 'Escolha o endereço';
    button.disabled = sending || !items || !address.value.trim();
    button.textContent = sending ? 'Enviando…' : 'Fazer pedido';
  }

  function setQuantity(restaurant, item, wanted) {
    const amount = Math.max(0, Math.min(Math.floor(wanted) || 0, LIMIT));
    let note = '';
    if (state.cart?.restaurant.id !== restaurant.id) {
      if (!amount) return;
      if (count()) note = `O carrinho tinha itens de ${state.cart.restaurant.name} e foi esvaziado.`;
      const { id, name, latitude, longitude } = restaurant;
      state.cart = { restaurant: { id, name, latitude, longitude }, items: {} };
    }
    if (amount) state.cart.items[item.id] = { name: item.name, price: item.price_cents, quantity: amount };
    else delete state.cart.items[item.id];
    save();
    if (note) fail('menu-error', note);
    update();
  }

  // The buttons and the field of the quantity of one item.
  function stepper(restaurant, item, onEmpty) {
    const input = element('input', {
      type: 'number',
      name: item.id,
      min: 0,
      max: LIMIT,
      step: 1,
      inputMode: 'numeric',
      value: quantity(restaurant.id, item.id),
    });
    input.setAttribute('aria-label', `Quantidade de ${item.name}`);
    const box = element('div', { className: 'stepper' });
    const set = (amount) => {
      input.value = Math.max(0, Math.min(amount, LIMIT));
      setQuantity(restaurant, item, Number(input.value));
      box.classList.toggle('empty', !Number(input.value));
      if (!Number(input.value)) onEmpty?.();
    };
    const step = (text, label, by) => {
      const control = element('button', { type: 'button', textContent: text });
      control.setAttribute('aria-label', `${label} um ${item.name}`);
      control.addEventListener('click', () => set((Number(input.value) || 0) + by));
      return control;
    };
    input.addEventListener('input', () => {
      setQuantity(restaurant, item, Number(input.value));
      box.classList.toggle('empty', !Number(input.value));
    });
    input.addEventListener('change', () => set(Number(input.value) || 0));
    box.classList.toggle('empty', !Number(input.value));
    box.append(step('−', 'Remover', -1), input, step('+', 'Adicionar', 1));
    return box;
  }

  function row(name, price, ...more) {
    return element(
      'li',
      {},
      drawing('dish', foodIcon(name)),
      element('span', { className: 'what' }, element('strong', { textContent: name }), element('small', { textContent: price })),
      ...more,
    );
  }

  function showRestaurants() {
    byId('restaurants').replaceChildren(
      ...restaurants.map((restaurant) => {
        const card = element(
          'button',
          { type: 'button', className: 'card' },
          drawing(`cover tone-${tone(restaurant.id)}`, foodIcon(restaurant.name)),
          element('strong', { textContent: restaurant.name }),
          element('small', { textContent: `a ${meters(state.dropoff ?? state.point, restaurant)} do endereço` }),
        );
        card.addEventListener('click', () => open(restaurant));
        return element('li', {}, card);
      }),
    );
  }

  async function list() {
    if (listed) return;
    listed = true;
    const content = await load('/restaurants', 'home-error', () => true);
    restaurants = content.restaurants;
    if (!restaurants.length) fail('home-error', 'Nenhum restaurante disponível.');
    showRestaurants();
    pins();
  }

  function showMenu() {
    byId('menu').replaceChildren(
      ...menu.items.map((item) => {
        const line = row(item.name, item.available ? reais(item.price_cents) : 'Indisponível');
        if (!item.available) line.className = 'unavailable';
        else if (!locked()) line.append(stepper(menu, item));
        return line;
      }),
    );
  }

  // Asks for the menu of a restaurant. The cart follows its names and prices.
  async function fetchMenu(restaurant) {
    const request = ++asked;
    const content = await load(`/restaurants/${encodeURIComponent(restaurant.id)}/menu`, 'menu-error', () => request === asked);
    if (!content) return;
    menu = content;
    if (state.cart?.restaurant.id === menu.id) {
      for (const [id] of cart()) {
        const item = menu.items.find((found) => found.id === id && found.available);
        if (item) Object.assign(state.cart.items[id], { name: item.name, price: item.price_cents });
        else delete state.cart.items[id];
      }
      save();
    }
    showMenu();
    update();
    return true;
  }

  function open(restaurant) {
    byId('menu').replaceChildren();
    fail('menu-error', '');
    byId('menu-title').textContent = restaurant.name;
    byId('menu-distance').textContent = `a ${meters(state.dropoff ?? state.point, restaurant)} do endereço`;
    byId('menu-cover').className = `cover tone-${tone(restaurant.id)}`;
    byId('menu-cover').innerHTML = foodIcon(restaurant.name);
    menu = { ...restaurant, items: [] };
    show('menu');
    fetchMenu(restaurant);
  }

  function showCart() {
    const current = state.cart?.restaurant;
    byId('cart').replaceChildren(
      ...cart().map(([id, item]) => {
        const line = row(item.name, reais(item.price));
        line.append(stepper(current, { id, name: item.name, price_cents: item.price }, () => showCart()));
        return line;
      }),
    );
    byId('cart-from').textContent = current && count() ? current.name : '';
    byId('order').hidden = locked() || !count();
    byId('cart-empty').hidden = locked() || Boolean(count());
    byId('cart-done').hidden = !locked();
    update();
  }

  // What the map shows while there is no order.
  function pins() {
    if (locked()) return;
    for (const restaurant of restaurants ?? []) map.removePin(`shop-${restaurant.id}`);
    map.removePin('pickup');
    const view = document.querySelector('main').dataset.view;
    const chosen = view === 'menu' ? menu : view === 'cart' ? state.cart?.restaurant : undefined;
    if (view === 'home') {
      for (const restaurant of restaurants ?? []) {
        map.pin(`shop-${restaurant.id}`, restaurant, {
          kind: 'pickup',
          drawing: 'store',
          title: restaurant.name,
          onClick: () => open(restaurant),
        });
      }
    } else if (chosen) {
      map.pin('pickup', chosen, { drawing: 'store', title: 'Restaurante' });
    }
    map.pin('dropoff', state.point, { drawing: 'home', title: 'Seu endereço' });
    map.frame();
  }

  async function submit() {
    const { restaurant } = state.cart;
    const items = cart().map(([id, item]) => ({ menu_item_id: id, quantity: item.quantity }));
    const dropoff = state.point;
    const body = JSON.stringify({
      restaurant_id: restaurant.id,
      items,
      dropoff: { address: address.value.trim(), ...dropoff },
    });
    const summary = { restaurant: restaurant.name, items: cart().map(([, { name, quantity }]) => ({ name, quantity })) };
    // The same order keeps its key, so that a retry cannot make a second one.
    if (state.draft?.body !== body) state.draft = { body, key: newKey() };
    save();
    sending = true;
    update();
    fail('order-error', '');
    try {
      const response = await fetch(`${apis.order}/orders`, {
        method: 'POST',
        headers: {
          Authorization: `Bearer ${state.token}`,
          'Content-Type': 'application/json',
          'Idempotency-Key': state.draft.key,
        },
        body,
        signal: AbortSignal.timeout(TIMEOUT),
      });
      if (response.status === 401) return onExpired();
      const content = await response.json();
      if (response.ok) {
        for (const found of restaurants ?? []) map.removePin(`shop-${found.id}`);
        const pickup = { latitude: restaurant.latitude, longitude: restaurant.longitude };
        return onPlaced({ id: content.id, total: content.total_cents, pickup, dropoff, summary });
      }
      const code = content.error?.code;
      if (code === 'idempotency_key_reused') delete state.draft;
      if (code === 'not_on_the_menu' && (await fetchMenu(restaurant))) showCart();
      fail('order-error', REFUSALS[code] ?? 'Não conseguimos fazer o pedido. Tente de novo.');
    } catch {
      fail('order-error', 'Não conseguimos enviar o pedido. Tente de novo.');
    }
    sending = false;
    update();
  }

  function lock() {
    sending = false;
    byId('choose').hidden = true;
    byId('locked').hidden = false;
    if (menu) showMenu();
    update();
  }

  byId('order').addEventListener('submit', (event) => {
    event.preventDefault();
    if (!sending && !button.disabled) submit();
  });
  address.addEventListener('input', () => {
    state.address = address.value;
    save();
    update();
  });
  byId('menu-back').addEventListener('click', () => show('home'));
  byId('back-icon').innerHTML = icon('back');
  map.onClick((point) => {
    if (locked() || !state.token) return;
    state.point = point;
    save();
    if (restaurants) showRestaurants();
    pins();
  });
  if (locked()) lock();
  update();

  return {
    lock,
    enter(view) {
      if (view === 'home') list();
      if (view === 'cart') showCart();
      if (view !== 'order') {
        pins();
        update();
      }
    },
  };
}
