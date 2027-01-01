import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest';
import { flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import type { Schedule } from '#lib/api/types.ts';
import { agentsApi, schedulesApi } from '#lib/api/client.ts';
import { app, toasts } from '#lib/state.svelte.ts';
import { addTrigger, deleteTrigger } from '#lib/schedules/schedules.ts';

const schedules: Schedule[] = [
	{
		agent: 'digest',
		path: 'agents/digest.yaml', needsSignIn: false,
		state: 'active',
		triggers: [
			{ id: 'hourly', type: 'every', every: '30m', prompt: 'Summarize the inbox.', next: '2026-12-14T10:30:00Z', last: '' },
			{ id: 'hook', type: 'webhook', path: '/hook', next: '', last: '', error: 'listen tcp :8080: address already in use' },
			{ id: 'inbox', type: 'webhook', path: '/mail', next: '', last: '' }
		],
		queue: { durable: true, path: '.queue/digest', stats: { pending: 2, running: 1, failed: 3 } },
		lastRun: {
			id: 'r1',
			agent: 'digest',
			agentPath: 'agents/digest.yaml',
			model: 'ollama / llama3',
			task: 'Summarize the inbox.',
			source: 'every',
			sessionId: '',
			title: '',
			status: 'error',
			startedAt: '2026-12-14T09:30:00Z',
			endedAt: '2026-12-14T09:31:00Z',
			summary: { llmCalls: 1, toolCalls: 0, inTokens: 0, outTokens: 0, blocked: 0, masked: 0, errors: 1 }
		}
	},
	{
		agent: 'locked',
		path: 'locked.yaml', needsSignIn: false,
		state: 'locked',
		error: 'agent already running in another mani process (pid 42)',
		triggers: [{ id: 'nightly', type: 'daily', at: '03:00', next: '', last: '' }],
		queue: { durable: false }
	},
	{
		agent: 'broken',
		path: 'sub dir/broken#1.yaml', needsSignIn: false,
		state: 'error',
		error: 'run.approval_timeout: invalid duration',
		triggers: [{ id: 'often', type: 'every', every: '5m', next: '', last: '' }],
		queue: { durable: false }
	},
	{
		agent: 'sleepy',
		path: 'sleepy.yaml', needsSignIn: false,
		state: 'paused',
		triggers: [{ id: 'nightly', type: 'daily', at: '22:00', next: '', last: '2026-12-13T22:00:00Z' }],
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

// The first import compiles the page and its components: on a busy machine that
// alone can outlast a test's 5 s, so it has its own, longer timeout.
let Page: typeof import('./+page.svelte').default;
beforeAll(async () => {
	Page = (await import('./+page.svelte')).default;
}, 30_000);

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
	component = createClassComponent({ component: Page, target: document.body });
	await tick();
	await tick();
	flushSync();
}

const settle = async () => {
	for (let i = 0; i < 4; i++) await tick();
	flushSync();
};

/** The rows of one agent: its <tbody aria-label="name">. */
const agent = (name: string) => document.querySelector(`tbody[aria-label="${name}"]`) as HTMLElement;
/** The <tr> of an agent whose text contains the when label. */
const row = (name: string, when: string) =>
	[...agent(name).querySelectorAll('tr')].find((r) => r.textContent?.includes(when)) as HTMLTableRowElement;
const button = (el: HTMLElement, name: string) =>
	[...el.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') ?? b.textContent ?? '').includes(name)) as HTMLButtonElement;

it('is one flat table: header without subtitle, columns, one tbody per agent with the agent cell spanning its rows (M6.5-3)', async () => {
	await render();
	expect(document.querySelector('h1')?.textContent).toBe('Schedules');
	expect(button(document.body, 'New schedule')).toBeDefined();
	expect(document.body.textContent).not.toContain('They start on their own');

	expect(document.querySelectorAll('table')).toHaveLength(1);
	const heads = [...document.querySelectorAll('th')].map((th) => th.textContent?.trim());
	expect(heads).toEqual(expect.arrayContaining(['Agent', 'When', 'Next', 'Last']));

	for (const s of schedules) expect(agent(s.agent), s.agent).not.toBeNull();
	const d = agent('digest');
	expect(d.querySelectorAll('tr')).toHaveLength(3);
	const cell = d.querySelector('td.agent') as HTMLTableCellElement;
	expect(cell.rowSpan).toBe(3);
	const link = [...cell.querySelectorAll('a')].find((a) => a.textContent?.trim() === 'digest')!;
	expect(link.getAttribute('href')).toBe('/agents/agents/digest.yaml?block=run');
	expect(link.getAttribute('title')).toBe('agents/digest.yaml');

	const b = agent('broken').querySelector('td.agent') as HTMLElement;
	const bl = [...b.querySelectorAll('a')].find((a) => a.textContent?.trim() === 'broken')!;
	expect(bl.getAttribute('href')).toBe('/agents/sub%20dir/broken%231.yaml?block=run');
	expect(bl.getAttribute('title')).toBe('sub dir/broken#1.yaml');
});

it('shows when and task, the next start, a webhook waiting for requests, its listen error and Never as last', async () => {
	await render();
	const hourly = row('digest', 'every 30m');
	expect(hourly.textContent).toContain('Summarize the inbox.');
	expect(hourly.textContent).toContain('in 30m');
	expect(hourly.textContent).toContain('Never');
	expect(button(hourly, 'Run now: every 30m').disabled).toBe(false);
	expect(button(hourly, 'Delete every 30m')).toBeDefined();

	expect(row('digest', 'webhook /hook').textContent).toContain('address already in use');
	expect(row('digest', 'webhook /mail').textContent).toContain('On request');
	expect(row('sleepy', 'daily 22:00').textContent).not.toContain('Never');
});

it('puts Pause, the failed badge and the last run in the agent cell; the queue is gone (M6.5-4, M6.5-11, M6.5-12)', async () => {
	await render();
	const cell = agent('digest').querySelector('td.agent') as HTMLElement;
	expect(button(cell, 'Pause').disabled).toBe(false);
	expect(button(cell, 'Resume')).toBeUndefined();
	expect(cell.textContent).not.toContain('Paused');
	const failed = [...cell.querySelectorAll('a')].find((a) => a.textContent?.trim() === '3 failed')!;
	expect(failed.getAttribute('href')).toBe('/runs?agent=digest&status=error');
	expect(cell.querySelector('a[href="/runs/r1"]')).not.toBeNull();

	// No failed badge and no last run link without them.
	expect(agent('sleepy').textContent).not.toContain('failed');
	expect(agent('sleepy').querySelector('a[href^="/runs/"]')).toBeNull();

	const text = document.body.textContent ?? '';
	expect(text).not.toContain('Durable queue');
	expect(text).not.toContain('In memory');
	expect(text).not.toMatch(/\d+ waiting/);
	expect(text).not.toMatch(/\d+ running/);
});

it('gives the reason of a locked and of a broken agent in the row, keeps Pause and disables Run now', async () => {
	await render();
	const l = row('locked', 'daily 03:00');
	expect(l.textContent).toContain('Another mani process');
	expect(l.querySelector('[title="agent already running in another mani process (pid 42)"]')).not.toBeNull();
	expect(button(l, 'Run now: daily 03:00').disabled).toBe(true);
	expect(button(agent('locked'), 'Pause').disabled).toBe(false);

	const b = row('broken', 'every 5m');
	expect(b.textContent).toContain('invalid duration');
	expect(b.querySelector('[title="run.approval_timeout: invalid duration"]')).not.toBeNull();
	expect(button(b, 'Run now: every 5m').disabled).toBe(true);
});

it('shows a paused agent with its rows greyed, Resume, no Pause and Run now disabled (M6.5-5)', async () => {
	await render();
	const p = agent('sleepy');
	const badge = p.querySelector('.badge.muted');
	expect(badge?.textContent?.trim()).toBe('Paused');
	expect(button(p, 'Resume').disabled).toBe(false);
	expect(button(p, 'Pause')).toBeUndefined();
	const r = row('sleepy', 'daily 22:00');
	expect(r.classList.contains('paused')).toBe(true);
	expect(button(r, 'Run now: daily 22:00').disabled).toBe(true);
	for (const tr of agent('digest').querySelectorAll('tr')) expect(tr.classList.contains('paused')).toBe(false);
});

it('pauses, resumes and runs now for that agent, then reloads the list', async () => {
	await render();
	const loads = vi.mocked(schedulesApi.list).mock.calls.length;

	button(agent('digest'), 'Pause').click();
	await settle();
	expect(schedulesApi.pause).toHaveBeenCalledWith('agents/digest.yaml');

	button(agent('sleepy'), 'Resume').click();
	await settle();
	expect(schedulesApi.resume).toHaveBeenCalledWith('sleepy.yaml');

	button(agent('digest'), 'Run now: every 30m').click();
	await settle();
	expect(schedulesApi.runNow).toHaveBeenCalledWith('agents/digest.yaml', 'hourly');
	expect(toasts.map((t) => t.text).join()).toContain('every 30m');

	expect(vi.mocked(schedulesApi.list).mock.calls.length).toBe(loads + 3);
});

it('shows Nothing scheduled with a New schedule button when no agent has triggers', async () => {
	vi.mocked(schedulesApi.list).mockImplementation(async () => ({ schedules: [] }));
	try {
		await render();
		expect(document.body.textContent).toContain('Nothing scheduled');
		const news = [...document.querySelectorAll('button')].filter((b) => b.textContent?.includes('New schedule'));
		expect(news).toHaveLength(2);
		expect(document.querySelector('tbody[aria-label]')).toBeNull();
	} finally {
		vi.mocked(schedulesApi.list).mockImplementation(async () => ({ schedules }));
	}
});

it('puts the number of approvals waiting in the tab title (M6-10)', async () => {
	await render();
	expect(document.title).toBe('Schedules - mani');
	app.approvals = 2;
	flushSync();
	expect(document.title).toBe('(2) Schedules - mani');
});

it('asks before deleting a trigger in place of its row, deletes it from its file and reloads; Cancel keeps it (M6.5-1)', async () => {
	await render();
	const loads = vi.mocked(schedulesApi.list).mock.calls.length;

	button(agent('digest'), 'Delete every 30m').click();
	flushSync();
	expect(agent('digest').textContent).toContain('Delete every 30m? It is removed from digest.yaml.');
	expect(button(agent('digest'), 'Run now: every 30m')).toBeUndefined(); // the question replaces the row
	expect(deleteTrigger).not.toHaveBeenCalled();
	button(agent('digest'), 'Cancel').click();
	flushSync();
	expect(agent('digest').textContent).not.toContain('It is removed from');
	expect(button(agent('digest'), 'Run now: every 30m')).toBeDefined();

	button(agent('sleepy'), 'Delete daily 22:00').click();
	flushSync();
	[...agent('sleepy').querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Delete')!.click();
	await settle();
	expect(deleteTrigger).toHaveBeenCalledWith('sleepy.yaml', schedules[3].triggers[0]);
	expect(toasts.map((t) => t.text).join()).toContain('Deleted daily');
	expect(button(document.body, 'Delete daily 22:00')).toBeUndefined(); // hidden until the daemon rescans
	expect(vi.mocked(schedulesApi.list).mock.calls.length).toBe(loads + 1);
});

it('shows the error of a refused delete in a toast and keeps the question open', async () => {
	vi.mocked(deleteTrigger).mockRejectedValueOnce(new Error('The file changed while deleting: nothing was removed. Try again.'));
	await render();
	button(agent('sleepy'), 'Delete daily 22:00').click();
	flushSync();
	[...agent('sleepy').querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Delete')!.click();
	await settle();
	expect(toasts.map((t) => t.text).join()).toContain('nothing was removed');
	expect(agent('sleepy').textContent).toContain('Delete daily 22:00? It is removed from sleepy.yaml');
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

it('says Needs sign-in for an agent whose MCP server needs it and links to its MCP servers (M7-11)', async () => {
	schedules.push({
		agent: 'docs',
		path: 'team/my docs.yaml', needsSignIn: true,
		state: 'error',
		error: 'build: [mcp "docs"]: needs sign-in',
		triggers: [{ id: 'h', type: 'every', every: '1h', next: '', last: '' }],
		queue: { durable: false }
	});
	try {
		await render();
		const r = row('docs', 'every 1h');
		expect(r.textContent).toContain('Needs sign-in');
		const link = r.querySelector<HTMLAnchorElement>('a[href="/agents/team/my%20docs.yaml?block=capabilities.mcp"]');
		expect(link).not.toBeNull();
		expect(link!.getAttribute('title')).toBe('build: [mcp "docs"]: needs sign-in');
	} finally {
		schedules.pop();
	}
});
