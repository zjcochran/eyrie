// SPDX-License-Identifier: AGPL-3.0-or-later
import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { badgeURLs, incidentLabels, incidentStatuses, keepDrafts } from './incidents.ts';

describe('incidents', () => {
  it('labels every status', () => {
    assert.deepEqual(
      incidentStatuses.map((s) => incidentLabels[s]),
      ['Investigating', 'Identified', 'Monitoring', 'Resolved'],
    );
  });
  it('lists the badges of a monitor', () => {
    const urls = badgeURLs('https://eyrie.example.com', 3);
    assert.equal(urls.length, 6);
    assert.equal(urls[0].url, 'https://eyrie.example.com/api/badge/3/status');
    assert.equal(urls[2].url, 'https://eyrie.example.com/api/badge/3/uptime?period=30d');
  });
  it('keeps the updates being written for incidents still there', () => {
    const drafts = keepDrafts(
      [
        { id: 1, status: 'monitoring' },
        { id: 2, status: 'identified' },
        { id: 4, status: 'investigating' },
      ],
      {
        1: { status: 'resolved', message: 'Fixed.' },
        2: { status: 'resolved', message: '' },
        3: { status: 'monitoring', message: 'Gone with its incident.' },
      },
    );
    assert.deepEqual(drafts, {
      1: { status: 'resolved', message: 'Fixed.' },
      2: { status: 'identified', message: '' },
      4: { status: 'investigating', message: '' },
    });
  });
});
