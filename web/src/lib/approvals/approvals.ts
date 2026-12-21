import { m } from '#lib/messages/en.ts';

/** Time left to answer an approval: "45s", "12m 05s", "1h 30m"; "Expired" once it has come (M6-2). */
export function remaining(iso: string, now = Date.now()): string {
	if (!iso) return '';
	const s = Math.floor((Date.parse(iso) - now) / 1000);
	if (s <= 0) return m.approvals.expired;
	if (s < 60) return `${s}s`;
	const min = Math.floor(s / 60);
	if (min < 60) return `${min}m ${String(s % 60).padStart(2, '0')}s`;
	return `${Math.floor(min / 60)}h ${min % 60}m`;
}
