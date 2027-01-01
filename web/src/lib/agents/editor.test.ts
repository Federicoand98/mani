import { afterEach, expect, it, vi } from 'vitest';
import { agentsApi } from '../api/client.ts';
import type { CheckResult } from '../api/types.ts';
import { AgentEditor, ManifestState } from './editor.svelte.ts';

afterEach(() => vi.restoreAllMocks());

it('ignores validation responses for an older draft and exposes transport errors', async () => {
	let resolveOld: (result: CheckResult) => void = () => {};
	const check = vi.spyOn(agentsApi, 'check').mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve; }))
		.mockResolvedValueOnce({ problems: [] });
	const state = new ManifestState('agent.yaml', 'identity: {name: first}\n');
	const old = state.check();
	state.setText('identity: {name: second}\n');
	await state.check();
	resolveOld({ problems: [{ path: 'identity.name', line: 1, message: 'obsolete' }] });
	await old;
	expect(state.problems).toEqual([]);
	expect(state.checking).toBe(false);
	check.mockRejectedValue(new Error('mani is offline'));
	await state.check();
	expect(state.checkError).toBe('mani is offline');
	state.dispose();
});

it('keeps who shares the notes from the last check', async () => {
	const other = { name: 'other', path: 'other.yaml' };
	vi.spyOn(agentsApi, 'check').mockResolvedValueOnce({ problems: [], notesSharedWith: [other] }).mockResolvedValueOnce({ problems: [] });
	const state = new ManifestState('agent.yaml', 'identity: {name: first}\n');
	await state.check();
	expect(state.notesSharedWith).toEqual([other]);
	await state.check();
	expect(state.notesSharedWith).toEqual([]);
	state.dispose();
});

it('the default folder of the notes follows the name of a new agent, a folder written by hand stays', () => {
	const notes = ['context', 'notes', 'path'];
	const st = new ManifestState('agents/monitor.yaml', 'identity:\n  name: monitor\ncontext:\n  notes: { enabled: true, path: notes/monitor }\n');
	vi.spyOn(st, 'scheduleCheck').mockImplementation(() => {});
	st.set(['identity', 'name'], '');
	st.path = 'agents/new-agent.yaml';
	st.set(['identity', 'name'], 'n');
	st.set(['identity', 'name'], 'night');
	expect(st.str(notes)).toBe('notes/night');
	st.set(notes, 'shared');
	st.set(['identity', 'name'], 'day');
	expect(st.str(notes)).toBe('shared');
});

it('writes the folder of the notes on save, that of the name saved before', async () => {
	const text = 'identity:\n  name: watch\ncontext:\n  notes:\n    enabled: true\n';
	vi.spyOn(agentsApi, 'check').mockResolvedValue({ problems: [] });
	vi.spyOn(agentsApi, 'get').mockResolvedValue({ path: 'a.yaml', text, version: 'v1', problems: [] });
	const save = vi.spyOn(agentsApi, 'save').mockImplementation(async (path, body) => ({ path, text: body.text, version: 'v2', problems: [] }));
	const ed = new AgentEditor('a.yaml');
	await ed.load();
	ed.set(['identity', 'name'], 'guard');
	await ed.save();
	const want = text.replace('watch', 'guard') + '    path: notes/watch\n';
	expect(save.mock.calls[0][1].text).toBe(want);
	expect(ed.text).toBe(want);
	ed.dispose();
});

it('does not replace a fresh success with an older failure for identical text', async () => {
	let failOld: (error: Error) => void = () => {};
	vi.spyOn(agentsApi, 'check').mockImplementationOnce(() => new Promise((_resolve, reject) => { failOld = reject; }))
		.mockResolvedValueOnce({ problems: [] });
	const state = new ManifestState('agent.yaml', 'identity: {name: same}\n');
	const old = state.check();
	await state.check();
	failOld(new Error('old network failure'));
	await old;
	expect(state.checkError).toBe('');
	expect(state.checking).toBe(false);
	state.dispose();
});
