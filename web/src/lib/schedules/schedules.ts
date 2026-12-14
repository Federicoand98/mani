import { m } from '#lib/messages/en.ts';

const t = m.schedules;

/** "in 40s", "in 4m", "in 2h 5m", "in 2d 3h"; "due" once it has come; "" without a start. */
export function relative(iso: string, now = Date.now()): string {
	if (!iso) return '';
	const s = Math.floor((Date.parse(iso) - now) / 1000);
	if (s <= 0) return t.due;
	if (s < 60) return t.inTime(`${s}s`);
	const min = Math.floor(s / 60);
	if (min < 60) return t.inTime(`${min}m`);
	const h = Math.floor(min / 60);
	if (h < 24) return t.inTime(`${h}h ${min % 60}m`);
	return t.inTime(`${Math.floor(h / 24)}d ${h % 24}h`);
}

/** The badge class of a daemon state (M6-5, M6-6). */
export const stateTone = (state: string) =>
	({ active: 'ok', paused: 'muted', locked: 'warn', error: 'error' })[state] ?? 'muted';
