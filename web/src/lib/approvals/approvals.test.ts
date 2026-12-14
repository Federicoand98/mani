import { expect, it } from 'vitest';
import { remaining } from './approvals.ts';

const now = Date.parse('2026-12-14T10:00:00Z');

it('counts down in minutes and seconds, hours past the hour', () => {
	expect(remaining('2026-12-14T10:00:45Z', now)).toBe('45s');
	expect(remaining('2026-12-14T10:12:05Z', now)).toBe('12m 05s');
	expect(remaining('2026-12-14T11:30:00Z', now)).toBe('1h 30m');
});

it('says expired once the time has come, and nothing without a deadline', () => {
	expect(remaining('2026-12-14T10:00:00Z', now)).toBe('Expired');
	expect(remaining('2026-12-14T09:59:00Z', now)).toBe('Expired');
	expect(remaining('', now)).toBe('');
});
