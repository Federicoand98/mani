import { expect, it } from 'vitest';
import { Manifest } from './doc.ts';
import { defaultNotesPath, pinNotes, setNotes } from './notes.ts';

const FILE = 'agents/Disk Check.yaml';
const watch = `# The night watch.
identity:
  name: watch   # short on purpose
context:
  inject: false   # no AGENTS.md
`;
const notesOf = (m: Manifest) => m.map(['context', 'notes']);

it.each([
	['Night Watch!', 'notes/night-watch'],
	['--A..b_2--', 'notes/a-b_2'],
	['Città', 'notes/città'],
	['', 'notes/disk-check'] // from the file
])('the default folder of %j is %s', (name, want) => {
	expect(defaultNotesPath(new Manifest(name ? `identity:\n  name: "${name}"\n` : 'identity:\n  model: m\n'), FILE)).toBe(want);
});

it('turning notes on always writes a path, turning them off takes it away, and the rest stays as written', () => {
	const m = new Manifest(watch);
	setNotes(m, FILE, true);
	expect(m.toString().startsWith(watch)).toBe(true);
	expect(notesOf(m)).toEqual({ enabled: true, path: 'notes/watch' });

	const shared = new Manifest(watch + '  notes:\n    enabled: true   # what was reported\n    path: shared\n');
	setNotes(shared, FILE, true);
	expect(notesOf(shared)).toEqual({ enabled: true, path: 'shared' });
	setNotes(shared, FILE, false);
	expect(shared.toString()).toBe(watch + '  notes:\n    enabled: false   # what was reported\n');
});

it('pinning writes the folder in use, that of the name before a rename', () => {
	const on = watch + '  notes:\n    enabled: true\n';
	const m = new Manifest(on);
	pinNotes(m, FILE);
	expect(m.toString()).toBe(on + '    path: notes/watch\n');

	const renamed = new Manifest(on.replace('name: watch', 'name: guard'));
	pinNotes(renamed, FILE, new Manifest(on));
	expect(notesOf(renamed).path).toBe('notes/watch');
});

it.each([
	['notes are off', watch],
	['it has a path', watch + '  notes: { enabled: true, path: shared }\n'],
	['the name is an include', 'identity:\n  name: !include name.txt\ncontext: { notes: { enabled: true } }\n'],
	['the name has a variable', 'identity:\n  name: "watch-${HOST}"\ncontext: { notes: { enabled: true } }\n']
])('pinning changes nothing when %s', (_, text) => {
	const m = new Manifest(text);
	pinNotes(m, FILE);
	expect(m.toString()).toBe(text);
});
