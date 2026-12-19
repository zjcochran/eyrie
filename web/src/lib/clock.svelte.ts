// SPDX-License-Identifier: AGPL-3.0-or-later
// The time now, for what is shown relative to it ("5 s ago", "2 min late",
// today's date): one clock for every page, running only while a page uses it.

export const clock = $state({ now: Date.now() });

let users = 0;
let timer: ReturnType<typeof setInterval> | undefined;

/** Keeps the clock running, a second at a time, until the returned function is called. */
export function runClock(): () => void {
  if (users === 0) {
    clock.now = Date.now();
    timer = setInterval(() => (clock.now = Date.now()), 1000);
  }
  users++;
  return () => {
    users--;
    if (users === 0) clearInterval(timer);
  };
}
