import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync, tick } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import { agentsApi, api, ApiError } from '#lib/api/client.ts';
import { app } from '#lib/state.svelte.ts';

// Editing a saved agent uses the creation workbench (M6.5-7, M6.5-8, M3-6).

const PATH = 'agents/helper.yaml';
const text = `# kept
identity:
  name: helper
  provider: local
  model: small
  prompt: Help.
`;

const nav = vi.hoisted(() => ({
	page: { params: { path: '' } as Record<string, string>, url: new URL('http://127.0.0.1/') },
	beforeNavigate: vi.fn(),
	goto: vi.fn()
}));
vi.mock('$app/state', () => ({ page: nav.page }));
vi.mock('$app/navigation', () => ({ beforeNavigate: nav.beforeNavigate, goto: nav.goto }));

// CodeMirror is not under test: a fake view.
vi.mock('#lib/agents/cm.ts', () => ({
	createYamlView: vi.fn(() => ({ setText: vi.fn(), setProblems: vi.fn(), gotoLine: vi.fn(), destroy: vi.fn() }))
}));

// jsdom has no ResizeObserver; ResizablePanels only needs it to exist.
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;

let component: ReturnType<typeof createClassComponent> | undefined;

beforeEach(() => {
	app.providersLoaded = true;
	app.providers = [{ name: 'local', label: 'Local', enabled: true, local: true, auth: 'none', baseUrl: '', custom: false }];
	vi.spyOn(api, 'models').mockResolvedValue({ models: ['small', 'large'] });
	vi.spyOn(agentsApi, 'get').mockResolvedValue({ path: PATH, text, version: 'v1', problems: [] });
	vi.spyOn(agentsApi, 'save').mockImplementation(async (path, body) => ({ path, text: body.text, version: 'v2', problems: [] }));
	vi.spyOn(agentsApi, 'check').mockResolvedValue({ problems: [] });
});

afterEach(() => {
	component?.$destroy();
	component = undefined;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	nav.beforeNavigate.mockClear();
});

async function render(query = '') {
	nav.page.params = { path: PATH };
	nav.page.url = new URL(`http://127.0.0.1/agents/${PATH}${query}`);
	const Page = (await import('./+page.svelte')).default;
	component = createClassComponent({ component: Page, target: document.body });
	for (let i = 0; i < 4; i++) await tick();
	flushSync();
}

function tabs(list?: string) {
	const root = list ? document.querySelector(`[role="tablist"][aria-label="${list}"]`) : document;
	if (!root) throw new Error(`Missing tablist ${list}`);
	return [...root.querySelectorAll<HTMLElement>('[role="tab"]')];
}
const labels = (list?: string) => tabs(list).map((t) => t.textContent?.trim());
const selected = (list: string) => tabs(list).find((t) => t.getAttribute('aria-selected') === 'true')?.textContent?.trim();

function button(label: string) {
	const found = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === label);
	if (!found) throw new Error(`Missing button ${label}`);
	return found;
}

function click(el: HTMLElement) {
	el.click();
	flushSync();
}

/** Types in the Description field of the Agent tab, then waits for the check to settle. */
async function editDescription(value = 'changed') {
	const input = document.querySelector<HTMLInputElement>('#f-desc');
	if (!input) throw new Error('Missing #f-desc');
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	await vi.waitFor(() => expect(agentsApi.check).toHaveBeenCalled());
	for (let i = 0; i < 4; i++) await tick();
	flushSync();
}

it('shows the workbench: name as title, main tabs, Advanced without File, Try in chat, Try agent and YAML on the right', async () => {
	await render();
	expect(document.querySelector('h1')?.textContent?.trim()).toBe('helper');
	expect(labels('Agent settings')).toEqual(['Agent', 'Tools', 'Policy', 'Context', 'Notes']);
	expect(selected('Agent settings')).toBe('Agent');
	click(button('Advanced options'));
	expect(labels('Advanced options')).toEqual(['Output', 'Limits', 'Run', 'Records']);
	expect(labels()).not.toContain('File');
	const chat = [...document.querySelectorAll('a')].find((a) => a.textContent?.trim() === 'Try in chat');
	expect(chat?.getAttribute('href')).toBe(`/chat?agent=${encodeURIComponent(PATH)}`);
	expect(labels('Preview mode')).toEqual(['Try agent', 'YAML']);
});

