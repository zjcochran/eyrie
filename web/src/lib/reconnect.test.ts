// SPDX-License-Identifier: AGPL-3.0-or-later
import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { retryDelay } from './reconnect.ts';

describe('reconnect', () => {
  it('waits longer after each failure, up to 30 s', () => {
    assert.deepEqual([0, 1, 2, 3, 4, 5, 6, 50].map(retryDelay), [1000, 2000, 4000, 8000, 16000, 30000, 30000, 30000]);
    assert.equal(retryDelay(-1), 1000);
  });
});
