import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import type { AgentSummary } from '#lib/api/types.ts';

const agents: AgentSummary[] = [
	{
		path: 'agents/digest.yaml', needsSignIn: false, mention: '',
		name: 'digest',
		description: 'Summarizes the inbox every half hour.',
		provider: 'ollama',
		model: 'llama3',
		tools: 3,
		triggers: ['every 30m'],
		status: 'ok',
		problems: 0,
		updatedAt: '',
		startError: ''
	},
	{
		path: 'team/ops/watcher.yaml', needsSignIn: false, mention: '',
		name: 'watcher',
		description: 'Keeps an eye on the logs.',
		provider: 'anthropic',
		model: 'claude-sonnet',
		tools: 1,
		triggers: [],
		status: 'problems',
		problems: 2,
		updatedAt: '',
		startError: ''
	},
	{
		path: 'broken.yaml', needsSignIn: false, mention: '',
		name: 'broken',
		description: '',
		provider: 'openai',
		model: 'gpt-4o',
		tools: 0,
		triggers: [],
		status: 'invalid',
		problems: 1,
		updatedAt: '',
		startError: ''
	},
	{
		path: 'a.yaml', needsSignIn: false, mention: '',
		name: 'docs-helper',
		description: '',
		provider: 'ollama',
		model: 'llama3',
		tools: 0,
		triggers: [],
		status: 'ok',
		problems: 0,
		updatedAt: '',
		startError: 'the agent a.yaml cannot start: mcp server "docs": connection refused'
	}
];

vi.mock('#lib/api/client.ts', () => ({
	agentsApi: { list: vi.fn(async () => ({ agents })), remove: vi.fn() }
}));

let component: ReturnType<typeof createClassComponent> | undefined;
afterEach(() => {
	vi.clearAllMocks();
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

/** The <tr> of an agent, found by its name link. */
const row = (name: string) =>
	[...document.querySelectorAll('tbody tr')].find((r) =>
		[...r.querySelectorAll('a')].some((a) => a.textContent?.trim() === name)
	) as HTMLTableRowElement | undefined;
const link = (name: string) => [...row(name)!.querySelectorAll('a')].find((a) => a.textContent?.trim() === name)!;

it('links the name to the agent with the path in the tooltip, shows the description and not the path (M6.5-6)', async () => {
	await render();
	const l = link('digest');
	expect(l.getAttribute('href')).toBe('/agents/agents/digest.yaml');
	expect(l.getAttribute('title')).toBe('agents/digest.yaml');
	const r = row('digest')!;
	expect(r.textContent).toContain('Summarizes the inbox every half hour.');
	expect(r.textContent).not.toContain('agents/digest.yaml');
	expect(row('watcher')!.textContent).not.toContain('team/ops/watcher.yaml');
});

it('shows only the model, not the provider (M6.5-6)', async () => {
	await render();
	expect(row('digest')!.textContent).toContain('llama3');
	expect(row('digest')!.textContent).not.toContain('ollama');
	expect(row('watcher')!.textContent).toContain('claude-sonnet');
	expect(row('watcher')!.textContent).not.toContain('anthropic');
});

it('has no Tools and no Runs columns (M6.5-6)', async () => {
	await render();
	const heads = [...document.querySelectorAll('th')].map((th) => th.textContent?.trim());
	expect(heads).toEqual(expect.arrayContaining(['Agent', 'Model']));
	expect(heads).not.toContain('Tools');
	expect(heads).not.toContain('Runs');
	expect(row('watcher')!.textContent).not.toContain('when asked');
});

it('marks an agent with triggers with a clock labelled by its triggers, none without (M6.5-6)', async () => {
	await render();
	expect(row('digest')!.querySelector('[aria-label="Scheduled: every 30m"]')).not.toBeNull();
	expect(row('watcher')!.querySelector('[aria-label^="Scheduled"]')).toBeNull();
	expect(row('broken')!.querySelector('[aria-label^="Scheduled"]')).toBeNull();
});

it('shows a status badge only when the agent is not ok (M6.5-6)', async () => {
	await render();
	expect(row('digest')!.textContent).not.toContain('Ready');
	expect(row('digest')!.querySelector('.badge')).toBeNull();
	expect(row('watcher')!.textContent).toContain('2 problems');
	expect(row('broken')!.textContent).toContain('YAML not valid');
});

it('still filters by a fragment that is only in the path (M6.5-6)', async () => {
	await render();
	const input = document.querySelector('#agent-filter') as HTMLInputElement;
	input.value = 'ops/';
	input.dispatchEvent(new Event('input'));
	flushSync();
	expect(row('watcher')).toBeDefined();
	expect(row('digest')).toBeUndefined();
	expect(row('broken')).toBeUndefined();
});

it('the pencil opens the agent in the editor instead of renaming it', async () => {
	await render();
	const pencil = row('digest')!.querySelector<HTMLAnchorElement>('a[aria-label="Edit digest"]');
	expect(pencil?.getAttribute('href')).toBe('/agents/agents/digest.yaml');
	expect(row('digest')!.querySelector('[aria-label^="Rename"]')).toBeNull();
});

it('marks an agent that cannot start with a badge that tells why, none otherwise (M7-7)', async () => {
	await render();
	const badge = [...row('docs-helper')!.querySelectorAll('.badge')].find((b) => b.textContent?.trim() === 'Cannot start');
	expect(badge).toBeDefined();
	const why = [
		badge!.getAttribute('title'),
		badge!.getAttribute('aria-description'),
		...(badge!.getAttribute('aria-describedby') ?? '')
			.split(' ')
			.filter(Boolean)
			.map((id) => document.getElementById(id)?.textContent)
	].join(' ');
	expect(why).toContain('mcp server "docs": connection refused');
	for (const name of ['digest', 'watcher', 'broken']) expect(row(name)!.textContent).not.toContain('Cannot start');
});

it('marks an agent that needs sign-in with a badge that opens its MCP servers, not with Cannot start (M7-11)', async () => {
	agents.push({
		path: 'team/docs.yaml', needsSignIn: true, mention: '',
		name: 'docs-reader',
		description: '',
		provider: 'ollama',
		model: 'llama3',
		tools: 0,
		triggers: [],
		status: 'ok',
		problems: 0,
		updatedAt: '',
		startError: 'build: [mcp "docs"]: needs sign-in'
	});
	try {
		await render();
		const r = row('docs-reader')!;
		const badge = [...r.querySelectorAll('a')].find((a) => a.textContent?.trim() === 'Needs sign-in');
		expect(badge).toBeDefined();
		expect(badge!.getAttribute('href')).toBe('/agents/team/docs.yaml?block=capabilities.mcp');
		expect(r.textContent).not.toContain('Cannot start');
	} finally {
		agents.pop();
	}
});
