// SPDX-License-Identifier: AGPL-3.0-or-later
// Incidents on status pages, for people.
import type { IncidentStatus } from './api.ts';

export const incidentStatuses: IncidentStatus[] = ['investigating', 'identified', 'monitoring', 'resolved'];

export const incidentLabels: Record<IncidentStatus, string> = {
  investigating: 'Investigating',
  identified: 'Identified',
  monitoring: 'Monitoring',
  resolved: 'Resolved',
};

/** The update being written for an incident. */
export interface IncidentDraft {
  status: IncidentStatus;
  message: string;
}

/**
 * The drafts for a list of incidents: one with a message typed stays as it
 * is while its incident is still there; any other starts from its incident's
 * status, with no message.
 */
export function keepDrafts(
  incidents: { id: number; status: IncidentStatus }[],
  drafts: Record<number, IncidentDraft | undefined>,
): Record<number, IncidentDraft> {
  return Object.fromEntries(
    incidents.map((i): [number, IncidentDraft] => {
      const d = drafts[i.id];
      return [i.id, d && d.message !== '' ? { status: d.status, message: d.message } : { status: i.status, message: '' }];
    }),
  );
}

/** The badge URLs of a monitor, for README files and dashboards. */
export function badgeURLs(origin: string, id: number): { label: string; url: string }[] {
  const base = `${origin}/api/badge/${id}`;
  return [
    { label: 'Status', url: `${base}/status` },
    { label: 'Uptime, 24 hours', url: `${base}/uptime` },
    { label: 'Uptime, 30 days', url: `${base}/uptime?period=30d` },
    { label: 'Uptime, 1 year', url: `${base}/uptime?period=1y` },
    { label: 'Response time', url: `${base}/response` },
    { label: 'Certificate expiry', url: `${base}/cert` },
  ];
}
