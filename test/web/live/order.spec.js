// An order made on the page, with every service running. It crosses origins: the
// page is of Realtime, and the APIs are of Order and Restaurant.
import { execFile } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

import { expect, test } from '@playwright/test';

const root = fileURLToPath(new URL('../../..', import.meta.url));

test('chooses items, orders and sees the order move', async ({ page }) => {
  await page.route(
    (url) => url.hostname !== 'localhost',
    (route) => route.abort(),
  );
  // The secret of the tokens is in .env, as scripts/demo.sh reads it.
  const issue = 'set -a; . ./.env; go run ./cmd/token -customer alice';
  const { stdout } = await promisify(execFile)('sh', ['-c', issue], { cwd: root });
  await page.goto(`http://localhost:8082/tracking/#token=${stdout.trim()}`);

  await page.getByLabel('Restaurante').selectOption('burger-house');
  await page.getByRole('spinbutton', { name: /Classic burger/ }).fill('1');
  await page.getByRole('button', { name: 'Fazer pedido' }).click();

  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Pedido entregue', { timeout: 4 * 60_000 });
});
