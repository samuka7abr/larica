import { defineConfig, devices } from '@playwright/test';

// PLAYWRIGHT_CHROMIUM uses a browser that is already installed.
const executablePath = process.env.PLAYWRIGHT_CHROMIUM;

export const PAGE = 'http://127.0.0.1:4173';
export const PAGE_WITH_TILES = 'http://127.0.0.1:4174';
export const TILE_ORIGIN = 'https://tiles.example.test';

const server = (url, tiles) => ({
  command: `go run ./pageserver -addr ${new URL(url).host} -tiles '${tiles}'`,
  url: `${url}/tracking/`,
  timeout: 120_000,
});

export default defineConfig({
  testDir: '.',
  // These need the whole system, see live.config.js.
  testIgnore: 'live/**',
  forbidOnly: !!process.env.CI,
  use: {
    ...devices['Pixel 7'],
    launchOptions: executablePath ? { executablePath } : {},
  },
  webServer: [server(PAGE, ''), server(PAGE_WITH_TILES, `${TILE_ORIGIN}/{z}/{x}/{y}.png`)],
});
