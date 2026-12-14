import { describe, expect, it } from 'vitest';
import { sourceLabel } from '#lib/runs/runs.ts';
import type { Schedule } from '#lib/api/types.ts';
import { nextStarts, relative, stateTone } from './schedules.ts';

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

describe('nextStarts', () => {
	const sched = (agent: string, state: string, next: string[]): Schedule => ({
		agent,
		path: agent + '.yaml',
		state,
		triggers: next.map((n, i) => ({ id: `${agent}-${i}`, type: n ? 'every' : 'webhook', next: n, last: '' })),
		queue: { durable: false }
	});
	it('lists the planned starts of all agents, soonest first, at most n', () => {
		const list = [
			sched('a', 'active', ['2026-12-14T12:00:00Z', '']),
			sched('b', 'active', ['2026-12-14T10:30:00Z', '2026-12-14T11:00:00Z']),
			sched('c', 'paused', [''])
		];
		expect(nextStarts(list, 2)).toEqual([
			{ agent: 'b', path: 'b.yaml', id: 'b-0', next: '2026-12-14T10:30:00Z' },
			{ agent: 'b', path: 'b.yaml', id: 'b-1', next: '2026-12-14T11:00:00Z' }
		]);
		expect(nextStarts(list).map((s) => s.id)).toEqual(['b-0', 'b-1', 'a-0']);
	});
});
