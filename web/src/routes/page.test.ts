import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import type { AgentSummary, Approval, Schedule } from '#lib/api/types.ts';
import { app } from '#lib/state.svelte.ts';

let approvals: Approval[] = [];
let schedules: Schedule[] = [];
let agents: AgentSummary[] = [];

vi.mock('#lib/api/client.ts', () => ({
	ApiError: class extends Error {},
	api: { conversations: async () => ({ conversations: [] }) },
	agentsApi: { list: async () => ({ agents }) },
	runsApi: { list: async () => ({ runs: [] }) },
	approvalsApi: { list: async () => ({ approvals }) },
	schedulesApi: { list: async () => ({ schedules }) }
}));

let component: ReturnType<typeof createClassComponent> | undefined;
beforeEach(() => {
	agents = [];
	app.connection = 'ok';
	vi.useFakeTimers({ toFake: ['Date'] });
	vi.setSystemTime(new Date('2026-12-14T10:00:00Z'));
	approvals = [
		{ id: 'a1', agent: 'digest', path: 'digest.yaml', runId: 'r-1', tool: 'bash', risk: 'execute', preview: 'echo hi', expires: '2026-12-14T10:04:30Z' }
	];
	schedules = [
		{
			agent: 'digest',
			path: 'digest.yaml', needsSignIn: false,
			state: 'active',
			triggers: [
				{ id: 'hourly', type: 'every', next: '2026-12-14T11:00:00Z', last: '' },
				{ id: 'quick', type: 'every', next: '2026-12-14T10:05:00Z', last: '' }
			],
			queue: { durable: false }
		},
		{ agent: 'mailer', path: 'mailer.yaml', needsSignIn: false, state: 'locked', error: 'agent already running in another mani process (pid 7)', triggers: [], queue: { durable: false } },
		{
			agent: 'hooked',
			path: 'hooked.yaml', needsSignIn: false,
			state: 'active',
			triggers: [{ id: 'push', type: 'webhook', next: '', last: '', error: 'listen tcp :8080: address already in use' }],
			queue: { durable: false }
		},
		{ agent: 'sleepy', path: 'sleepy.yaml', needsSignIn: false, state: 'paused', triggers: [{ id: 'nightly', type: 'daily', next: '', last: '' }], queue: { durable: false } }
	];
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
	for (let i = 0; i < 4; i++) await tick();
	flushSync();
}

const block = (title: string) =>
	[...document.querySelectorAll('section')].find((s) => s.querySelector('h2')?.textContent === title) as HTMLElement | undefined;

it('Waiting for you lists the approvals with their countdown and the agents that cannot start', async () => {
	await render();
	const b = block('Waiting for you')!;
	expect(b).toBeTruthy();
	expect(b.textContent).toContain('digest');
	expect(b.textContent).toContain('bash');
	expect(b.textContent).toContain('4m 30s');
	expect(b.querySelector('a[href="/approvals"]')).toBeTruthy();
	expect(b.textContent).toContain('mailer');
	expect(b.textContent).toContain('another mani process');
	expect(b.querySelector('a[href="/schedules"]')).toBeTruthy();
	expect(b.textContent).toContain('hooked does not start');
	expect(b.textContent).toContain('address already in use');
	expect(b.textContent).not.toContain('sleepy');
});

it('Next starts lists the planned starts soonest first, and only those with a time', async () => {
	await render();
	const b = block('Next starts')!;
	expect(b).toBeTruthy();
	const text = b.textContent ?? '';
	expect(text.indexOf('quick')).toBeGreaterThan(-1);
	expect(text.indexOf('quick')).toBeLessThan(text.indexOf('hourly'));
	expect(text).toContain('in 5m');
	expect(text).toContain('in 1h 0m');
	expect(text).not.toContain('nightly');
});

it('hides both blocks without approvals and schedules', async () => {
	approvals = [];
	schedules = [];
	await render();
	expect(block('Waiting for you')).toBeUndefined();
	expect(block('Next starts')).toBeUndefined();
});

it('does not ask mani while it is unreachable', async () => {
	app.connection = 'offline';
	await render();
	expect(block('Waiting for you')).toBeUndefined();
	expect(block('Next starts')).toBeUndefined();
});

it('Waiting for you says which agent needs sign-in and links to its MCP servers (M7-11)', async () => {
	schedules.push({
		agent: 'docs',
		path: 'team/docs.yaml', needsSignIn: true,
		state: 'error',
		error: 'build: [mcp "docs"]: needs sign-in',
		triggers: [{ id: 'h', type: 'every', next: '', last: '' }],
		queue: { durable: false }
	});
	await render();
	const b = block('Waiting for you')!;
	expect(b.textContent).toContain('docs needs sign-in');
	expect(b.textContent).not.toContain('docs does not start');
	const link = b.querySelector<HTMLAnchorElement>('a[href="/agents/team/docs.yaml?block=capabilities.mcp"]');
	expect(link?.textContent).toContain('Sign in');
	const toSchedules = [...b.querySelectorAll('a[href="/schedules"]')].map((a) => a.textContent ?? '');
	expect(toSchedules.some((text) => text.includes('docs'))).toBe(false);
	expect(toSchedules.some((text) => text.includes('mailer'))).toBe(true);
});

it('Waiting for you also lists an agent without a schedule that needs sign-in (M7-11)', async () => {
	agents = [
		{ name: 'helper', path: 'helper.yaml', needsSignIn: true, startError: 'needs sign-in: https://mcp.example.com/mcp asks for sign-in' } as AgentSummary,
		{ name: 'digest', path: 'digest.yaml', needsSignIn: true, startError: 'needs sign-in' } as AgentSummary
	];
	await render();
	const b = block('Waiting for you')!;
	expect(b.textContent).toContain('helper needs sign-in');
	expect(b.querySelector('a[href="/agents/helper.yaml?block=capabilities.mcp"]')).toBeTruthy();
	// digest has a schedule: Schedules speaks for it, no second row.
	expect(b.textContent).not.toContain('digest needs sign-in');
});
