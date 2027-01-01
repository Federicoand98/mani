import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import SecretsSettings from './SecretsSettings.svelte';
import { ApiError, secretsApi } from '../api/client.ts';
import { m } from '../messages/en.ts';

const s = () => m.secrets;

let component: ReturnType<typeof createClassComponent> | undefined;

async function mount() {
	component = createClassComponent({ component: SecretsSettings, target: document.body, props: {} });
	await settle();
}

async function settle() {
	for (let i = 0; i < 3; i++) await new Promise((resolve) => setTimeout(resolve));
	flushSync();
}

function row(name: string) {
	const found = document.querySelector<HTMLElement>(`[data-secret="${name}"]`);
	if (!found) throw new Error(`Missing row ${name}`);
	return found;
}

function button(text: string, within: ParentNode = document) {
	return [...within.querySelectorAll<HTMLButtonElement>('button')].find((item) => item.textContent?.trim() === text);
}

async function click(text: string, within: ParentNode = document) {
	const found = button(text, within);
	if (!found) throw new Error(`Missing button ${text}`);
	found.click();
	await settle();
}

function field(labelText: string) {
	const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find((item) => item.textContent?.trim() === labelText);
	if (!label) throw new Error(`Missing label ${labelText}`);
	const control = (label.htmlFor ? document.getElementById(label.htmlFor) : label.querySelector('input')) as HTMLInputElement | null;
	if (!control) throw new Error(`Label ${labelText} has no input`);
	return control;
}

