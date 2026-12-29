// Makes one order, with order.js, and follows it: reads the server-sent events with fetch, which can send the
// token in a header, and keeps what it knows in sessionStorage.

import { reais, showOrderForm } from './order.js';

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
const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');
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

// Map

const map = L.map('map', { zoomSnap: 0.5, zoomControl: false }).setView([-23.55, -46.63], 13);
// Below, because the arrival notice covers the top.
L.control.zoom({ position: 'bottomright', zoomInTitle: 'Aproximar', zoomOutTitle: 'Afastar' }).addTo(map);
map.attributionControl.setPrefix(false);
map.attributionControl.addAttribution(
  '<a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noopener">© OpenStreetMap</a>',
);
const tileURL = meta('map-tile-url');
if (tileURL) {
  // The policy of the OpenStreetMap servers requires a Referer. Only the origin
  // of this page is sent to them.
  L.tileLayer(tileURL, { maxZoom: 19, referrerPolicy: 'origin' }).addTo(map);
}

const svg = (path) => `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="${path}"/></svg>`;
const ICONS = {
  pickup: { title: 'Restaurante', html: svg('M7 2v8m-3-8v5a3 3 0 0 0 6 0V2M7 10v12M17 22V2c-3 2-4 5-4 9h4') },
  dropoff: { title: 'Seu endereço', html: svg('M3 11l9-8 9 8M5 10v11h14V10M10 21v-6h4v6') },
  driver: { title: 'Entregador', html: svg('M9 17a3 3 0 1 1-6 0 3 3 0 0 1 6 0M21 17a3 3 0 1 1-6 0 3 3 0 0 1 6 0M9 17h5c0-3 2-5 4-4L15 5h-3M4 13c1-3 6-3 7 0') },
};
const markers = {};

function marker(kind, point) {
  markers[kind] = L.marker([point.latitude, point.longitude], {
    icon: L.divIcon({ className: `pin pin-${kind}`, html: ICONS[kind].html, iconSize: [40, 40] }),
    title: ICONS[kind].title,
    interactive: false,
    keyboard: false,
    zIndexOffset: kind === 'driver' ? 1000 : 0,
  }).addTo(map);
}

function removeMarker(kind) {
  markers[kind]?.remove();
  delete markers[kind];
}

let framed = '';
// Moves the camera only when something new appears or leaves the view.
function frameMarkers() {
  const kinds = Object.keys(markers).sort().join();
  const points = Object.values(markers).map((m) => m.getLatLng());
  if (!points.length) return;
  map.invalidateSize({ animate: false }); // the text below may have changed its height
  if (kinds === framed && points.every((p) => map.getBounds().contains(p))) return;
  framed = kinds;
  map.fitBounds(L.latLngBounds(points), { padding: [56, 56], maxZoom: 16, animate: false });
}

let animation = 0;
let lastRecorded = 0;
// Positions arrive every few seconds, and the driver glides between them.
function moveDriver(position) {
  const recorded = Date.parse(position.recorded_at);
  const duration = Math.min(Math.max(recorded - lastRecorded, 500), 4000);
  lastRecorded = recorded;
  if (!markers.driver) {
    marker('driver', position);
    frameMarkers();
    return;
  }
  cancelAnimationFrame(animation);
  const from = markers.driver.getLatLng();
  const to = L.latLng(position.latitude, position.longitude);
  const start = performance.now();
  const step = (now) => {
    const done = reducedMotion.matches ? 1 : Math.min(Math.max((now - start) / duration, 0), 1);
    markers.driver.setLatLng([from.lat + (to.lat - from.lat) * done, from.lng + (to.lng - from.lng) * done]);
    if (done < 1) animation = requestAnimationFrame(step);
    else frameMarkers();
  };
  step(start);
}

// Screen

function write(title, detail) {
  // Writing the same text again would make a screen reader repeat it.
  if (byId('title').textContent !== title) byId('title').textContent = title;
  if (byId('detail').textContent !== detail) byId('detail').textContent = detail;
}

function connection(text) {
  if (byId('connection').textContent !== text) byId('connection').textContent = text;
}

function render() {
  const known = STATUSES[state.status];
  if (known) {
    const reason = CANCEL_REASONS[state.cancelReason];
    write(known.title, [reason, known.detail].filter(Boolean).join(' '));
  }
  byId('total').textContent = state.total ? `Total: ${reais(state.total)}` : '';
  const step = known?.step;
  byId('steps').hidden = step === undefined;
  [...byId('steps').children].forEach((item, i) => {
    item.classList.toggle('done', i < step || state.status === 'delivered');
    if (i === step) item.setAttribute('aria-current', 'step');
    else item.removeAttribute('aria-current');
  });

  for (const kind of ['pickup', 'dropoff']) {
    if (state[kind] && !markers[kind]) marker(kind, state[kind]);
  }
  if (state.status !== 'picked_up') {
    cancelAnimationFrame(animation);
    removeMarker('driver');
    byId('notice').replaceChildren();
  } else if (state.position && !markers.driver) {
    moveDriver(state.position);
  }
  frameMarkers();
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
    if (state.status === 'picked_up') moveDriver(content);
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
  closeForm();
  write('Seu link expirou', 'Abra de novo o link de acompanhamento que você recebeu.');
}

async function follow() {
  let failures = 0;
  while (!isFinal(state.status)) {
    const abort = new AbortController();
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
    connection('Reconectando…');
    // An order made here a moment ago may not have reached the gateway yet.
    if (notFound && (!state.total || failures > 3)) write('Não encontramos este pedido', 'Vamos tentar de novo em instantes.');
    // Exponential, with jitter so that the clients do not come back together.
    const delay = Math.min(BACKOFF_FIRST * 2 ** failures++, BACKOFF_LAST);
    await new Promise((resolve) => setTimeout(resolve, delay * (0.5 + Math.random() / 2)));
  }
  connection('');
}

// Order

function closeForm() {
  byId('order')?.remove();
  document.querySelector('main').classList.remove('ordering');
}

function placed({ id, total, pickup, dropoff }) {
  Object.assign(state, { order: id, total, pickup, dropoff });
  delete state.draft;
  save();
  closeForm();
  write('Procurando o seu pedido…', '');
  render();
  connection('Conectando…');
  follow();
}

// Moves the two pins of the order being made.
function placePins(pickup, dropoff) {
  removeMarker('pickup');
  removeMarker('dropoff');
  if (pickup) marker('pickup', pickup);
  marker('dropoff', dropoff);
  frameMarkers();
}

function order() {
  write('Faça o seu pedido', '');
  document.querySelector('main').classList.add('ordering');
  showOrderForm({ apis, state, save, map, place: placePins, onPlaced: placed, onExpired: expire });
}

render();
if (isFinal(state.status)) {
  // Nothing else will happen.
} else if (state.expired) {
  expire();
} else if (!state.token || (!state.order && !canOrder)) {
  write('Abra o link do seu pedido', 'Use o link de acompanhamento que você recebeu.');
} else if (canOrder && !state.order) {
  order();
} else {
  if (!state.status) write('Procurando o seu pedido…', '');
  connection('Conectando…');
  follow();
}
