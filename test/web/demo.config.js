// Records the GIF of the README, from the running system. See "make gif".
import { defineConfig, devices } from '@playwright/test';

const executablePath = process.env.PLAYWRIGHT_CHROMIUM;

export default defineConfig({
  testDir: './demo',
  timeout: 5 * 60_000,
  use: {
    ...devices['Pixel 7'],
    deviceScaleFactor: 2,
    launchOptions: executablePath ? { executablePath } : {},
  },
});
