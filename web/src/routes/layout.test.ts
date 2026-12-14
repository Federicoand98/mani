import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { createRawSnippet, flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import { app, loadApprovals } from '#lib/state.svelte.ts';

vi.mock('$app/state', () => ({ page: { url: new URL('http://127.0.0.1/') } }));
vi.mock('#lib/state.svelte.ts', async (orig) => ({
	...(await orig<typeof import('#lib/state.svelte.ts')>()),
	checkHealth: vi.fn(),
	loadProviders: vi.fn(),
	loadApprovals: vi.fn()
}));

let component: ReturnType<typeof createClassComponent> | undefined;
let visibility: DocumentVisibilityState = 'visible';
beforeEach(() => {
	vi.useFakeTimers();
	visibility = 'visible';
	vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility);
	app.connection = 'ok';
	app.approvals = 0;
});
afterEach(() => {
	component?.$destroy();
	component = undefined;
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
	vi.mocked(loadApprovals).mockClear();
});

async function render() {
	const Layout = (await import('./+layout.svelte')).default;
	const children = createRawSnippet(() => ({ render: () => '<p>page</p>' }));
	component = createClassComponent({ component: Layout, target: document.body, props: { children } });
	await tick();
	flushSync();
}

const approvalsLink = () => document.querySelector('a[href="/approvals"]') as HTMLAnchorElement;

it('shows the number waiting on Approvals, and nothing at zero (M6-10)', async () => {
	await render();
	expect(approvalsLink().querySelector('.count')).toBeNull();

	app.approvals = 2;
	flushSync();
	expect(approvalsLink().querySelector('.count')?.textContent).toBe('2');
	expect(approvalsLink().textContent).toContain('2 waiting');
});

it('polls the approvals every 3 s, only while the tab is visible and mani answers', async () => {
	await render();
	const calls = () => vi.mocked(loadApprovals).mock.calls.length;
	const start = calls();

	vi.advanceTimersByTime(3000);
	expect(calls()).toBe(start + 1);

	visibility = 'hidden';
	vi.advanceTimersByTime(6000);
	expect(calls()).toBe(start + 1);

	visibility = 'visible';
	document.dispatchEvent(new Event('visibilitychange'));
	expect(calls()).toBe(start + 2);

	app.connection = 'offline';
	flushSync();
	vi.advanceTimersByTime(6000);
	expect(calls()).toBe(start + 2);
});
