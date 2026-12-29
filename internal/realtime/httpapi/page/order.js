// The screen that makes an order: the menu of a restaurant, a quantity for each
// item and the address on the map. It never sends a price: Order asks the
// restaurant for them.

const TIMEOUT = 10_000;
const RETRY = 3000;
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

// Not randomUUID, which needs HTTPS outside localhost.
const newKey = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');

function element(tag, properties) {
  return Object.assign(document.createElement(tag), properties);
}

// Shows the form, and calls onPlaced once an order was accepted.
export function showOrderForm({ apis, state, save, map, place, onPlaced, onExpired }) {
  const form = byId('order');
  const select = byId('restaurant');
  const list = byId('menu');
  const address = byId('address');
  const button = byId('place');
  let dropoff = HOME;
  let pickup;
  let sending = false;
  let asked = 0; // to drop the answer of a restaurant that is no longer chosen

  const fail = (text) => {
    byId('order-error').textContent = text;
  };
  const chosen = () =>
    [...list.querySelectorAll('input')]
      .filter((input) => !input.disabled && Number(input.value) > 0)
      .map((input) => ({ menu_item_id: input.name, quantity: Math.min(Math.floor(Number(input.value)), 99) }));
  const update = () => {
    button.disabled = sending || !chosen().length || !address.value.trim();
    button.textContent = sending ? 'Enviando…' : 'Fazer pedido';
  };

  async function read(path) {
    const response = await fetch(apis.restaurant + path, { cache: 'no-store', signal: AbortSignal.timeout(TIMEOUT) });
    if (!response.ok) throw new Error(`status ${response.status}`);
    return response.json();
  }

  // Tries until it gets an answer that is still wanted.
  async function load(path, wanted) {
    while (wanted() && form.isConnected) {
      try {
        const content = await read(path);
        return wanted() ? content : undefined;
      } catch {
        fail('Não conseguimos carregar o cardápio. Tentando de novo…');
        await new Promise((resolve) => setTimeout(resolve, RETRY));
      }
    }
  }

  async function showMenu(message = '') {
    const request = ++asked;
    const menu = await load(`/restaurants/${encodeURIComponent(select.value)}/menu`, () => request === asked);
    if (!menu) return;
    const quantities = new Map([...list.querySelectorAll('input')].map((i) => [i.name, i.value]));
    list.replaceChildren(
      ...menu.items.map((item) => {
        const label = element('label', { textContent: item.name });
        const price = element('small', { textContent: item.available ? reais(item.price_cents) : 'Indisponível' });
        const input = element('input', {
          type: 'number',
          name: item.id,
          min: 0,
          max: 99,
          step: 1,
          inputMode: 'numeric',
          value: item.available ? (quantities.get(item.id) ?? 0) : 0,
          disabled: !item.available,
          id: `item-${item.id}`,
        });
        label.htmlFor = input.id;
        label.append(price);
        const row = element('li', {});
        row.append(label, input);
        return row;
      }),
    );
    pickup = { latitude: menu.latitude, longitude: menu.longitude };
    place(pickup, dropoff);
    fail(message);
    update();
  }

  async function submit() {
    const body = JSON.stringify({
      restaurant_id: select.value,
      items: chosen(),
      dropoff: { address: address.value.trim(), ...dropoff },
    });
    // The same order keeps its key, so that a retry cannot make a second one.
    if (state.draft?.body !== body) state.draft = { body, key: newKey() };
    save();
    sending = true;
    update();
    fail('');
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
        map.off('click', point);
        return onPlaced({ id: content.id, total: content.total_cents, pickup, dropoff });
      }
      const code = content.error?.code;
      if (code === 'idempotency_key_reused') delete state.draft;
      const text = REFUSALS[code] ?? 'Não conseguimos fazer o pedido. Tente de novo.';
      if (code === 'not_on_the_menu') await showMenu(text);
      else fail(text);
    } catch {
      fail('Não conseguimos enviar o pedido. Tente de novo.');
    }
    sending = false;
    update();
  }

  function point({ latlng }) {
    dropoff = { latitude: latlng.lat, longitude: latlng.lng };
    place(pickup, dropoff);
  }

  form.addEventListener('submit', (event) => {
    event.preventDefault();
    if (!sending && !button.disabled) submit();
  });
  form.addEventListener('input', update);
  select.addEventListener('change', () => {
    list.replaceChildren();
    update();
    showMenu();
  });
  map.on('click', point);
  form.hidden = false;
  update();

  load('/restaurants', () => true).then((content) => {
    if (!content) return;
    select.replaceChildren(
      ...content.restaurants.map((r) => element('option', { value: r.id, textContent: r.name })),
    );
    if (select.value) showMenu();
    else fail('Nenhum restaurante disponível.');
  });
}
