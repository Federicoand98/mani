import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { baseName, folderName } from './folders.ts';
import { setPageFolder } from './api/client.ts';
import { ChatSocket } from './chat/socket.ts';
import { app, checkHealth, loadApprovals, loadProviders } from './state.svelte.ts';

const answer = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });
const fetched = vi.fn<typeof fetch>();
beforeEach(() => {
	vi.stubGlobal('fetch', fetched);
	Object.assign(app, { connection: 'checking', health: null, folder: '', moved: false });
});
afterEach(() => {
	fetched.mockReset();
	vi.unstubAllGlobals();
	setPageFolder('');
});

it('names a folder by its last segment, and Home by its name', () => {
	expect(baseName('/home/ann/work')).toBe('work');
	expect(baseName('C:\\Users\\ann\\work\\')).toBe('work');
	expect(baseName('/')).toBe('/');
	expect(folderName('/home/ann/mani', '/home/ann/mani')).toBe('Home');
	expect(folderName('/x/mani', '/home/ann/mani')).toBe('mani');
	expect(folderName('/x/mani')).toBe('mani');
});

it('every request after the first health says which folder the page shows', async () => {
	fetched.mockImplementation(async () => answer(200, { version: 'dev', dir: '/w/è a', approvals: [] }));
	await checkHealth();
	await loadApprovals();
	const headers = (i: number) => fetched.mock.calls[i][1]!.headers as Record<string, string>;
	expect(headers(0)['X-Mani-Folder']).toBeUndefined();
	expect(headers(1)['X-Mani-Folder']).toBe(encodeURIComponent('/w/è a'));
});

it('a page of another folder is moved, not offline, until mani is back on its folder', async () => {
	let dir = '/a';
	fetched.mockImplementation(async (url) =>
		String(url).endsWith('/health') ? answer(200, { version: 'dev', dir }) : dir === '/a' ? answer(200, { providers: [], approvals: [] }) : answer(412, { error: 'moved' })
	);
	await checkHealth();
	expect(app.moved).toBe(false);

	dir = '/b';
	await loadApprovals(); // the 3 s poll notices before the next health
	expect(app.moved).toBe(true);
	await loadProviders();
	expect(app.connection).toBe('ok');
	await checkHealth();
	expect([app.moved, app.folder]).toEqual([true, '/a']);

	dir = '/a';
	await checkHealth();
	expect(app.moved).toBe(false);
});

it('a socket names the folder of its page too', () => {
	const opened: string[] = [];
	vi.stubGlobal('WebSocket', class { constructor(url: string) { opened.push(url); } close() {} });
	setPageFolder('/w/a b');
	new ChatSocket('c1', () => {}, () => {}).close();
	expect(opened[0]).toMatch(/\/api\/conversations\/c1\/ws\?folder=%2Fw%2Fa%20b$/);
});
