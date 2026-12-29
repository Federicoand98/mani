import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { goto } from '$app/navigation';
import { foldersApi } from '../api/client.ts';
import type { ActiveFolder } from '../api/types.ts';
import { reloadConsole } from '../folders.ts';
import { app } from '../state.svelte.ts';
import SwitchFolderDialog from './SwitchFolderDialog.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('../folders.ts', async (orig) => ({ ...(await orig<typeof import('../folders.ts')>()), reloadConsole: vi.fn() }));

const state: ActiveFolder = { path: '/w/a', home: '/u/mani', recent: [], schedules: 0, replying: 0 };
let component: ReturnType<typeof mount> | undefined;
beforeEach(() => {
	history.replaceState(null, '', '/');
	app.folders = null;
	vi.mocked(goto).mockResolvedValue(undefined);
	vi.spyOn(foldersApi, 'check').mockResolvedValue(state);
});
afterEach(async () => {
	if (component) await unmount(component);
	component = undefined;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	vi.mocked(goto).mockReset();
	vi.mocked(reloadConsole).mockReset();
});

const settle = async () => {
	await new Promise((r) => setTimeout(r, 20));
	flushSync();
};
async function show(path: string, over: Partial<ActiveFolder> = {}) {
	vi.spyOn(foldersApi, 'active').mockResolvedValue({ ...state, ...over });
	component = mount(SwitchFolderDialog, { target: document.body, props: { open: true, path } });
	await settle();
}
const dialog = () => document.querySelector('[role="dialog"]')!;
const submit = async () => {
	[...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Open')!.click();
	await settle();
};

it('says what stops before opening the folder, then starts the console again', async () => {
	await show('/w/b', { schedules: 2, replying: 1 });
	expect(dialog().querySelector('h2')?.textContent).toBe('Open b?');
	expect(dialog().textContent).toContain('2 scheduled agents stop here');
	expect(dialog().textContent).toContain('A reply is being written');

	const open = vi.spyOn(foldersApi, 'open').mockResolvedValue(state);
	await submit();
	expect(open).toHaveBeenCalledWith('/w/b');
	expect(reloadConsole).toHaveBeenCalledOnce();
});

it('does not open anything when the page keeps its unsaved changes', async () => {
	await show('/w/b');
	expect(dialog().textContent).toContain('No scheduled agent and no reply');
	history.replaceState(null, '', '/agents/agents/a.yaml'); // the editor cancelled goto('/')
	const open = vi.spyOn(foldersApi, 'open').mockResolvedValue(state);
	await submit();
	expect(open).not.toHaveBeenCalled();
	expect(reloadConsole).not.toHaveBeenCalled();
});

it('asks for a path, and shows why a folder does not open', async () => {
	await show('');
	const input = dialog().querySelector<HTMLInputElement>('#open-folder')!;
	input.value = ' /w/gone ';
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	const check = vi.mocked(foldersApi.check).mockRejectedValue(new Error('cannot open the folder'));
	await submit();
	expect(check).toHaveBeenCalledWith('/w/gone');
	expect(goto).not.toHaveBeenCalled(); // unsaved changes are still on screen
	expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('cannot open the folder');
	expect(reloadConsole).not.toHaveBeenCalled();
});

it('waits to know what stops, and says when mani did not answer', async () => {
	let fail!: (e: Error) => void;
	vi.spyOn(foldersApi, 'active').mockReturnValue(new Promise((_, no) => (fail = no)));
	component = mount(SwitchFolderDialog, { target: document.body, props: { open: true, path: '/w/b' } });
	await settle();
	const open = () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Open')!;
	expect(open().disabled).toBe(true);
	expect(dialog().textContent).not.toContain('No scheduled agent');

	fail(new Error('no answer'));
	await settle();
	expect(open().disabled).toBe(false);
	expect(dialog().textContent).toContain('mani did not say');
});