it('Save is disabled while clean, enabled after an edit, and saves with the loaded version', async () => {
	await render();
	expect(button('Save').disabled).toBe(true);
	expect(document.body.textContent).not.toContain('Unsaved changes');
	await editDescription('changed');
	expect(document.body.textContent).toContain('Unsaved changes');
	await vi.waitFor(() => expect(button('Save').disabled).toBe(false));
	click(button('Save'));
	await vi.waitFor(() => expect(agentsApi.save).toHaveBeenCalledTimes(1));
	expect(agentsApi.save).toHaveBeenCalledWith(PATH, { text: expect.stringContaining('description: changed'), version: 'v1', force: false });
	// The workbench header is the one in use: the old block nav is gone.
	expect(document.querySelector('nav.blocks')).toBeNull();
});

it('Save stays enabled when the edited file has problems: saving it is allowed', async () => {
	vi.mocked(agentsApi.check).mockResolvedValue({ problems: [{ path: 'identity.model', line: 5, message: 'unknown model' }] });
	await render();
	await editDescription('with problems');
	await vi.waitFor(() => expect(document.body.textContent).toContain('unknown model'));
	expect(tabs('Agent settings').length).toBe(5);
	await vi.waitFor(() => expect(button('Save').disabled).toBe(false));
	click(button('Save'));
	await vi.waitFor(() => expect(agentsApi.save).toHaveBeenCalledWith(PATH, expect.objectContaining({ version: 'v1', force: false })));
});

it('Ctrl+S saves when there are changes', async () => {
	await render();
	expect(tabs('Agent settings').length).toBe(5);
	await editDescription('by keyboard');
	window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true, cancelable: true }));
	await vi.waitFor(() => expect(agentsApi.save).toHaveBeenCalledWith(PATH, expect.objectContaining({ text: expect.stringContaining('description: by keyboard'), version: 'v1', force: false })));
});

it('Ctrl+S does nothing while clean', async () => {
	await render();
	window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true, cancelable: true }));
	for (let i = 0; i < 4; i++) await tick();
	expect(agentsApi.save).not.toHaveBeenCalled();
});

it('leaving asks first only with unsaved changes', async () => {
	const ask = vi.spyOn(window, 'confirm').mockReturnValue(false);
	await render();
	const guard = nav.beforeNavigate.mock.calls[0][0] as (n: { cancel(): void }) => void;
	const clean = vi.fn();
	guard({ cancel: clean });
	expect(ask).not.toHaveBeenCalled();
	expect(clean).not.toHaveBeenCalled();
	await editDescription('leaving');
	const dirty = vi.fn();
	guard({ cancel: dirty });
	expect(ask).toHaveBeenCalledWith('Leave without saving your changes?');
	expect(dirty).toHaveBeenCalled();
});

it.each([
	['?block=run', 'Advanced options', 'Run'],
	['?block=limits', 'Advanced options', 'Limits'],
	['?block=observability', 'Advanced options', 'Records'],
	['?block=output', 'Advanced options', 'Output'],
	['?block=policy', 'Agent settings', 'Policy'],
	['?block=capabilities', 'Agent settings', 'Tools'],
	['?block=context', 'Agent settings', 'Context'],
	['?block=identity', 'Agent settings', 'Agent'],
	['?block=nope', 'Agent settings', 'Agent'],
	['', 'Agent settings', 'Agent']
])('%s opens the %s tab %s', async (query, list, tab) => {
	await render(query);
	expect(selected(list)).toBe(tab);
});

it('a save over a file changed on disk is refused, and Overwrite with mine forces it', async () => {
	vi.mocked(agentsApi.save).mockRejectedValueOnce(new ApiError(409, 'version mismatch'));
	await render();
	expect(tabs('Agent settings').length).toBe(5);
	await editDescription('mine');
	await vi.waitFor(() => expect(button('Save').disabled).toBe(false));
	click(button('Save'));
	await vi.waitFor(() => {
		const alert = [...document.querySelectorAll('[role="alert"]')].find((a) => a.textContent?.includes('Not saved: the file changed on disk'));
		expect(alert).toBeTruthy();
	});
	expect(button('Reload, drop my changes')).toBeTruthy();
	click(button('Overwrite with mine'));
	await vi.waitFor(() => expect(agentsApi.save).toHaveBeenLastCalledWith(PATH, expect.objectContaining({ text: expect.stringContaining('description: mine'), version: 'v1', force: true })));
});

it('an agent that cannot be loaded says so and links back to the list', async () => {
	vi.mocked(agentsApi.get).mockRejectedValue(new ApiError(404, 'not found'));
	await render();
	expect(document.body.textContent).toContain('This agent does not exist any more');
	const back = [...document.querySelectorAll('a')].find((a) => a.textContent?.trim() === 'Back to agents');
	expect(back?.getAttribute('href')).toBe('/agents');
});
