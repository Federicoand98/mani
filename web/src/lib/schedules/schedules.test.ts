import { describe, expect, it } from 'vitest';
import { sourceLabel } from '#lib/runs/runs.ts';
import { relative, stateTone } from './schedules.ts';

describe('relative', () => {
	const now = Date.parse('2026-12-14T10:00:00Z');
	it('says how long until the next start', () => {
		expect(relative('2026-12-14T10:00:40Z', now)).toBe('in 40s');
		expect(relative('2026-12-14T10:04:10Z', now)).toBe('in 4m');
		expect(relative('2026-12-14T12:05:00Z', now)).toBe('in 2h 5m');
		expect(relative('2026-12-16T13:00:00Z', now)).toBe('in 2d 3h');
	});
	it('says "due" for a start that is now or past, and nothing without one', () => {
		expect(relative('2026-12-14T09:59:00Z', now)).toBe('due');
		expect(relative('', now)).toBe('');
	});
});

describe('stateTone', () => {
	it('maps each daemon state to a badge', () => {
		expect(stateTone('active')).toBe('ok');
		expect(stateTone('paused')).toBe('muted');
		expect(stateTone('locked')).toBe('warn');
		expect(stateTone('error')).toBe('error');
	});
});

it('names the source of a Run now task', () => {
	expect(sourceLabel('manual')).toBe('Run now');
});
