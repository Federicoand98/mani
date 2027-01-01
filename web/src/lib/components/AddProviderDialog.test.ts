import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import AddProviderDialog from './AddProviderDialog.svelte';
import { api } from '../api/client.ts';

vi.mock('../api/client.ts', () => ({
	ApiError: class extends Error {},
	api: {
		testProvider: vi.fn(async () => ({ ok: true, models: ['m1'] })),
		saveProvider: vi.fn(async (name: string) => ({ name, label: name }))
	}
}));

let component: ReturnType<typeof mount> | undefined;
afterEach(async () => {
	if (component) await unmount(component);
	component = undefined;
	document.body.innerHTML = '';
	vi.clearAllMocks();
});

async function settle() {
	for (let i = 0; i < 4; i++) await tick();
	flushSync();
}

function button(text: string) {
	return [...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)!;
}

it('edits a saved custom endpoint: fields filled, name locked, models replaced', async () => {
	const edit = { name: 'lmstudio', label: 'LM Studio', local: true, auth: 'optional', baseUrl: 'http://localhost:1234/v1', enabled: true, custom: true, type: 'openai', models: ['a'] };
	const onadded = vi.fn();
	component = mount(AddProviderDialog, { target: document.body, props: { open: true, providers: [edit], edit, onadded } });
	await settle();
	const name = document.querySelector<HTMLInputElement>('#cp-name')!;
	expect(name.value).toBe('lmstudio');
	expect(name.readOnly).toBe(true);
	expect(document.querySelector<HTMLInputElement>('#cp-url')!.value).toBe('http://localhost:1234/v1');
	const models = document.querySelector<HTMLTextAreaElement>('#cp-models')!;
	expect(models.value).toBe('a');
	models.value = 'a\nb';
	models.dispatchEvent(new Event('input'));
	button('Test and save').click();
	await settle();
	expect(api.saveProvider).toHaveBeenCalledWith('lmstudio', expect.objectContaining({ models: ['a', 'b'], label: 'LM Studio' }));
	expect(onadded).toHaveBeenCalled();
});

it('edits a keyed provider without retyping the key', async () => {
	const edit = { name: 'openai', label: 'OpenAI', local: false, auth: 'key', baseUrl: 'https://api.openai.com/v1', enabled: true, custom: false, keyHint: 'abcd' };
	component = mount(AddProviderDialog, { target: document.body, props: { open: true, providers: [edit], edit, onadded: () => {} } });
	await settle();
	button('Test and save').click();
	await settle();
	expect(api.saveProvider).toHaveBeenCalledWith('openai', { baseUrl: 'https://api.openai.com/v1' });
});
