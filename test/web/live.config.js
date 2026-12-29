// The page against the whole system, started by "make e2e". The tests that fake
// the gateway are in playwright.config.js.
import { defineConfig, devices } from '@playwright/test';

// PLAYWRIGHT_CHROMIUM uses a browser that is already installed.
const executablePath = process.env.PLAYWRIGHT_CHROMIUM;

export default defineConfig({
  testDir: './live',
  forbidOnly: !!process.env.CI,
  timeout: 5 * 60_000,
  // Both tests restart services that they share.
  workers: 1,
  use: {
    ...devices['Pixel 7'],
    launchOptions: executablePath ? { executablePath } : {},
  },
});
