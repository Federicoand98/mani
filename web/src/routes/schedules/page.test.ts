import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import type { Schedule } from '#lib/api/types.ts';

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
	}
];

vi.mock('#lib/api/client.ts', () => ({
	schedulesApi: { list: vi.fn(async () => ({ schedules })), pause: vi.fn(), resume: vi.fn(), runNow: vi.fn() }
}));

let component: ReturnType<typeof createClassComponent> | undefined;
beforeEach(() => {
	vi.useFakeTimers({ toFake: ['Date'] });
	vi.setSystemTime(new Date('2026-12-14T10:00:00Z'));
});
afterEach(() => {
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
