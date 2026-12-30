# Postmortem: orders delivered without the arrival notice on kind

Blameless. This was a throwaway kind test cluster: no real customer was affected.

> The kind cluster, the `make kind*` commands and the `deploy/` files mentioned here left this repository with the infrastructure. The text stays as the record of the failure.

| | |
| --- | --- |
| Date | 2026-12-29 (times in UTC) |
| Where | kind with 1 control plane and 2 workers, 2 replicas of each service and 1 `simulator` |
| How it showed up | kind chaos (`make kind-chaos`), when killing the pod that publishes the `restaurant` outbox |
| Records | [`test/chaos/results/2026-12-29-kind/`](../test/chaos/results/2026-12-29-kind/) |

Strimzi's Kafka could not be downloaded on this machine, so an `apache/kafka:4.1.0` broker stood in for it in the two runs behind the numbers below. After the fix, the same tests passed in CI with Strimzi ([run](https://github.com/samuka7abr/larica/actions/runs/52465419293), excerpt in `run-3-ci.log`).

## Summary

All 17 orders of the case reached `delivered`, with no order lost and no failed request, but **none got `delivery.driver_nearby`**, the notice that the driver is arriving. The injected failure did not cause it: the other pod took over the outbox in 200 ms. The cause was the `kind` configuration, which was wrong before any failure.

## Timeline

| Time | What happened |
| --- | --- |
| 06:09:59 | The test starts creating 2 orders per second |
| ~06:10:03 | The pod that publishes the `restaurant` outbox is deleted; another takes the lock in 200 ms |
| 06:10:24 | The last of the 17 orders reaches `delivered` (17.2 s on average) |
| ~06:15 | After waiting 5 minutes, the checker reports 17 violations: `delivered without delivery.driver_nearby` |
| ~06:16 | Comparing with Compose shows the difference: there `delivery` accepts up to 1,800 km/h, on `kind` the default of 150 applied |
| ~06:17 | `MAX_DRIVER_SPEED_KMH: 1800` in `deploy/environments/kind/delivery.yaml` |
| later | The next run passes completely |

## Impact

In the `delivery` database, over both runs:

| Completed deliveries | Total | With arrival notice |
| --- | --- | --- |
| Before the fix | 401 | 38 (9%) |
| After the fix | 488 | 488 (100%) |

## Cause

The simulator moves 40 times faster than a motorbike (`SIM_SPEEDUP=40`) so that orders finish soon. The `delivery` position filter rejects a ping that would need a speed above `MAX_DRIVER_SPEED_KMH`, and only trusts again after 20 s. Compose already raised the limit to 1,800; the `kind` values did not. With positions rejected, the driver was rarely seen under 200 m from the customer, and the notice never went out.

## What held

- **The invariant checker.** It demands one notice per order delivered when the failure does not interrupt pings. Without that rule, the test would pass.
- **The saga does not depend on the notice.** The driver confirms pickup and drop-off, so orders finished.
- **The relay.** The lock changed pods with no loss: the failure under test passed.

## What failed

- **The tests already running on kind did not look at the notice.** `TestOrderIsTrackedInTheCluster` checks the SSE position and `delivered`, and passed in CI.
- **The same setting lived in two places.** `SIM_SPEEDUP` and the speed limit have to move together, and nothing enforces it.
- **The first chaos scenario, the drain, missed it.** It does not demand the notice, because draining interrupts the pings.

## Actions

| Action | Status |
| --- | --- |
| Raise the speed limit on `kind` | Done |
| Demand the arrival notice on kind for every PR that touches the environment | Done at the time. kind chaos has since left this repository |
| Raise the limit in any other environment with a high `SIM_SPEEDUP` | Known limit: nothing enforces it |

## Other findings from the same session

- **The replacement can take the outbox before the other replica.** The first version of the test required the old replica and failed on `order` and `payment`. `delete --force` still sends `SIGTERM`, the lock is only released when the process exits, and whoever asks first gets it. The requirement is to lose nothing, and that held on all four services.
- **A connection to a deleted pod can stay open with no answer.** After deleting Postgres, the test took 2 minutes to see the new database, because of its own connection, which goes through a `NodePort`. The services carried on: 256 orders accepted and 1 failed request in that window. The test now caps each query at 5 s, and recovery was measured at 5 s.
- **`delete --force` is not a crash without warning.** That one is the `SIGKILL` in the Compose chaos.

## What this run does not prove

One broker and one Postgres: the tests prove recovery, not high availability. Timings come from a 4 CPU machine that shares everything, and say nothing about production.
