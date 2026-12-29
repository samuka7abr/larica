// Moves between the screens and follows one order: reads the server-sent events
// with fetch, which can send the token in a header, and keeps what it knows in
// sessionStorage.

import { icon } from './icons.js';
import { createMap } from './map.js';
import { createShop, meters, reais } from './order.js';

const STORE = 'larica.tracking';
const SILENCE_LIMIT = 40_000; // the server writes at least every 15 s
const BACKOFF_FIRST = 1000;
const BACKOFF_LAST = 30_000;

const STATUSES = {
  pending_payment: { step: 0, title: 'Aguardando o pagamento', detail: 'Estamos confirmando o seu pagamento.' },
  awaiting_restaurant: { step: 0, title: 'Aguardando o restaurante', detail: 'O restaurante ainda vai aceitar o seu pedido.' },
  preparing: { step: 1, title: 'Preparando o seu pedido', detail: 'O restaurante já está cozinhando.' },
  driver_assigned: { step: 2, title: 'Entregador a caminho do restaurante', detail: 'Ele vai retirar o seu pedido.' },
  picked_up: { step: 3, title: 'Seu pedido saiu para entrega', detail: 'Acompanhe o entregador no mapa.' },
  delivered: { step: 4, title: 'Pedido entregue', detail: 'Bom apetite!' },
  refunding: { title: 'Cancelando o pedido', detail: 'Estamos devolvendo o seu dinheiro.' },
  cancelled: { title: 'Pedido cancelado', detail: '' },
};

const CANCEL_REASONS = {
  payment_declined: 'O pagamento foi recusado.',
  payment_timeout: 'O pagamento não foi confirmado a tempo.',
  customer_request: 'Você pediu o cancelamento.',
  restaurant_rejected: 'O restaurante não pôde aceitar o pedido.',
  restaurant_timeout: 'O restaurante não respondeu a tempo.',
  no_driver_available: 'Não encontramos um entregador.',
};

const byId = (id) => document.getElementById(id);
const isFinal = (status) => status === 'delivered' || status === 'cancelled';
const meta = (name) => document.querySelector(`meta[name="${name}"]`).content;
const apis = { order: meta('order-api-url'), restaurant: meta('restaurant-api-url') };
const canOrder = Boolean(apis.order && apis.restaurant);

// The link is /tracking/#order=<id>&token=<jwt> to follow an order, and
// /tracking/#token=<jwt> to make one. What follows the # never reaches the
// server, and leaves the address bar before anything else happens.
function takeLink() {
  const link = new URLSearchParams(location.hash.slice(1));
  if (location.hash) history.replaceState(null, '', location.pathname);
  let saved = JSON.parse(sessionStorage.getItem(STORE) ?? 'null') ?? {};
  const order = link.get('order');
  const token = link.get('token');
  if (order && token) {
    if (saved.order !== order) saved = { order };
    saved.token = token;
    delete saved.expired;
  } else if (token && canOrder) {
    if (saved.order || saved.token !== token) saved = { token };
    delete saved.expired;
  }
  sessionStorage.setItem(STORE, JSON.stringify(saved));
  return saved;
}

const state = takeLink();
const save = () => sessionStorage.setItem(STORE, JSON.stringify(state));
// A new link opened in the same tab only changes the fragment.
addEventListener('hashchange', () => location.reload());

const main = document.querySelector('main');
const map = createMap(byId('map'), meta('map-tile-url'), (following) => {
  byId('recenter').hidden = following;
});

// Screens

function show(view) {
  if (main.dataset.view === view) return;
  main.dataset.view = view;
  for (const section of document.querySelectorAll('.view')) section.hidden = section.id !== `view-${view}`;
  for (const tab of document.querySelectorAll('.tabs button')) {
    const current = tab.dataset.tab === view || (tab.dataset.tab === 'home' && view === 'menu');
    if (current) tab.setAttribute('aria-current', 'page');
    else tab.removeAttribute('aria-current');
  }
  byId(`view-${view}`).scrollTop = 0;
  shop?.enter(view);
  map.frame(true);
}

