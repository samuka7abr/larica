// Takes pictures of the page. It is not a test. The background of the map comes
// from OpenStreetMap, under its usage policy, and TILES= leaves it out, as in CI.
//   npx playwright test --config screenshots.config.js
import { defineConfig, devices } from '@playwright/test';

import { API_ORIGIN } from './playwright.config.js';

const executablePath = process.env.PLAYWRIGHT_CHROMIUM;

export const TILES = process.env.TILES ?? 'https://tile.openstreetmap.org/{z}/{x}/{y}.png';
export const OUTPUT = process.env.SCREENSHOTS ?? '../../docs/images';
export const PAGE_FOR_PICTURES = 'http://127.0.0.1:4176';

export default defineConfig({
  testDir: './screenshots',
  use: {
    ...devices['Pixel 7'],
    launchOptions: executablePath ? { executablePath } : {},
  },
  webServer: {
    command: `go run ./pageserver -addr 127.0.0.1:4176 -tiles '${TILES}' -api '${API_ORIGIN}'`,
    url: `${PAGE_FOR_PICTURES}/tracking/`,
    timeout: 120_000,
  },
});
