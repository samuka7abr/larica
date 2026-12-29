// A gateway for the tests: it takes the page from the Go server, with its
// headers, and lets each test write the events of the streams.
import http from 'node:http';

import { test as base, expect } from '@playwright/test';

import { PAGE } from './playwright.config.js';

export const ORDER = '6f1c1f4e-8a0b-4a53-9a51-0c6b1f0d2a11';
export const TOKEN = 'header.fake-token-of-the-tests.signature';

export const PICKUP = { latitude: -23.561, longitude: -46.656 };
export const DROPOFF = { latitude: -23.548, longitude: -46.638 };

export class Gateway {
  requests = []; // every request, to know what was in URLs and headers
  streams = []; // the requests for events, in the order of arrival
  answer = 200; // of the next requests for events
  page = PAGE;
  #server = http.createServer((request, response) => this.#serve(request, response));
  #taken = 0;

  async start() {
    await new Promise((resolve) => this.#server.listen(0, '127.0.0.1', resolve));
    this.url = `http://127.0.0.1:${this.#server.address().port}`;
  }

  async stop() {
    this.#server.closeAllConnections();
    await new Promise((resolve) => this.#server.close(resolve));
  }

  link(order = ORDER, token = TOKEN) {
    return `${this.url}/tracking/#order=${order}&token=${token}`;
  }

  async #serve(request, response) {
    this.requests.push({ url: request.url, headers: request.headers });
    if (!request.url.startsWith('/tracking/orders/')) {
      const page = await fetch(this.page + request.url);
      response.writeHead(page.status, Object.fromEntries(page.headers));
      response.end(Buffer.from(await page.arrayBuffer()));
      return;
    }
    const stream = new Stream(request, response);
    this.streams.push(stream);
    if (this.answer !== 200) {
      response.writeHead(this.answer).end();
      return;
    }
    response.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' });
    response.flushHeaders();
  }

  // Waits for the next request for events.
  async connection() {
    await expect.poll(() => this.streams.length, { timeout: 10_000 }).toBeGreaterThan(this.#taken);
    return this.streams[this.#taken++];
  }
}

class Stream {
  constructor(request, response) {
    this.url = request.url;
    this.headers = request.headers;
    this.response = response;
  }

  write(text) {
    this.response.write(text);
  }

  status(status, more = {}) {
    const data = { status, updated_at: '2026-12-28T20:00:00Z', ...more };
    this.write(`event: status\nid: ${status}\ndata: ${JSON.stringify(data)}\n\n`);
  }

  onTheWay() {
    this.status('picked_up', { pickup: PICKUP, dropoff: DROPOFF });
  }

  nearby() {
    this.write('event: nearby\nid: picked_up+nearby\ndata: {}\n\n');
  }

  location(point, second = 0) {
    const recorded_at = new Date(Date.UTC(2026, 11, 28, 20, 0, second)).toISOString();
    this.write(`event: location\ndata: ${JSON.stringify({ ...point, recorded_at })}\n\n`);
  }

  end() {
    this.response.end();
  }
}

// Every test fails on a request to another host, on a violation of the
// Content-Security-Policy, and if the token shows up in the console.
export const test = base.extend({
  gateway: async ({}, use) => {
    const gateway = new Gateway();
    await gateway.start();
    await use(gateway);
    for (const request of gateway.requests) {
      expect(request.url).not.toContain(TOKEN);
      expect(request.headers.referer ?? '').not.toContain(TOKEN);
    }
    await gateway.stop();
  },
  external: async ({ context }, use) => {
    const external = [];
    await context.route(
      (url) => url.hostname !== '127.0.0.1' && url.protocol !== 'data:',
      (route) => {
        external.push({ url: route.request().url(), headers: route.request().headers() });
        return route.abort();
      },
    );
    await use(external);
  },
  console: [
    async ({ page, context }, use) => {
      const messages = [];
      const violations = [];
      context.on('console', (message) => messages.push(message.text()));
      page.on('pageerror', (error) => violations.push(error.message));
      await context.exposeFunction('violation', (text) => violations.push(text));
      await context.addInitScript(() => {
        document.addEventListener('securitypolicyviolation', (e) => window.violation(`${e.violatedDirective} ${e.blockedURI}`));
      });
      await use(messages);
      expect(messages.join('\n')).not.toContain(TOKEN);
      expect(violations).toEqual([]);
    },
    { auto: true },
  ],
  blockOthers: [async ({ external }, use) => use(external), { auto: true }],
});

export { expect };
