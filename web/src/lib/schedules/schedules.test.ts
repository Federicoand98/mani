import { describe, expect, it, vi } from 'vitest';
import { agentsApi, ApiError } from '#lib/api/client.ts';
import { sourceLabel } from '#lib/runs/runs.ts';
import type { Run, Schedule, ScheduleTrigger } from '#lib/api/types.ts';
import { addTrigger, deleteTrigger, draftError, groups, nextStarts, relative, stateTone, triggerIndex, whenLabel } from './schedules.ts';

vi.mock('#lib/api/client.ts', async (orig) => ({
	...(await orig<typeof import('#lib/api/client.ts')>()),
	agentsApi: { get: vi.fn(), save: vi.fn(), check: vi.fn(async () => ({ problems: [] })) }
}));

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

describe('triggerIndex', () => {
	const list = [{ type: 'every', every: '30m', prompt: 'a' }, { name: 'nightly', type: 'daily', at: '07:00' }, { type: 'every', every: '30m', prompt: 'b' }];
	it('finds a named trigger by name and an unnamed one by what it does', () => {
		expect(triggerIndex(list, { id: 'nightly', type: 'daily', next: '', last: '' })).toBe(1);
		expect(triggerIndex(list, { id: '0123456789ab', type: 'every', every: '30m', prompt: 'b', next: '', last: '' })).toBe(2);
		// A named row never takes an unnamed entry that does the same thing.
		expect(triggerIndex(list, { id: 'renamed', type: 'every', every: '30m', prompt: 'b', next: '', last: '' })).toBe(-1);
		expect(triggerIndex(list, { id: 'gone', type: 'daily', at: '07:00', next: '', last: '' })).toBe(-1);
	});

	it('matches a field written with ${VAR} against its expanded value', () => {
		const vars = [{ type: 'every', every: '${EVERY}', prompt: 'digest for ${USER}' }, { name: '${NAME}', type: 'daily', at: '07:00' }];
		expect(triggerIndex(vars, { id: '0123456789ab', type: 'every', every: '1h', prompt: 'digest for ana', next: '', last: '' })).toBe(0);
		expect(triggerIndex(vars, { id: 'nightly', type: 'daily', at: '07:00', next: '', last: '' })).toBe(1);
	});
});

describe('deleteTrigger', () => {
	const text = 'name: digest\nrun:\n  # every half hour\n  triggers:\n    - type: every # fast\n      every: 30m\n    - name: nightly\n      type: daily\n      at: "07:00"\n';
	const nightly: ScheduleTrigger = { id: 'nightly', type: 'daily', at: '07:00', next: '', last: '' };

	it('removes only that entry, keeps the comments and saves with the loaded version', async () => {
		vi.mocked(agentsApi.get).mockResolvedValue({ path: 'd.yaml', text, version: 'v1', problems: [] } as never);
		vi.mocked(agentsApi.save).mockImplementation(async (_p, b) => ({ path: 'd.yaml', text: b.text, version: 'v2', problems: [] }) as never);
		await deleteTrigger('d.yaml', nightly);
		expect(agentsApi.save).toHaveBeenCalledWith('d.yaml', {
			text: 'name: digest\nrun:\n  # every half hour\n  triggers:\n    - type: every # fast\n      every: 30m\n',
			version: 'v1',
			force: false
		});
	});

	it('throws on a conflict and when the trigger is no longer in the file', async () => {
		vi.mocked(agentsApi.get).mockResolvedValue({ path: 'd.yaml', text, version: 'v1', problems: [] } as never);
		vi.mocked(agentsApi.save).mockRejectedValue(new ApiError(409, 'changed'));
		await expect(deleteTrigger('d.yaml', nightly)).rejects.toThrow('nothing was removed');
		vi.mocked(agentsApi.save).mockClear();
		await expect(deleteTrigger('d.yaml', { ...nightly, id: 'other' })).rejects.toThrow('no longer in the file');
		expect(agentsApi.save).not.toHaveBeenCalled();
	});
});

