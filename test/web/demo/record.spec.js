// Makes an order on the page, with every service running, and turns what the
// customer sees into docs/images/demo.gif. It needs ffmpeg. It is not a test.
import { execFileSync } from 'node:child_process';
import { mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { expect, test } from '@playwright/test';

import { orderPage, root, run } from '../live/system.js';

// Seconds in the GIF: each screen before the trip, the trip, played faster than
// it happens, and the last screen.
const SCREEN = 1.2;
const TRIP = 9;
const END = 1.8;
const FRAMES_PER_SECOND = 10;

const OUTPUT = join(root, 'docs/images/demo.gif');

test('an order from the menu to the door', async ({ page }) => {
  const dir = mkdtempSync(join(tmpdir(), 'demo-'));
  let shots = 0;
  const shoot = async () => {
    const file = join(dir, `${shots++}.png`);
    await page.screenshot({ path: file });
    return file;
  };
  const frames = []; // [file, seconds in the GIF]
  const still = async (seconds) => {
    await page.waitForTimeout(2000); // the tiles of the map, and the camera
    frames.push([await shoot(), seconds]);
  };
  const title = page.getByRole('heading', { level: 1 });

  // The secret of the tokens is in .env, as scripts/demo.sh reads it.
  const token = await run('sh', ['-c', 'set -a; . ./.env; go run ./cmd/token -customer alice']);
  await page.goto(`${orderPage}#token=${token}`);
  const restaurant = page.getByRole('list', { name: 'Restaurantes' }).getByRole('button', { name: /Burger House/ });
  await expect(restaurant).toBeVisible();
  await still(SCREEN);
  await restaurant.click();
  await page.getByRole('button', { name: 'Adicionar um Classic burger' }).click();
  await still(SCREEN);
  await page.getByRole('button', { name: /Ver carrinho/ }).click();
  await still(SCREEN);
  await page.getByRole('button', { name: 'Fazer pedido' }).click();
  await still(SCREEN);

  await expect(page.getByTitle('Entregador')).toBeVisible({ timeout: 2 * 60_000 });
  const trip = [];
  const deadline = Date.now() + 2 * 60_000;
  do {
    trip.push({ at: Date.now(), file: await shoot() });
    expect(Date.now()).toBeLessThan(deadline);
  } while ((await title.textContent()) !== 'Pedido entregue');
  // The same number of frames whatever the time that the trip took.
  const start = trip[0].at;
  const length = trip.at(-1).at - start;
  const count = TRIP * FRAMES_PER_SECOND;
  for (let i = 0; i < count; i++) {
    const at = start + (length * i) / count;
    frames.push([trip.findLast((shot) => shot.at <= at).file, 1 / FRAMES_PER_SECOND]);
  }
  await still(END);

  // Frames that repeat become one, shown for longer.
  const list = [];
  for (const [file, seconds] of frames) {
    if (list.at(-1)?.file === file) list.at(-1).seconds += seconds;
    else list.push({ file, seconds });
  }
  const concat = join(dir, 'frames.txt');
  writeFileSync(concat, list.map(({ file, seconds }) => `file '${file}'\nduration ${seconds.toFixed(3)}\n`).join(''));
  execFileSync('ffmpeg', [
    '-y', '-loglevel', 'error', '-f', 'concat', '-safe', '0', '-i', concat,
    '-filter_complex',
    'scale=360:-1:flags=lanczos,split[a][b];[a]palettegen=stats_mode=diff[p];[b][p]paletteuse=dither=bayer:bayer_scale=5:diff_mode=rectangle',
    '-fps_mode', 'vfr', '-final_delay', String(END * 100), OUTPUT,
  ]);
});
