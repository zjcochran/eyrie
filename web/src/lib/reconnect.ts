// SPDX-License-Identifier: AGPL-3.0-or-later
// Reconnecting to the server's event stream. A pure function, so the tests
// can run it.

/** How long to wait, in ms, before trying again after this many failures in a row: 1 s, doubling to 30 s. */
export function retryDelay(failures: number): number {
  return Math.min(30_000, 1000 * 2 ** Math.max(0, failures));
}
