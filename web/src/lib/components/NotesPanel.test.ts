import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import NotesPanel from './NotesPanel.svelte';
import { ApiError, notesApi } from '../api/client.ts';
import type { NoteFile, NotesList } from '../api/types.ts';

const PATH = 'agents/watch.yaml';
let disk: Record<string, string>;
let dirty: boolean;
let component: Record<string, unknown> | undefined;

const fileOf = (name: string): NoteFile => ({ name, text: disk[name], version: 'v:' + disk[name] });
const listing = (more: Partial<NotesList> = {}): NotesList => {
	const files = Object.entries(disk).map(([name, text]) => ({ name, size: text.length }));
	return {
		enabled: true, folder: 'notes/watch', files, bytes: files.reduce((n, f) => n + f.size, 0),
		maxBytes: 1 << 20, maxFiles: 100, maxFileBytes: 32 << 10, maxIndexBytes: 8 << 10, ...more
	};
};

beforeEach(() => {
	disk = { 'NOTES.md': 'the index', 'disk.md': 'is full' };
	dirty = false;
	vi.spyOn(notesApi, 'list').mockImplementation(async () => listing());
	vi.spyOn(notesApi, 'get').mockImplementation(async (_, name) => fileOf(name));
	vi.spyOn(notesApi, 'save').mockImplementation(async (_, name, body) => {
		if (!body.force && body.version !== fileOf(name).version) throw new ApiError(409, 'the note changed');
		disk[name] = body.text;
		return fileOf(name);
	});
	vi.spyOn(notesApi, 'remove').mockImplementation(async (_, name) => (delete disk[name], null));
});

afterEach(() => {
	if (component) void unmount(component);
	component = undefined;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 3; i++) await new Promise((resolve) => setTimeout(resolve));
	flushSync();
}

async function show() {
	component = mount(NotesPanel, {
		target: document.body,
		props: { path: PATH, get dirty() { return dirty; }, set dirty(v: boolean) { dirty = v; } }
	});
	await settle();
}

const button = (text: string) => [...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === text);
/** The button of a file may also show its size. */
const file = (name: string) => [...document.querySelectorAll('button')].find((b) => b.textContent?.trim().startsWith(name));
const editor = () => document.querySelector<HTMLTextAreaElement>('textarea#note-text');
const alert = () => document.querySelector('[role="alert"]')?.textContent ?? '';

async function click(found: HTMLButtonElement | undefined) {
	expect(found).toBeDefined();
	found!.click();
	await settle();
}

async function open(name: string, type?: string) {
	await click(file(name));
	expect(document.querySelector('label[for="note-text"]')?.textContent?.trim()).toBe('Note text');
	if (type === undefined) return;
	editor()!.value = type;
	editor()!.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

it('lists the files with the space used, and saves an edit with the version it read', async () => {
	await show();
	expect(notesApi.list).toHaveBeenCalledWith(PATH);
	expect(file('disk.md')).toBeDefined();
	expect(document.body.textContent).toMatch(/\b2\b.*\b100\b/s); // files, of the most there can be
	await open('NOTES.md');
	expect(editor()!.value).toBe('the index');
	expect(dirty).toBe(false);

	for (const [text, version] of [['first', 'v:the index'], ['second', 'v:first']]) {
		await open('NOTES.md', text);
		expect(dirty).toBe(true);
		await click(button('Save note'));
		expect(notesApi.save).toHaveBeenLastCalledWith(PATH, 'NOTES.md', expect.objectContaining({ text, version }));
		expect(dirty).toBe(false);
	}
	expect(disk['NOTES.md']).toBe('second');
});

it.each([
	['Reload, drop my changes', 'by the agent'],
	['Overwrite with mine', 'mine']
])('a note changed meanwhile is not overwritten: %s', async (choice, want) => {
	await show();
	await open('NOTES.md', 'mine');
	disk['NOTES.md'] = 'by the agent';
	await click(button('Save note'));
	expect(document.querySelector('[role="alert"]')).not.toBeNull();
	expect(editor()!.value).toBe('mine');
	expect(disk['NOTES.md']).toBe('by the agent');

	await click(button(choice));
	expect(editor()!.value).toBe(want);
	expect(disk['NOTES.md']).toBe(want);
	expect(dirty).toBe(false);
	expect(document.querySelector('[role="alert"]')).toBeNull();
});

it('a clean editor follows the disk, and text typed while it is read stays', async () => {
	vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
	try {
		await show();
		await open('NOTES.md');
		disk['NOTES.md'] = 'by the agent';
		vi.advanceTimersByTime(3000);
		await settle();
		expect(editor()!.value).toBe('by the agent');

		let answer = (_: NoteFile) => {};
		vi.mocked(notesApi.get).mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
		vi.advanceTimersByTime(3000);
		await settle();
		editor()!.value = 'typing';
		editor()!.dispatchEvent(new Event('input', { bubbles: true }));
		disk['NOTES.md'] = 'again';
		answer(fileOf('NOTES.md'));
		await settle();
		expect(editor()!.value).toBe('typing');

		// Notes turned off meanwhile: the text can only be copied.
		vi.mocked(notesApi.list).mockResolvedValue(listing({ enabled: false, files: [] }));
		vi.advanceTimersByTime(3000);
		await settle();
		expect(button('Save note')).toBeUndefined();
		await click(button('Discard my text'));
		expect(editor()).toBeNull();
		expect(dirty).toBe(false);
	} finally {
		vi.useRealTimers();
	}
});

it('a note deleted meanwhile keeps the text on screen until it is discarded', async () => {
	await show();
	await open('disk.md', 'mine');
	vi.mocked(notesApi.save).mockRejectedValueOnce(new ApiError(404, 'gone'));
	delete disk['disk.md'];
	await click(button('Save note'));
	expect(alert()).toContain('was deleted');
	expect(editor()!.value).toBe('mine');
	await click(button('Discard my text'));
	expect(editor()).toBeNull();
	expect(dirty).toBe(false);
});

it('deletes a note only after the confirmation', async () => {
	await show();
	await open('disk.md');
	await click(button('Delete note'));
	await click(button('Cancel'));
	expect(notesApi.remove).not.toHaveBeenCalled();
	await click(button('Delete note'));
	await click(button('Delete'));
	expect(notesApi.remove).toHaveBeenCalledWith(PATH, 'disk.md');
	expect(file('disk.md')).toBeUndefined();
	expect(editor()).toBeNull();
	expect(file('NOTES.md')).toBeDefined();
});

it.each([
	['No notes yet', { files: [], bytes: 0 }],
	['Notes are off', { enabled: false, files: [], bytes: 0 }]
])('explains itself: %s', async (heading, more) => {
	vi.mocked(notesApi.list).mockResolvedValue(listing(more));
	await show();
	expect([...document.querySelectorAll('h1, h2, h3')].map((h) => h.textContent?.trim())).toContain(heading);
});

it('says why the folder is refused', async () => {
	vi.mocked(notesApi.list).mockRejectedValue(new ApiError(400, '"../out" is outside the working directory'));
	await show();
	expect(alert()).toContain('"../out" is outside the working directory');
});
