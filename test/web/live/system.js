// What the tests do to the system, with Docker Compose.
import { execFile } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

export const root = fileURLToPath(new URL('../../..', import.meta.url));

export const run = async (command, args, env = {}) =>
  (await promisify(execFile)(command, args, { cwd: root, env: { ...process.env, ...env } })).stdout.trim();

export const orderPage = 'http://localhost:8082/tracking/';
const compose = (args, env) => run('docker', ['compose', ...args], env);
const up = ['up', '--detach', '--no-build', '--no-deps', '--wait', 'simulator'];

export const slowDrivers = (speedup) => compose(up, { SIM_SPEEDUP: speedup });

export const usualDrivers = () => compose(up);

export const restart = (...services) => compose(['restart', ...services]);
