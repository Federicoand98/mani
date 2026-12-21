import { afterEach, beforeEach, expect, it } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import WhatsNewDialog from './WhatsNewDialog.svelte';

// The click outside is not covered here: bits-ui's interact-outside does not
// fire from synthetic pointer events in jsdom. Close button and Escape are.

const SEEN = 'mani.whatsnew.seen';

const sections = [
	{ version: '0.3.0', body: 'Runs show **bold** news.' },
	{ version: '0.2.0', body: 'Older notes.' }
];

let component: ReturnType<typeof mount> | undefined;
beforeEach(() => localStorage.clear());
afterEach(async () => {
	if (component) await unmount(component);
	component = undefined;
	document.body.innerHTML = '';
	localStorage.clear();
});

async function settle() {
	for (let i = 0; i < 4; i++) await tick();
	flushSync();
	await new Promise((r) => setTimeout(r, 20));
	flushSync();
}

function button(text: string) {
	return [...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === text);
}

async function open(props: { sections?: typeof sections; version?: string } = {}) {
	component = mount(WhatsNewDialog, {
		target: document.body,
		props: { open: true, sections: props.sections ?? sections, version: props.version ?? '0.3.0' }
	});
	await settle();
}

const dialog = () => document.querySelector('[role="dialog"]');

it('renders the title and each section in order, with Markdown', async () => {
	await open();
	expect(dialog()?.textContent).toContain("What's new");
	expect([...document.querySelectorAll('h3')].map((h) => h.textContent?.trim())).toEqual(['0.3.0', '0.2.0']);
	expect(dialog()?.querySelector('strong')?.textContent).toBe('bold');
	expect(dialog()?.textContent).toContain('Older notes.');
	expect(button('Got it')).toBeDefined();
});

it('sanitizes the notes: no script, no event handler', async () => {
	await open({ sections: [{ version: '0.3.0', body: 'hi <script>window.pwned = 1</script> <img src="x" onerror="window.pwned = 1">' }] });
	expect(dialog()).not.toBeNull();
	expect(dialog()?.querySelector('script')).toBeNull();
	expect(dialog()?.querySelector('[onerror]')).toBeNull();
	expect(dialog()?.innerHTML).not.toContain('onerror');
});

it('does not record the version while it stays open', async () => {
	await open();
	expect(dialog()).not.toBeNull();
	expect(localStorage.getItem(SEEN)).toBeNull();
});

it('the close button records the version in use and closes', async () => {
	await open({ version: '0.3.0' });
	button('Got it')!.click();
	await settle();
	expect(localStorage.getItem(SEEN)).toBe('0.3.0');
	expect(dialog()).toBeNull();
});

it('Escape records the version in use and closes', async () => {
	await open({ version: 'v0.3.0' });
	expect(dialog()).not.toBeNull();
	(document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
	await settle();
	expect(localStorage.getItem(SEEN)).toBe('v0.3.0');
	expect(dialog()).toBeNull();
});

it('joins hard-wrapped lines instead of breaking them', async () => {
	await open({ sections: [{ version: '0.3.0', body: '- One item\n  wrapped here.' }] });
	expect(dialog()?.querySelector('li br')).toBeNull();
	expect(dialog()?.querySelector('li')?.textContent).toContain('One item');
});

it('links the full CHANGELOG in a new tab', async () => {
	await open();
	const a = dialog()?.querySelector('a') as HTMLAnchorElement;
	expect(a.textContent).toContain('changelog');
	expect(a.href).toBe('https://github.com/Federicoand98/mani/blob/master/CHANGELOG.md');
	expect(a.target).toBe('_blank');
	expect(a.rel).toContain('noopener');
});

it('closing on a dev build keeps the last release seen', async () => {
	localStorage.setItem(SEEN, '0.2.0');
	await open({ version: 'dev' });
	button('Got it')!.click();
	await settle();
	expect(localStorage.getItem(SEEN)).toBe('0.2.0');
});
