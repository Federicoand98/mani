import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest';
import { createRawSnippet, flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import { foldersApi } from '#lib/api/client.ts';
import { app, loadApprovals, loadFolders } from '#lib/state.svelte.ts';

vi.mock('$app/state', () => ({ page: { url: new URL('http://127.0.0.1/') } }));
vi.mock('#lib/state.svelte.ts', async (orig) => ({
	...(await orig<typeof import('#lib/state.svelte.ts')>()),
	checkHealth: vi.fn(),
	loadProviders: vi.fn(),
	loadApprovals: vi.fn(),
	loadFolders: vi.fn()
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

// The first import compiles the page and its components: on a busy machine that
// alone can outlast a test's 5 s, so it has its own, longer timeout.
let Layout: typeof import('./+layout.svelte').default;
beforeAll(async () => {
	Layout = (await import('./+layout.svelte')).default;
}, 30_000);

let component: ReturnType<typeof createClassComponent> | undefined;
let visibility: DocumentVisibilityState = 'visible';
beforeEach(() => {
	vi.useFakeTimers();
	visibility = 'visible';
	vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility);
	app.connection = 'ok';
	app.approvals = 0;
	app.health = null;
	Object.assign(app, { folder: '', moved: false, folders: null });
	localStorage.clear();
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

it('the version in the footer reopens What\'s new on the section in use (M8-20)', async () => {
	vi.useRealTimers();
	localStorage.setItem('mani.whatsnew.seen', 'dev');
	app.health = { version: 'dev', dir: '/w' };
	await render();
	expect(document.querySelector('[role="dialog"]')).toBeNull();

	const btn = [...document.querySelectorAll('button')].find((b) => b.textContent?.includes('mani dev'))!;
	expect(btn).toBeDefined();
	btn.click();
	for (let i = 0; i < 4; i++) await tick();
	flushSync();
	await new Promise((r) => setTimeout(r, 20));
	flushSync();
	const dialog = document.querySelector('[role="dialog"]');
	expect([...dialog!.querySelectorAll('h3')].map((h) => h.textContent?.trim())).toEqual(['Unreleased']);
});

it('shows the active folder, and once the one mani was started from (M8.5-17)', async () => {
	app.folder = '/u/mani';
	app.folders = { path: '/u/mani', home: '/u/mani', recent: [], schedules: 0, replying: 0, found: { path: '/w/old', agents: 2, conversations: 1 } };
	await render();
	expect(document.querySelector('[aria-label="Active folder: Home"]')).not.toBeNull();
	const notice = document.querySelector('.banner[role="status"]')!;
	expect(notice.textContent).toContain('2 agents and 1 conversation');
	expect(notice.textContent).toContain('/w/old');

	const dismiss = vi.spyOn(foldersApi, 'dismiss').mockResolvedValue(null);
	vi.mocked(loadFolders).mockClear();
	[...notice.querySelectorAll('button')].find((b) => b.textContent === 'Dismiss')!.click();
	await vi.advanceTimersByTimeAsync(0);
	expect(dismiss).toHaveBeenCalledOnce();
	expect(loadFolders).toHaveBeenCalledOnce(); // mani says whether it is gone
});

it('a page left on another folder says so and offers a reload', async () => {
	app.folder = '/w/a';
	app.moved = true;
	await render();
	const alert = document.querySelector('.banner[role="alert"]')!;
	expect(alert.textContent).toContain('mani moved to another folder');
	expect(alert.querySelector('button')?.textContent).toBe('Reload');
});
