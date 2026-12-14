import { describe, expect, it } from 'vitest';
import { sourceLabel } from '#lib/runs/runs.ts';
import type { Run, Schedule, ScheduleTrigger } from '#lib/api/types.ts';
import { groups, nextStarts, relative, stateTone, whenLabel } from './schedules.ts';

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

const trig = (t: Partial<ScheduleTrigger> & { type: string }): ScheduleTrigger => ({ id: 'x', next: '', last: '', ...t });

describe('whenLabel', () => {
	it('says when a trigger starts (M6.5-3)', () => {
		expect(whenLabel(trig({ type: 'every', every: '30m' }))).toBe('every 30m');
		expect(whenLabel(trig({ type: 'daily', at: '07:00' }))).toBe('daily 07:00');
		expect(whenLabel(trig({ type: 'webhook', addr: ':8080', path: '/deploy' }))).toBe('webhook /deploy');
		expect(whenLabel(trig({ type: 'webhook', addr: ':8080' }))).toBe('webhook /hook');
		expect(whenLabel(trig({ type: 'cron' }))).toBe('cron');
		expect(whenLabel(trig({ type: 'every' }))).toBe('every');
		expect(whenLabel(trig({ type: 'daily' }))).toBe('daily');
	});
});

describe('groups', () => {
	it('keeps the rows of one agent together, in API order, with a failed count only from a durable queue', () => {
		const last = { id: 'r1', status: 'ok' } as Run;
		const list: Schedule[] = [
			{
				agent: 'a',
				path: 'a.yaml',
				state: 'active',
				triggers: [
					trig({ id: 't1', type: 'every', every: '30m', prompt: 'tick', next: 'N1', last: 'L1' }),
					trig({ id: 't2', type: 'webhook', addr: ':8080', error: 'port in use' })
				],
				queue: { durable: true, path: 'q/a', stats: { pending: 0, running: 0, failed: 2 } },
				lastRun: last
			},
			{ agent: 'none', path: 'none.yaml', state: 'active', triggers: [], queue: { durable: false } },
			{
				agent: 'b',
				path: 'b.yaml',
				state: 'paused',
				error: 'boom',
				triggers: [trig({ id: 'm', type: 'daily', at: '07:00', prompt: 'morning' })],
				queue: { durable: false }
			}
		];
		expect(groups(list)).toEqual([
			{
				agent: 'a',
				path: 'a.yaml',
				state: 'active',
				error: undefined,
				paused: false,
				failed: 2,
				lastRun: last,
				rows: [
					{ id: 't1', when: 'every 30m', task: 'tick', next: 'N1', last: 'L1', error: undefined },
					{ id: 't2', when: 'webhook /hook', task: '', next: '', last: '', error: 'port in use' }
				]
			},
			{
				agent: 'b',
				path: 'b.yaml',
				state: 'paused',
				error: 'boom',
				paused: true,
				failed: 0,
				lastRun: undefined,
				rows: [{ id: 'm', when: 'daily 07:00', task: 'morning', next: '', last: '', error: undefined }]
			}
		]);
	});
});