describe('draftError', () => {
	const d = { type: 'every' as const, every: '30m', at: '07:00', addr: '', path: '/hook', prompt: 'Check the inbox.' };
	it('accepts what the daemon accepts', () => {
		expect(draftError(d)).toBeNull();
		expect(draftError({ ...d, every: '1h30m' })).toBeNull();
		expect(draftError({ ...d, type: 'daily' })).toBeNull();
		expect(draftError({ ...d, type: 'webhook', addr: ':8080' })).toBeNull();
	});
	it('names the field that is wrong', () => {
		expect(draftError({ ...d, every: '30' })?.field).toBe('every');
		expect(draftError({ ...d, every: '0m' })?.field).toBe('every');
		expect(draftError({ ...d, every: '0.5ns' })?.field).toBe('every');
		expect(draftError({ ...d, every: '3000000h' })?.field).toBe('every');
		expect(draftError({ ...d, type: 'daily', at: '25:00' })?.field).toBe('at');
		expect(draftError({ ...d, type: 'daily', at: '' })?.field).toBe('at');
		expect(draftError({ ...d, type: 'webhook', path: 'hook' })?.field).toBe('path');
		expect(draftError({ ...d, prompt: '  ' })?.field).toBe('prompt');
	});
});

describe('addTrigger', () => {
	const text = 'name: digest\nrun:\n  # every half hour\n  triggers:\n    - type: every # fast\n      every: 30m\n';
	const daily = { type: 'daily' as const, every: '', at: '07:00', addr: '', path: '', prompt: 'Morning digest.' };

	it('appends the entry, keeps the comments, checks it and saves with the loaded version', async () => {
		vi.mocked(agentsApi.get).mockResolvedValue({ path: 'd.yaml', text, version: 'v1', problems: [] } as never);
		vi.mocked(agentsApi.check).mockResolvedValue({ problems: [] });
		vi.mocked(agentsApi.save).mockImplementation(async (_p, b) => ({ path: 'd.yaml', text: b.text, version: 'v2', problems: [] }) as never);
		await addTrigger('d.yaml', daily);
		const want = text + '    - type: daily\n      at: 07:00\n      prompt: Morning digest.\n';
		expect(agentsApi.check).toHaveBeenCalledWith(want, 'd.yaml');
		expect(agentsApi.save).toHaveBeenCalledWith('d.yaml', { text: want, version: 'v1', force: false });
	});

	it('writes only the fields of its type, and creates run.triggers when missing', async () => {
		vi.mocked(agentsApi.get).mockResolvedValue({ path: 'w.yaml', text: 'name: w\n', version: 'v1', problems: [] } as never);
		vi.mocked(agentsApi.check).mockResolvedValue({ problems: [] });
		vi.mocked(agentsApi.save).mockImplementation(async (_p, b) => ({ path: 'w.yaml', text: b.text, version: 'v2', problems: [] }) as never);
		await addTrigger('w.yaml', { type: 'webhook', every: '30m', at: '07:00', addr: '', path: '/mail', prompt: 'Sort it.' });
		const saved = vi.mocked(agentsApi.save).mock.lastCall![1].text;
		expect(saved).toContain('type: webhook');
		expect(saved).toContain('path: /mail');
		expect(saved).not.toContain('every');
		expect(saved).not.toContain('addr');
	});

	it('throws on a problem from mani and on a conflict, never saving over the file', async () => {
		vi.mocked(agentsApi.get).mockResolvedValue({ path: 'd.yaml', text, version: 'v1', problems: [] } as never);
		vi.mocked(agentsApi.save).mockClear();
		vi.mocked(agentsApi.check).mockResolvedValue({ problems: [{ path: 'run.triggers[1].path', line: 7, message: 'run.triggers[1].path: "/hook" declared twice' }] });
		await expect(addTrigger('d.yaml', daily)).rejects.toThrow('declared twice');
		expect(agentsApi.save).not.toHaveBeenCalled();
		vi.mocked(agentsApi.check).mockResolvedValue({ problems: [] });
		vi.mocked(agentsApi.save).mockRejectedValue(new ApiError(409, 'changed'));
		await expect(addTrigger('d.yaml', daily)).rejects.toThrow('nothing was added');
		await expect(addTrigger('d.yaml', { ...daily, type: 'every', every: '30m', prompt: '' })).rejects.toThrow('same time and task');
		expect(vi.mocked(agentsApi.save).mock.lastCall![1].force).toBe(false);
	});
});
