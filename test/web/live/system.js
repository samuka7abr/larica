// What the tests do to the system: Docker Compose or, with E2E_CLUSTER set, the
// cluster of "make kind-scenarios".
import { execFile } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

export const root = fileURLToPath(new URL('../../..', import.meta.url));

export const run = async (command, args, env = {}) =>
  (await promisify(execFile)(command, args, { cwd: root, env: { ...process.env, ...env } })).stdout.trim();

const cluster = process.env.E2E_CLUSTER;
// Where the page is opened to make an order. In the cluster the gateway serves
// it and the APIs on one origin.
export const orderPage = `http://localhost:${cluster ? 8080 : 8082}/tracking/`;
const compose = (args, env) => run('docker', ['compose', ...args], env);
const kubectl = (args) =>
  run('docker', [
    'exec', `${cluster}-control-plane`, 'kubectl', '--kubeconfig', '/etc/kubernetes/admin.conf',
    '--namespace', 'larica', ...args,
  ]);
const ready = async (services) => {
  for (const service of services) await kubectl(['rollout', 'status', `deployment/${service}`, '--timeout', '3m']);
};
const up = ['up', '--detach', '--no-build', '--no-deps', '--wait', 'simulator'];

export async function slowDrivers(speedup) {
  if (!cluster) return compose(up, { SIM_SPEEDUP: speedup });
  await kubectl(['set', 'env', 'deployment/simulator', `SIM_SPEEDUP=${speedup}`]);
  await ready(['simulator']);
}

export async function usualDrivers() {
  if (!cluster) return compose(up);
  await kubectl(['rollout', 'undo', 'deployment/simulator']);
  await ready(['simulator']);
}

export async function restart(...services) {
  if (!cluster) return compose(['restart', ...services]);
  await kubectl(['rollout', 'restart', ...services.map((service) => `deployment/${service}`)]);
  await ready(services);
}
