import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { goto } from '$app/navigation';
import { loadDraft, saveDraft } from '../agents/wizard.ts';
import { agentsApi, ApiError } from '../api/client.ts';
import type { AgentFile } from '../api/types.ts';
import AgentDraftCard from './AgentDraftCard.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

const TEXT = `identity:
  name: digest
  provider: ollama
  model: m
  prompt: "Sum up the notes"
capabilities:
  tools: [read, bash, { name: weigh, command: ./weigh.py, args: [--kg], schema: { type: object } }]
  mcp: [{ name: docs, url: "https://docs.example/mcp", tools: [search] }]
policy:
  tools: { default: ask, read: allow, bash: deny }
`;
const SCHEDULE = 'run:\n  triggers: [{ type: daily, at: "07:00" }, { type: every, every: 30m }, { type: webhook }]\n';

let component: ReturnType<typeof mount> | undefined;
const onsaved = vi.fn();
beforeEach(() => saveDraft(null));
afterEach(async () => {
	if (component) await unmount(component);
	component = undefined;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	vi.mocked(goto).mockReset();
	onsaved.mockReset();
});

function show(text = TEXT, props = {}) {
	const draft = { name: 'digest', path: 'agents/digest.yaml', text, summary: 'Sums up notes', assumptions: ['Only .md files'] };
	component = mount(AgentDraftCard, { target: document.body, props: { draft, onsaved, ...props } });
	flushSync();
}
const shown = () => document.body.textContent!.replace(/\s+/g, ' ');
const button = (name: string) => [...document.querySelectorAll('button')].find((b) => b.textContent === name);
const click = async (name: string) => {
	button(name)!.click();
	await new Promise((r) => setTimeout(r));
	flushSync();
};

it('says what the manifest allows, in plain words', () => {
	show();
	const rows = [...document.querySelectorAll('.tools li')].map((li) => li.textContent!.replace(/\s+/g, ' ').trim());
	expect(rows).toEqual([
		expect.stringMatching(/^read .*On its own$/),
		expect.stringMatching(/^bash .*Blocked$/),
		'weigh Runs ./weigh.py --kg Asks you first',
		'docs MCP server: https://docs.example/mcp - search Asks you first'
	]);
	expect(shown()).toMatch(/Sums up notes.*This folder.*ollama \/ m.*Only \.md files/);
	expect(shown()).not.toContain('Runs on its own');
});

it('puts a schedule in evidence, and that saving starts it', () => {
	show(TEXT + SCHEDULE);
	expect(document.querySelector('.banner')!.textContent).toMatch(/Runs on its own:.*every day at 07:00, every 30m, when something calls its webhook \/hook.*starts as soon as you save it/s);
});

it('writes the draft as it is, once, and then says how to call it', async () => {
	const create = vi.spyOn(agentsApi, 'create').mockResolvedValue({} as AgentFile);
	show();
	await click('Save');
	expect(create.mock.calls).toEqual([['agents/digest.yaml', TEXT]]);
	expect(onsaved).toHaveBeenCalledOnce();
	expect(shown()).toMatch(/Saved as agents\/digest\.yaml.*@digest/);
	expect(button('Save')).toBeUndefined();
});

it('writes the folder of the notes a draft leaves to its name', async () => {
	const create = vi.spyOn(agentsApi, 'create').mockResolvedValue({} as AgentFile);
	const notes = 'context:\n  notes:\n    enabled: true\n';
	show(TEXT + notes);
	await click('Save');
	expect(create.mock.calls[0][1]).toBe(TEXT + notes + '    path: notes/digest\n');
});

it('keeps the draft when the file is already there', async () => {
	vi.spyOn(agentsApi, 'create').mockRejectedValue(new ApiError(409, 'agents/digest.yaml already exists'));
	show();
	await click('Save');
	expect(document.querySelector('[role=alert]')!.textContent).toBe('agents/digest.yaml already exists');
	expect(button('Save')!.disabled).toBe(false);
	expect(onsaved).not.toHaveBeenCalled();
});

it('opens in the workbench, and asks before it replaces an unsaved agent', async () => {
	saveDraft({ template: 'blank', text: 'mine', folder: 'agents', step: 1, tried: false });
	show();
	await click('Open in the workbench');
	expect(loadDraft()!.text).toBe('mine');
	expect(goto).not.toHaveBeenCalled();
	await click('Replace it');
	expect(loadDraft()).toMatchObject({ text: TEXT, folder: 'agents' });
	expect(goto).toHaveBeenCalledWith('/agents/new');
});

it('leaves the workbench alone during a trial', () => {
	show(TEXT, { trial: true });
	expect(button('Save')).toBeDefined();
	expect(button('Open in the workbench')).toBeUndefined();
});

it('gives way to a newer draft, and does not offer to save what it cannot read', () => {
	show(TEXT, { replaced: true });
	expect(shown()).toContain('A newer draft');
	expect(button('Save')).toBeUndefined();
	document.body.innerHTML = '';
	show('identity: [');
	expect(button('Save')!.disabled).toBe(true);
});
