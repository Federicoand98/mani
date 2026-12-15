import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { createRawSnippet, flushSync } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import AgentWorkbench from './AgentWorkbench.svelte';
import { ManifestState } from '../agents/editor.svelte.ts';
import { agentsApi, api } from '../api/client.ts';
import { app } from '../state.svelte.ts';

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

it('shows the manifest text in the YAML tab', () => {
	const st = mount();
	click(tab('YAML'));
	const panel = document.querySelector<HTMLElement>('[role="tabpanel"]:not([hidden]) pre');
	expect(panel?.textContent).toBe(st.text);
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
