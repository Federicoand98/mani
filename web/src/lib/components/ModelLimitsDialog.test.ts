import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ModelLimitsDialog from './ModelLimitsDialog.svelte';

vi.mock('../api/client.ts', () => ({ api: { settings: vi.fn(async () => ({ maxOutputTokens: 4096 })) } }));

let component: ReturnType<typeof mount> | undefined;
afterEach(async () => { if (component) await unmount(component); component = undefined; document.body.innerHTML = ''; });

it('offers every model even when one is already chosen', async () => {
	const provider = { name: 'ollama', label: 'Ollama' } as never;
	component = mount(ModelLimitsDialog, { target: document.body, props: { open: true, provider, model: 'llama3', models: ['llama3', 'qwen'], onsaved: () => {} } });
	for (let i = 0; i < 4; i++) await tick();
	flushSync();
	const field = document.querySelector<HTMLSelectElement>('#limits-model');
	expect(field?.tagName).toBe('SELECT');
	expect(field?.value).toBe('llama3');
	expect([...field!.options].map((o) => o.value)).toEqual(['llama3', 'qwen']);
});
