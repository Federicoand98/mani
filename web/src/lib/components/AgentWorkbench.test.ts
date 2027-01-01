import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { createRawSnippet, flushSync } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import AgentWorkbench from './AgentWorkbench.svelte';
import { ManifestState } from '../agents/editor.svelte.ts';
import { agentsApi, api } from '../api/client.ts';
import { app } from '../state.svelte.ts';
import { m } from '../messages/en.ts';

// A fake CodeMirror view: records what the panel asks of it, and the onChange it was given.
const cm = vi.hoisted(() => {
	const state = {
		onChange: undefined as ((text: string) => void) | undefined,
		view: { setText: vi.fn(), setProblems: vi.fn(), gotoLine: vi.fn(), destroy: vi.fn() },
		createYamlView: vi.fn()
	};
	state.createYamlView.mockImplementation((_parent: HTMLElement, _text: string, onChange: (text: string) => void) => {
		state.onChange = onChange;
		return state.view;
	});
	return state;
});
vi.mock('../agents/cm.ts', () => ({ createYamlView: cm.createYamlView }));

// jsdom has no ResizeObserver; ResizablePanels only needs it to exist.
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;

// No timer, no network: check() resolves at once with no problems.
class Draft extends ManifestState {
	override scheduleCheck() {}
	override async check() {
		this.problems = [];
		this.checkError = '';
	}
}

const text = `identity:
  name: helper
  provider: local
  model: small
  prompt: Help.
`;

let component: ReturnType<typeof createClassComponent> | undefined;
const onprimary = vi.fn();

function mount(props: Record<string, unknown> = {}) {
	const st = new Draft('agents/helper.yaml', text);
	component = createClassComponent({
		component: AgentWorkbench,
		target: document.body,
		props: { st, title: 'New agent', primary: 'Create agent', onprimary, path: 'agents/helper.yaml', folder: '/work', ...props }
	});
	flushSync();
	return st;
}

function button(label: string) {
	const found = [...document.querySelectorAll<HTMLButtonElement>('button')].find((item) => item.textContent?.trim() === label);
	if (!found) throw new Error(`Missing button ${label}`);
	return found;
}

function tabs(list?: string) {
	const root = list ? document.querySelector(`[role="tablist"][aria-label="${list}"]`) : document;
	if (!root) throw new Error(`Missing tablist ${list}`);
	return [...root.querySelectorAll<HTMLElement>('[role="tab"]')];
}

function tab(label: string, list?: string) {
	const found = tabs(list).find((item) => item.textContent?.trim() === label);
	if (!found) throw new Error(`Missing tab ${label}`);
	return found;
}

function click(element: HTMLElement) {
	element.click();
	flushSync();
}

beforeEach(() => {
	app.providersLoaded = true;
	app.providers = [{ name: 'local', label: 'Local', enabled: true, local: true, auth: 'none', baseUrl: '', custom: false }];
	vi.spyOn(api, 'models').mockResolvedValue({ models: ['small', 'large'] });
	vi.spyOn(agentsApi, 'check').mockResolvedValue({ problems: [] } as never);
	onprimary.mockClear();
	cm.createYamlView.mockClear();
	for (const fn of Object.values(cm.view)) fn.mockClear();
	cm.onChange = undefined;
});

