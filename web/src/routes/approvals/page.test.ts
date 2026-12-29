import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import type { Approval } from '#lib/api/types.ts';
import { toasts } from '#lib/state.svelte.ts';

let approvals: Approval[] = [];
const { decide, list } = vi.hoisted(() => ({ decide: vi.fn(async (): Promise<null> => null), list: vi.fn() }));

vi.mock('#lib/api/client.ts', () => ({
	api: {},
	ApiError: class extends Error {},
	approvalsApi: { list, decide }
}));

let component: ReturnType<typeof createClassComponent> | undefined;
beforeEach(() => {
	vi.useFakeTimers({ toFake: ['Date'] });
	vi.setSystemTime(new Date('2026-12-14T10:00:00Z'));
	decide.mockReset();
	decide.mockImplementation(async () => null);
	list.mockReset();
	list.mockImplementation(async () => ({ approvals }));
	approvals = [
		{
			id: 'a1',
			agent: 'digest',
			path: 'sub dir/digest#1.yaml',
			runId: 'r-42',
			tool: 'bash',
			risk: 'execute',
			preview: 'rm -rf build',
			expires: '2026-12-14T10:04:30Z'
		},
		{ id: 'a2', agent: 'ghost', path: '', runId: 'r-7', tool: 'fetch', risk: 'network', preview: 'https://example.com', expires: '2026-12-14T10:30:00Z' }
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
	await tick();
	await tick();
	flushSync();
}

const card = (agent: string) =>
	[...document.querySelectorAll('section')].find((s) => s.querySelector('h2')?.textContent === agent) as HTMLElement;
const button = (el: HTMLElement, name: string) =>
	[...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === name) as HTMLButtonElement;

it('shows agent, run link, tool, risk, preview, countdown and Edit policy', async () => {
	await render();
	const c = card('digest');
	expect(c.textContent).toContain('bash');
	expect(c.textContent).toContain('Execute');
	expect(c.querySelector('pre')?.textContent).toBe('rm -rf build');
	expect(c.textContent).toContain('4m 30s');
	const links = [...c.querySelectorAll('a')].map((a) => a.getAttribute('href'));
	expect(links).toContain('/runs/r-42');
	expect(links).toContain('/agents/sub%20dir/digest%231.yaml?block=policy');
});

it('says who acts below the agent of the run', async () => {
	Object.assign(approvals[0], { acting: 'helper', caller: 'digest' });
	Object.assign(approvals[1], { caller: 'ghost' });
	await render();
	const text = (agent: string) => card(agent).textContent!.replace(/\s+/g, ' ');
	expect(text('digest')).toContain('helper, called by digest, asks to use bash');
	expect(text('ghost')).toContain('A subagent of ghost asks to use fetch');
});

it('has no Edit policy link when the manifest is unknown', async () => {
	await render();
	const links = [...card('ghost').querySelectorAll('a')].map((a) => a.getAttribute('href'));
	expect(links).toEqual(['/runs/r-7']);
});

it('sends Allow and Deny for that request only', async () => {
	await render();
	button(card('digest'), 'Allow').click();
	await tick();
	expect(decide).toHaveBeenCalledWith('a1', 'allow');
	await vi.waitFor(() => expect(button(card('ghost'), 'Deny').disabled).toBe(false));
	button(card('ghost'), 'Deny').click();
	await tick();
	expect(decide).toHaveBeenCalledWith('a2', 'deny');
});

it('says so when nothing is waiting', async () => {
	approvals = [];
	await render();
	expect(document.body.textContent).toContain('Nothing is waiting for you');
});

it('disables Allow and Deny once the request has expired', async () => {
	approvals[0].expires = '2026-12-14T09:59:00Z';
	await render();
	const c = card('digest');
	expect(c.textContent).toContain('Expired');
	expect(c.querySelector('.bad')?.textContent).toBe('Expired');
	expect(button(c, 'Allow').disabled).toBe(true);
	expect(button(c, 'Deny').disabled).toBe(true);
	expect(button(card('ghost'), 'Allow').disabled).toBe(false);
});

it('turns a 409 into a toast and reloads the list', async () => {
	decide.mockImplementationOnce(async () => {
		throw new Error('the request is no longer waiting: decided or expired');
	});
	await render();
	const before = list.mock.calls.length;
	button(card('digest'), 'Allow').click();
	await vi.waitFor(() => expect(toasts.map((t) => t.text)).toContain('the request is no longer waiting: decided or expired'));
	await vi.waitFor(() => expect(list.mock.calls.length).toBeGreaterThan(before));
});
