// Creates orders at a fixed rate and follows each one to its final state. A
// violated limit makes k6 exit with an error.
import { sleep } from 'k6';
import crypto from 'k6/crypto';
import encoding from 'k6/encoding';
import http from 'k6/http';
import { Counter } from 'k6/metrics';

const baseURL = __ENV.BASE_URL || 'http://order:8080';
const rate = Number(__ENV.RATE || 10); // orders per second
const duration = __ENV.DURATION || '3m';
const finalTimeout = Number(__ENV.FINAL_TIMEOUT || 240); // seconds
// When set, each customer watches the order over the stream of the gateway,
// as the tracking page does, instead of only polling.
const trackingURL = __ENV.TRACKING_URL;

const delivered = new Counter('orders_delivered');
const cancelled = new Counter('orders_cancelled');
const unfinished = new Counter('orders_unfinished');

const thresholds = {
  http_req_failed: ['rate<0.01'],
  orders_unfinished: ['count==0'],
};
// The smoke runs on a shared machine, where latency says nothing.
if (__ENV.CHECK_LATENCY !== 'false') {
  thresholds['http_req_duration{name:create}'] = ['p(95)<300'];
}

export const options = {
  scenarios: {
    orders: {
      executor: 'constant-arrival-rate',
      rate: rate,
      timeUnit: '1s',
      duration: duration,
      // Each order holds a VU until it ends, some 30 s, and allocating one
      // during the test is slow enough to drop orders.
      preAllocatedVUs: rate * Math.min(40, finalTimeout),
      maxVUs: rate * finalTimeout,
      // An interrupted iteration would not count its order as unfinished.
      gracefulStop: `${finalTimeout + 30}s`,
    },
  },
  thresholds: thresholds,
};

const order = JSON.stringify({
  restaurant_id: 'burger-house',
  items: [{ menu_item_id: 'classic-burger', quantity: 1 }],
  dropoff: { address: 'Rua Augusta, 100', latitude: -23.55, longitude: -46.66 },
});

// The same claims as "make token". Each virtual user is a customer of its own,
// as real load comes from many, and none reaches the limit of the API.
function token() {
  const now = Math.floor(Date.now() / 1000);
  const encode = (value) => encoding.b64encode(JSON.stringify(value), 'rawurl');
  const claims = { iss: 'larica-dev', aud: ['larica'], sub: `load-${__VU}`, iat: now, exp: now + 3600 };
  const unsigned = `${encode({ alg: 'HS256', typ: 'JWT' })}.${encode(claims)}`;
  return `${unsigned}.${crypto.hmac('sha256', __ENV.JWT_SECRET, unsigned, 'base64rawurl')}`;
}

// Holds the stream of the order until the server closes it, which it does when
// the order ends. The body is discarded: the final state is read afterwards.
// A 404 is expected while the gateway has not heard of the order yet.
function watch(id, authorization, deadline) {
  const request = params('track', 200, { Authorization: authorization });
  request.responseCallback = http.expectedStatuses(200, 404);
  request.responseType = 'none';
  request.timeout = `${Math.max(1000, deadline - Date.now())}ms`;
  http.get(`${trackingURL}/tracking/orders/${id}`, request);
}

// A failed request has no body to parse, and must not stop the iteration.
function field(response, name) {
  try {
    return response.json(name);
  } catch (_) {
    return undefined;
  }
}

function params(name, status, headers) {
  return {
    headers: headers,
    tags: { name: name },
    responseCallback: http.expectedStatuses(status),
    timeout: '10s',
  };
}

export default function () {
  const authorization = `Bearer ${token()}`;
  const key = encoding.b64encode(crypto.randomBytes(16), 'rawurl');
  const created = http.post(
    `${baseURL}/orders`,
    order,
    params('create', 202, { Authorization: authorization, 'Idempotency-Key': key }),
  );
  const id = field(created, 'id');
  if (created.status !== 202 || !id) {
    return; // counted by http_req_failed
  }

  const deadline = Date.now() + finalTimeout * 1000;
  let status;
  while (Date.now() < deadline) {
    sleep(1);
    if (trackingURL) {
      watch(id, authorization, deadline);
    }
    const read = http.get(`${baseURL}/orders/${id}`, params('read', 200, { Authorization: authorization }));
    status = field(read, 'status');
    if (status === 'delivered') {
      delivered.add(1);
      return;
    }
    if (status === 'cancelled') {
      cancelled.add(1);
      return;
    }
  }
  unfinished.add(1);
  console.warn(`order ${id} has no final state after ${finalTimeout}s, last seen: ${status}`);
}