for (const element of document.querySelectorAll('[data-icon]')) {
  element.insertAdjacentHTML('afterbegin', icon(element.dataset.icon));
}
for (const element of document.querySelectorAll('[data-tab]')) {
  element.addEventListener('click', () => show(element.dataset.tab));
}
byId('recenter').addEventListener('click', () => map.frame(true));

function write(title, detail) {
  // Writing the same text again would make a screen reader repeat it.
  if (byId('title').textContent !== title) byId('title').textContent = title;
  if (byId('detail').textContent !== detail) byId('detail').textContent = detail;
}

function connection(text) {
  if (byId('connection').textContent !== text) byId('connection').textContent = text;
  main.classList.toggle('stale', Boolean(text));
}

function distance() {
  if (state.status !== 'picked_up' || !state.position || !state.dropoff) return '';
  return `A ${meters(state.position, state.dropoff)} de você, em linha reta`;
}

function summary() {
  const made = state.summary;
  byId('summary').hidden = !made;
  if (!made) return;
  byId('summary-from').textContent = made.restaurant;
  byId('summary-items').replaceChildren(
    ...made.items.map((item) => {
      const row = document.createElement('li');
      row.textContent = `${item.quantity} × ${item.name}`;
      return row;
    }),
  );
}

function render() {
  const known = STATUSES[state.status];
  if (known) {
    const reason = CANCEL_REASONS[state.cancelReason];
    write(known.title, [reason, known.detail].filter(Boolean).join(' '));
  }
  main.dataset.status = state.status ?? '';
  byId('total').textContent = state.total ? `Total: ${reais(state.total)}` : '';
  byId('distance').textContent = distance();
  summary();
  const step = known?.step;
  byId('steps').hidden = step === undefined;
  [...byId('steps').children].forEach((item, i) => {
    item.classList.toggle('done', i < step || state.status === 'delivered');
    if (i === step) item.setAttribute('aria-current', 'step');
    else item.removeAttribute('aria-current');
  });

  if (state.pickup && !map.has('pickup')) map.pin('pickup', state.pickup, { drawing: 'store', title: 'Restaurante' });
  if (state.dropoff && !map.has('dropoff')) map.pin('dropoff', state.dropoff, { drawing: 'home', title: 'Seu endereço' });
  if (state.status !== 'picked_up') {
    map.stopDriving();
    byId('notice').replaceChildren();
  } else if (state.position && !map.has('driver')) {
    map.drive(state.position);
  }
  map.frame();
}

// Shown once for an order: not again after a reconnection or a reload.
function announceArrival() {
  if (state.notified || state.status !== 'picked_up') return;
  state.notified = true;
  const title = document.createElement('strong');
  title.textContent = 'Seu entregador está chegando!';
  const text = document.createElement('span');
  text.textContent = 'Já pode ir até a porta.';
  const close = document.createElement('button');
  close.type = 'button';
  close.textContent = 'Ok';
  close.addEventListener('click', () => byId('notice').replaceChildren());
  byId('notice').replaceChildren(title, text, close);
  navigator.vibrate?.(200);
}

// Stream

function handle({ event, id, data }) {
  const content = JSON.parse(data);
  if (event === 'status') {
    state.status = content.status;
    state.cancelReason = content.cancel_reason;
    state.pickup = content.pickup ?? state.pickup;
    state.dropoff = content.dropoff ?? state.dropoff;
    if (state.status !== 'picked_up') delete state.position;
    if (isFinal(state.status)) delete state.token;
    render();
  } else if (event === 'nearby') {
    announceArrival();
  } else if (event === 'location' && !isFinal(state.status)) {
    state.position = content;
    if (state.status === 'picked_up') {
      byId('distance').textContent = distance(); // before the camera looks at its space
      map.drive(content);
    }
  }
  if (id) state.lastId = id;
  save();
}

