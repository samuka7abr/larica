// An order made on the page, with every service running. It crosses origins: the
// page is of Realtime, and the APIs are of Order and Restaurant.
import { expect, test } from '@playwright/test';

import { orderPage, run } from './system.js';

test('chooses items, orders and sees the order move', async ({ page }) => {
  await page.route(
    (url) => url.hostname !== 'localhost',
    (route) => route.abort(),
  );
  // The secret of the tokens is in .env, as scripts/demo.sh reads it.
  const issue = 'set -a; . ./.env; go run ./cmd/token -customer alice';
  const token = await run('sh', ['-c', issue]);
  await page.goto(`${orderPage}#token=${token}`);

  await page.getByRole('list', { name: 'Restaurantes' }).getByRole('button', { name: /Burger House/ }).click();
  await page.getByRole('button', { name: 'Adicionar um Classic burger' }).click();
  await page.getByRole('button', { name: /Ver carrinho/ }).click();
  await page.getByRole('button', { name: 'Fazer pedido' }).click();

  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Pedido entregue', { timeout: 4 * 60_000 });
});
