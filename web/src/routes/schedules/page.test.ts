import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import type { Schedule } from '#lib/api/types.ts';
import { agentsApi, schedulesApi } from '#lib/api/client.ts';
import { app, toasts } from '#lib/state.svelte.ts';
import { addTrigger, deleteTrigger } from '#lib/schedules/schedules.ts';

const schedules: Schedule[] = [
	{
		agent: 'digest',
		path: 'agents/digest.yaml',
		state: 'active',
		triggers: [
			{ id: 'hourly', type: 'every', next: '2026-12-14T10:30:00Z', last: '' },
			{ id: 'hook', type: 'webhook', next: '', last: '', error: 'listen tcp :8080: address already in use' },
			{ id: 'inbox', type: 'webhook', next: '', last: '' }
		],
		queue: { durable: true, path: '.queue/digest', stats: { pending: 2, running: 1, failed: 3 } }
	},
	{
		agent: 'locked',
		path: 'locked.yaml',
		state: 'locked',
		error: 'agent already running in another mani process (pid 42)',
		triggers: [{ id: 'nightly', type: 'daily', next: '', last: '' }],
		queue: { durable: false }
	},
	{
		agent: 'broken',
		path: 'sub dir/broken#1.yaml',
		state: 'error',
		error: 'run.approval_timeout: invalid duration',
		triggers: [{ id: 'often', type: 'every', next: '', last: '' }],
		queue: { durable: false }
	},
	{
		agent: 'sleepy',
		path: 'sleepy.yaml',
		state: 'paused',
		triggers: [{ id: 'nightly', type: 'daily', next: '', last: '2026-12-13T22:00:00Z' }],
		queue: { durable: false }
	}
];

vi.mock('#lib/api/client.ts', () => ({
	agentsApi: {
		list: vi.fn(async () => ({
			agents: [
				{ path: 'agents/digest.yaml', name: 'digest', status: 'ok' },
				{ path: 'bad.yaml', name: 'bad', status: 'problems' }
			]
		}))
	},
	schedulesApi: { list: vi.fn(async () => ({ schedules })), pause: vi.fn(), resume: vi.fn(), runNow: vi.fn() }
}));
vi.mock('#lib/schedules/schedules.ts', async (orig) => ({
	...(await orig<typeof import('#lib/schedules/schedules.ts')>()),
	deleteTrigger: vi.fn(),
	addTrigger: vi.fn()
}));

let component: ReturnType<typeof createClassComponent> | undefined;
beforeEach(() => {
	vi.useFakeTimers({ toFake: ['Date'] });
	vi.setSystemTime(new Date('2026-12-14T10:00:00Z'));
});
afterEach(() => {
	vi.clearAllMocks();
	toasts.length = 0;
	app.approvals = 0;
	vi.useRealTimers();
	component?.$destroy();
	component = undefined;
	document.body.innerHTML = '';
});

async function render() {
	const Page = (await import('./+page.svelte')).default;
	component = createClassComponent({ component: Page, target: document.body });
	await tick();
	await tick();
	flushSync();
}

const card = (name: string) =>
	[...document.querySelectorAll('section')].find((s) => s.querySelector('h2')?.textContent === name) as HTMLElement;