// Reads the events of a body in the format of server-sent events.
async function* events(body, alive) {
  const reader = body.pipeThrough(new TextDecoderStream()).getReader();
  let buffer = '';
  let event = { data: [] };
  for (;;) {
    const { value, done } = await reader.read();
    if (done) return;
    alive();
    const lines = (buffer + value).split('\n');
    buffer = lines.pop();
    for (const line of lines.map((l) => l.replace(/\r$/, ''))) {
      if (line === '') {
        if (event.data.length) yield { ...event, data: event.data.join('\n') };
        event = { data: [] };
        continue;
      }
      const colon = line.indexOf(':');
      if (colon === 0) continue; // a comment
      const field = colon < 0 ? line : line.slice(0, colon);
      const text = colon < 0 ? '' : line.slice(colon + 1).replace(/^ /, '');
      if (field === 'data') event.data.push(text);
      else if (field === 'event' || field === 'id') event[field] = text;
    }
  }
}

function expire() {
  state.expired = true;
  delete state.token;
  save();
  connection('');
  byId('notice').replaceChildren();
  main.dataset.nav = 'off';
  show('order');
  write('Seu link expirou', 'Abra de novo o link de acompanhamento que você recebeu.');
}

// Ends the wait between two attempts, and the connection in use.
let wake = () => {};
let drop = () => {};
const pause = (delay) =>
  new Promise((resolve) => {
    const timer = setTimeout(resolve, delay);
    wake = () => {
      clearTimeout(timer);
      resolve();
    };
  });
// The browser knows before the silence limit that the network left or is back.
addEventListener('offline', () => drop());
addEventListener('online', () => wake());
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible') wake();
});

async function follow() {
  let failures = 0;
  while (!isFinal(state.status)) {
    const abort = new AbortController();
    drop = () => abort.abort();
    let silence;
    const alive = () => {
      clearTimeout(silence);
      silence = setTimeout(() => abort.abort(), SILENCE_LIMIT);
    };
    let notFound = false;
    try {
      alive();
      const headers = { Authorization: `Bearer ${state.token}` };
      if (state.lastId) headers['Last-Event-ID'] = state.lastId;
      const response = await fetch(`orders/${encodeURIComponent(state.order)}`, {
        headers,
        cache: 'no-store',
        signal: abort.signal,
      });
      if (response.status === 401) return expire();
      notFound = response.status === 404;
      if (!response.ok) throw new Error(`status ${response.status}`);
      connection('');
      render(); // takes back the text of a failure
      for await (const event of events(response.body, alive)) {
        failures = 0;
        handle(event);
        if (isFinal(state.status)) break;
      }
    } catch {
      // Tried again below. Nothing is logged: an error may quote the request.
    } finally {
      clearTimeout(silence);
      abort.abort();
    }
    if (isFinal(state.status)) break;
    connection(navigator.onLine ? 'Reconectando…' : 'Sem internet');
    // An order made here a moment ago may not have reached the gateway yet.
    if (notFound && (!state.total || failures > 3)) write('Não encontramos este pedido', 'Vamos tentar de novo em instantes.');
    // Exponential, with jitter so that the clients do not come back together.
    const delay = Math.min(BACKOFF_FIRST * 2 ** failures++, BACKOFF_LAST);
    await pause(delay * (0.5 + Math.random() / 2));
  }
  connection('');
}

// Order

function placed({ id, total, pickup, dropoff, summary: made }) {
  Object.assign(state, { order: id, total, pickup, dropoff, summary: made });
  delete state.draft;
  delete state.cart;
  save();
  map.removePin('pickup');
  map.removePin('dropoff');
  shop.lock();
  write('Procurando o seu pedido…', '');
  show('order');
  render();
  connection('Conectando…');
  follow();
}

const shop = canOrder ? createShop({ apis, state, save, map, show, onPlaced: placed, onExpired: expire }) : null;
main.dataset.nav = shop && !state.expired && (state.order || state.token) ? 'on' : 'off';

if (shop && state.token && !state.order && !state.expired) {
  write('Nenhum pedido ainda', 'Quando você fizer um pedido, ele aparece aqui.');
  byId('choose').hidden = false;
  show('home');
} else {
  show('order');
  render();
  if (isFinal(state.status)) {
    // Nothing else will happen.
  } else if (state.expired) {
    expire();
  } else if (!state.token || !state.order) {
    write('Abra o link do seu pedido', 'Use o link de acompanhamento que você recebeu.');
  } else {
    if (!state.status) write('Procurando o seu pedido…', '');
    connection('Conectando…');
    follow();
  }
}