function type(control: HTMLInputElement, value: string) {
	control.value = value;
	control.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

beforeEach(() => {
	vi.spyOn(secretsApi, 'set').mockResolvedValue(null);
	vi.spyOn(secretsApi, 'remove').mockResolvedValue(null);
});

afterEach(() => {
	component?.$destroy();
	component = undefined;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

it('lists secret names in the given order and marks only the ones covered by the environment', async () => {
	vi.spyOn(secretsApi, 'list').mockResolvedValue({ secrets: [{ name: 'API_KEY', env: true }, { name: 'GH_TOKEN', env: false }] });
	await mount();
	expect(document.body.textContent).toContain(s().title);
	const rows = [...document.querySelectorAll<HTMLElement>('[data-secret]')].map((item) => item.dataset.secret);
	expect(rows).toEqual(['API_KEY', 'GH_TOKEN']);
	expect(row('API_KEY').textContent).toContain(s().envCovered);
	expect(row('GH_TOKEN').textContent).not.toContain(s().envCovered);
});

it('says so when there are no secrets', async () => {
	vi.spyOn(secretsApi, 'list').mockResolvedValue({ secrets: [] });
	await mount();
	expect(document.body.textContent).toContain(s().empty);
	expect(document.querySelectorAll('[data-secret]')).toHaveLength(0);
});

it('shows a failed list as an alert', async () => {
	vi.spyOn(secretsApi, 'list').mockRejectedValue(new ApiError(500, 'disk full'));
	await mount();
	expect(document.querySelector('[role="alert"]')?.textContent).toContain(s().error('disk full'));
});

it('adds a secret through a password field, reloads the list and closes the form', async () => {
	const list = vi.spyOn(secretsApi, 'list').mockResolvedValueOnce({ secrets: [] }).mockResolvedValue({ secrets: [{ name: 'NEW_KEY', env: false }] });
	await mount();
	await click(s().add);
	const value = field(s().newValue);
	expect(value.type).toBe('password');
	type(field(s().name), 'NEW_KEY');
	type(value, 'hunter2');
	await click(s().save);
	expect(secretsApi.set).toHaveBeenCalledWith('NEW_KEY', 'hunter2');
	expect(list).toHaveBeenCalledTimes(2);
	expect(row('NEW_KEY')).toBeTruthy();
	expect(document.querySelector('input[type="password"]')).toBeNull();
	expect(document.body.textContent).toContain(s().saved('NEW_KEY'));
});

it('refuses a name that is not a valid ${VAR} and an empty value', async () => {
	vi.spyOn(secretsApi, 'list').mockResolvedValue({ secrets: [] });
	await mount();
	await click(s().add);
	type(field(s().name), 'GOOD_NAME');
	expect(button(s().save)?.disabled).toBe(true);
	type(field(s().name), '1BAD');
	type(field(s().newValue), 'x');
	expect(document.body.textContent).toContain(s().badName);
	button(s().save)?.click();
	await settle();
	expect(secretsApi.set).not.toHaveBeenCalled();
});

it('replaces a secret without ever showing its current value', async () => {
	vi.spyOn(secretsApi, 'list').mockResolvedValue({ secrets: [{ name: 'API_KEY', env: false }, { name: 'OTHER', env: false }] });
	await mount();
	await click(s().replace, row('API_KEY'));
	const value = field(s().value('API_KEY'));
	expect(value.type).toBe('password');
	expect(row('OTHER').querySelector('input')).toBeNull();
	for (const input of document.querySelectorAll('input')) expect(input.value).toBe('');
	type(value, 'rotated');
	await click(s().save, row('API_KEY'));
	expect(secretsApi.set).toHaveBeenCalledWith('API_KEY', 'rotated');
});

it('removes a secret only after an inline confirmation', async () => {
	const list = vi.spyOn(secretsApi, 'list').mockResolvedValueOnce({ secrets: [{ name: 'API_KEY', env: false }] }).mockResolvedValue({ secrets: [] });
	await mount();
	await click(s().remove, row('API_KEY'));
	expect(secretsApi.remove).not.toHaveBeenCalled();
	await click(s().cancel, row('API_KEY'));
	expect(secretsApi.remove).not.toHaveBeenCalled();
	expect(button(s().confirmRemove)).toBeUndefined();
	await click(s().remove, row('API_KEY'));
	await click(s().confirmRemove, row('API_KEY'));
	expect(secretsApi.remove).toHaveBeenCalledWith('API_KEY');
	expect(list).toHaveBeenCalledTimes(2);
	expect(document.querySelector('[data-secret="API_KEY"]')).toBeNull();
	expect(document.body.textContent).toContain(s().removed('API_KEY'));
});

it('keeps the form open with the error when saving fails', async () => {
	vi.spyOn(secretsApi, 'list').mockResolvedValue({ secrets: [] });
	vi.spyOn(secretsApi, 'set').mockRejectedValue(new ApiError(400, 'bad secret'));
	await mount();
	await click(s().add);
	type(field(s().name), 'NEW_KEY');
	type(field(s().newValue), 'hunter2');
	await click(s().save);
	const form = field(s().newValue).closest('form') ?? document.body;
	expect(form.querySelector('[role="alert"]')?.textContent).toContain(s().error('bad secret'));
	expect(field(s().name).value).toBe('NEW_KEY');
});

it('refuses to add a name that already exists, since Replace is for that', async () => {
	vi.spyOn(secretsApi, 'list').mockResolvedValue({ secrets: [{ name: 'API_KEY', env: false }] });
	await mount();
	await click(s().add);
	type(field(s().name), 'API_KEY');
	type(field(s().newValue), 'x');
	expect(document.body.textContent).toContain(s().exists);
	expect(button(s().save)?.disabled).toBe(true);
});

it('locks the other controls while a save is pending', async () => {
	vi.spyOn(secretsApi, 'list').mockResolvedValue({ secrets: [{ name: 'API_KEY', env: false }] });
	let finish = () => {};
	vi.spyOn(secretsApi, 'set').mockReturnValue(new Promise((resolve) => { finish = () => resolve(null); }));
	await mount();
	await click(s().add);
	type(field(s().name), 'NEW_KEY');
	type(field(s().newValue), 'one');
	await click(s().save);
	expect(button(s().replace, row('API_KEY'))?.disabled).toBe(true);
	finish();
	await settle();
	await click(s().replace, row('API_KEY'));
	type(field(s().value('API_KEY')), 'typed');
	expect(field(s().value('API_KEY')).value).toBe('typed');
});