const button = (el: HTMLElement, name: string) =>
	[...el.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') ?? b.textContent ?? '').includes(name)) as HTMLButtonElement;

it('shows the next start, a webhook waiting for requests, its listen error and the durable queue counts', async () => {
	await render();
	const c = card('digest');
	expect(c.textContent).toContain('in 30m');
	expect(c.textContent).toContain('On request');
	expect(c.textContent).toContain('address already in use');
	expect(c.textContent).toContain('Durable queue in .queue/digest');
	expect(c.textContent).toContain('2 waiting, 1 running, 3 failed');
	expect(button(c, 'Run now: hourly').disabled).toBe(false);
	expect(button(c, 'Pause').disabled).toBe(false);
});

it('gives the reason of a locked and of a broken agent, keeps Pause and disables Run now', async () => {
	await render();
	const l = card('locked');
	expect(l.textContent).toContain('Not started here.');
	expect(l.textContent).toContain('another mani process (pid 42)');
	expect(l.textContent).toContain('Set run.scheduler.path');
	expect(button(l, 'Run now: nightly').disabled).toBe(true);
	expect(button(l, 'Pause').disabled).toBe(false);

	const b = card('broken');
	expect(b.textContent).toContain('This agent cannot start.');
	expect(b.textContent).toContain('invalid duration');
	expect(button(b, 'Run now: often').disabled).toBe(true);
	expect(b.querySelector('a')?.getAttribute('href')).toBe('/agents/sub%20dir/broken%231.yaml?block=run');
});

const settle = async () => {
	for (let i = 0; i < 4; i++) await tick();
	flushSync();
};

it('shows a paused agent with Resume, no Pause and Run now disabled', async () => {
	await render();
	const p = card('sleepy');
	expect(p.querySelector('.badge')?.textContent).toBe('Paused');
	expect(button(p, 'Resume').disabled).toBe(false);
	expect(button(p, 'Pause')).toBeUndefined();
	expect(button(p, 'Run now: nightly').disabled).toBe(true);
});

it('pauses, resumes and runs now for that agent, then reloads the list', async () => {
	await render();
	const loads = vi.mocked(schedulesApi.list).mock.calls.length;

	button(card('digest'), 'Pause').click();
	await settle();
	expect(schedulesApi.pause).toHaveBeenCalledWith('agents/digest.yaml');

	button(card('sleepy'), 'Resume').click();
	await settle();
	expect(schedulesApi.resume).toHaveBeenCalledWith('sleepy.yaml');

	button(card('digest'), 'Run now: hourly').click();
	await settle();
	expect(schedulesApi.runNow).toHaveBeenCalledWith('agents/digest.yaml', 'hourly');
	expect(toasts.map((t) => t.text).join()).toContain('hourly');

	expect(vi.mocked(schedulesApi.list).mock.calls.length).toBe(loads + 3);
});

it('puts the number of approvals waiting in the tab title (M6-10)', async () => {
	await render();
	expect(document.title).toBe('Schedules - mani');
	app.approvals = 2;
	flushSync();
	expect(document.title).toBe('(2) Schedules - mani');
});

it('asks before deleting a trigger, deletes it from its file and reloads; Cancel keeps it (M6.5-1)', async () => {
	await render();
	const loads = vi.mocked(schedulesApi.list).mock.calls.length;

	button(card('digest'), 'Delete hourly').click();
	flushSync();
	expect(card('digest').textContent).toContain('Delete every? It is removed from digest.yaml.');
	expect(deleteTrigger).not.toHaveBeenCalled();
	button(card('digest'), 'Cancel').click();
	flushSync();
	expect(card('digest').textContent).not.toContain('It is removed from');

	button(card('sleepy'), 'Delete nightly').click();
	flushSync();
	[...card('sleepy').querySelectorAll('button')].find((b) => b.textContent === 'Delete')!.click();
	await settle();
	expect(deleteTrigger).toHaveBeenCalledWith('sleepy.yaml', schedules[3].triggers[0]);
	expect(toasts.map((t) => t.text).join()).toContain('Deleted daily');
	expect(button(card('sleepy'), 'Delete nightly')).toBeUndefined(); // hidden until the daemon rescans
	expect(vi.mocked(schedulesApi.list).mock.calls.length).toBe(loads + 1);
});

it('shows the error of a refused delete in a toast and keeps the question open', async () => {
	vi.mocked(deleteTrigger).mockRejectedValueOnce(new Error('The file changed while deleting: nothing was removed. Try again.'));
	await render();
	button(card('sleepy'), 'Delete nightly').click();
	flushSync();
	[...card('sleepy').querySelectorAll('button')].find((b) => b.textContent === 'Delete')!.click();
	await settle();
	expect(toasts.map((t) => t.text).join()).toContain('nothing was removed');
	expect(card('sleepy').textContent).toContain('It is removed from sleepy.yaml');
});

it('adds a schedule from the dialog: only valid agents, fields checked before saving (M6.5-2)', async () => {
	await render();
	button(document.body, 'New schedule').click();
	await settle();
	const dialog = document.querySelector('[role="dialog"]') as HTMLElement;
	expect([...dialog.querySelectorAll('option')].map((o) => o.textContent)).toEqual(['digest']);
	expect(agentsApi.list).toHaveBeenCalled();

	const every = dialog.querySelector('#ns-every') as HTMLInputElement;
	every.value = '30';
	every.dispatchEvent(new Event('input'));
	(dialog.querySelector('form') as HTMLFormElement).requestSubmit();
	await settle();
	expect(dialog.querySelector('#ns-every-help')?.textContent).toContain('more than zero');
	expect(addTrigger).not.toHaveBeenCalled();

	button(dialog, 'Daily').click();
	flushSync();
	const task = dialog.querySelector('#ns-task') as HTMLTextAreaElement;
	task.value = 'Morning digest.';
	task.dispatchEvent(new Event('input'));
	(dialog.querySelector('form') as HTMLFormElement).requestSubmit();
	await settle();
	expect(addTrigger).toHaveBeenCalledWith('agents/digest.yaml', expect.objectContaining({ type: 'daily', at: '07:00', prompt: 'Morning digest.' }));
	expect(toasts.map((t) => t.text).join()).toContain('Added daily 07:00 to digest.');
	await vi.waitFor(() => expect(document.querySelector('[role="dialog"]')).toBeNull());
});

it('keeps the dialog open with the error of a refused add', async () => {
	vi.mocked(addTrigger).mockRejectedValueOnce(new Error('The file changed while adding: nothing was added. Try again.'));
	await render();
	button(document.body, 'New schedule').click();
	await settle();
	const dialog = document.querySelector('[role="dialog"]') as HTMLElement;
	const task = dialog.querySelector('#ns-task') as HTMLTextAreaElement;
	task.value = 'Check.';
	task.dispatchEvent(new Event('input'));
	(dialog.querySelector('form') as HTMLFormElement).requestSubmit();
	await settle();
	expect(dialog.querySelector('[role="alert"]')?.textContent).toContain('nothing was added');
});