afterEach(() => {
	component?.$destroy();
	component = undefined;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

it('renders the title and primary label and calls onprimary on click', () => {
	mount();
	expect(document.querySelector('h1')?.textContent?.trim()).toBe('New agent');
	expect(tabs('Agent settings').some((item) => item.textContent?.trim() === 'Notes')).toBe(false); // there is no saved agent yet
	click(button('Create agent'));
	expect(onprimary).toHaveBeenCalledTimes(1);
});

it('shows Saving… on a disabled primary button while busy', () => {
	mount({ busy: true });
	const saving = button('Saving…');
	expect(saving.disabled).toBe(true);
	expect([...document.querySelectorAll('button')].some((item) => item.textContent?.trim() === 'Create agent')).toBe(false);
});

it('has no File tab in Advanced without a file snippet', () => {
	mount({ primary: 'Save' });
	expect(document.querySelector('[role="tablist"][aria-label="Agent settings"]')).not.toBeNull();
	click(button('Advanced options'));
	const labels = tabs('Advanced options').map((item) => item.textContent?.trim());
	expect(labels).toEqual(expect.arrayContaining(['Output', 'Limits', 'Run', 'Records']));
	expect(labels).not.toContain('File');
	expect(tabs().some((item) => item.textContent?.trim() === 'File')).toBe(false);
});

it('shows a File tab that renders the file snippet', () => {
	const file = createRawSnippet(() => ({ render: () => '<p data-testid="file-section">Destination folder</p>' }));
	mount({ file });
	click(button('Advanced options'));
	expect(document.querySelector('[data-testid="file-section"]')).toBeNull();
	click(tab('File', 'Advanced options'));
	expect(tab('File', 'Advanced options').getAttribute('aria-selected')).toBe('true');
	expect(document.querySelector('[data-testid="file-section"]')?.textContent).toBe('Destination folder');
});

it('opens on the Advanced tablist when the initial section is advanced', () => {
	mount({ section: 'run' });
	expect(document.querySelector('[role="tablist"][aria-label="Advanced options"]')).not.toBeNull();
	expect(document.querySelector('[role="tablist"][aria-label="Agent settings"]')).toBeNull();
	expect(tab('Run', 'Advanced options').getAttribute('aria-selected')).toBe('true');
});

it('shows blockers, disables the primary button and validated() returns null', async () => {
	const st = mount({ blockers: ['Pick a provider.'] });
	const check = vi.spyOn(st, 'check');
	expect(document.body.textContent).toContain('Pick a provider.');
	expect(button('Create agent').disabled).toBe(true);
	expect(await component!.validated()).toBeNull();
	expect(check).not.toHaveBeenCalled();
});

async function openYaml() {
	click(tab('YAML'));
	await vi.dynamicImportSettled();
	flushSync();
}

it('mounts the YAML panel with the manifest text and keeps it in sync both ways', async () => {
	const st = mount();
	await openYaml();
	expect(document.querySelector('#yaml-preview pre')).toBeNull();
	expect(cm.createYamlView).toHaveBeenCalledTimes(1);
	expect(cm.createYamlView.mock.calls[0][1]).toBe(st.text);
	const typed = text.replace('prompt: Help.', 'prompt: Help more.');
	cm.onChange!(typed);
	flushSync();
	expect(st.text).toBe(typed);
	st.set(['identity', 'model'], 'large');
	flushSync();
	expect(cm.view.setText).toHaveBeenLastCalledWith(st.text);
	expect(st.text).toContain('model: large');
});

it('loads the YAML panel only when the YAML tab is first opened and keeps it after switching back', async () => {
	mount();
	await vi.dynamicImportSettled();
	flushSync();
	expect(cm.createYamlView).not.toHaveBeenCalled();
	await openYaml();
	expect(cm.createYamlView).toHaveBeenCalledTimes(1);
	click(tab('Try agent'));
	await vi.dynamicImportSettled();
	flushSync();
	expect(cm.view.destroy).not.toHaveBeenCalled();
	expect(document.querySelector('#yaml-preview')?.hasAttribute('hidden')).toBe(true);
	await openYaml();
	expect(cm.createYamlView).toHaveBeenCalledTimes(1);
});

it('a problem button goes to its line while the YAML tab is open, and fixes the section otherwise', async () => {
	const st = mount();
	st.problems = [{ path: 'identity.model', line: 3, message: 'bad' }];
	flushSync();
	expect(button('Fix')).toBeTruthy();
	await openYaml();
	click(button('Go to line'));
	expect(cm.view.gotoLine).toHaveBeenCalledWith(3);
	click(tab('Try agent'));
	expect(button('Fix')).toBeTruthy();
	expect([...document.querySelectorAll('button')].some((item) => item.textContent?.trim() === 'Go to line')).toBe(false);
});

it('shows the no-parse banner when the YAML does not parse, and Edit as YAML opens the YAML tab', async () => {
	const st = mount();
	st.setText('identity: [\n');
	flushSync();
	expect(st.parses).toBe(false);
	expect(document.body.textContent).toContain(m.editor.noParse);
	expect(tab('YAML').getAttribute('aria-selected')).toBe('false');
	click(button(m.editor.editAsYaml));
	expect(tab('YAML').getAttribute('aria-selected')).toBe('true');
	await vi.dynamicImportSettled();
	flushSync();
	expect(cm.createYamlView).toHaveBeenCalledTimes(1);
});

it('validated() returns the snapshot for a valid manifest', async () => {
	const st = mount();
	const check = vi.spyOn(st, 'check');
	expect(await component!.validated()).toEqual({ text: st.text, destination: 'agents/helper.yaml', folder: '/work' });
	expect(check).toHaveBeenCalled();
});

it('Fix on a file problem shows the agent settings when there is no File section', () => {
	const st = mount();
	st.problems = [{ path: '', line: 1, message: 'The file is broken.' }];
	flushSync();
	click(button('Fix'));
	const tablist = document.querySelector('[role="tablist"][aria-label="Agent settings"]');
	expect(tablist?.querySelector('[aria-selected="true"]')?.textContent?.trim()).toBe('Agent');
});

it('a problem in YAML that does not parse goes to its line, once CodeMirror has loaded', async () => {
	const st = mount();
	st.setText('identity: [\n');
	st.problems = [{ path: '', line: 2, message: 'unexpected end' }];
	flushSync();
	click(button('Go to line'));
	expect(tab('YAML').getAttribute('aria-selected')).toBe('true');
	expect(document.querySelector('.panes')?.getAttribute('data-mobile')).toBe('try');
	await vi.dynamicImportSettled();
	flushSync();
	expect(cm.view.gotoLine).toHaveBeenCalledWith(2);
});

it('starts a trial as an edit of its file, so a cycle through it is seen', async () => {
	const draft = vi.spyOn(agentsApi, 'draft').mockRejectedValue(new Error('stop here'));
	mount();
	click(button('Start trial'));
	await vi.waitFor(() => expect(draft).toHaveBeenCalledWith(text, '/work', 'agents/helper.yaml'));
});
