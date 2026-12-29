import { afterEach, expect, it, vi } from 'vitest';
import { agentsApi } from '../api/client.ts';
import { Manifest } from './doc.ts';
import { copyAgent } from './files.ts';

afterEach(() => vi.restoreAllMocks());

// The default folder of the notes comes from the name, which both change.
it.each([
	['a rename keeps the default folder', true, '{ enabled: true }', 'notes/watch'],
	['a rename keeps the folder written', true, '{ enabled: true, path: shared }', 'shared'],
	['a rename keeps the folder mani says is in use', true, '{ enabled: true }', 'notes/007', 'notes/007'],
	['a duplicate gets its own', false, '{ enabled: true }', 'notes/night'],
	['a duplicate does not share the folder written', false, '{ enabled: true, path: notes/watch }', 'notes/night'],
	['a duplicate without notes gets none', false, '{ enabled: false }', undefined]
])('%s', async (_, move, notes, want, notesPath?: string) => {
	const file = { path: 'agents/watch.yaml', text: `identity:\n  name: watch\ncontext:\n  notes: ${notes}\n`, version: 'v1', problems: [], notesPath };
	vi.spyOn(agentsApi, 'get').mockResolvedValue(file);
	const create = vi.spyOn(agentsApi, 'create').mockResolvedValue(file);
	vi.spyOn(agentsApi, 'remove').mockResolvedValue(null);

	expect(await copyAgent('agents/watch.yaml', 'night', move)).toBe('agents/night.yaml');
	const copy = new Manifest(create.mock.calls[0][1]);
	expect(copy.str(['identity', 'name'])).toBe('night');
	expect(copy.map(['context', 'notes']).path).toBe(want);
});
