import { Manifest } from './doc.ts';

// The Notes of an agent in its manifest (context.notes). Without a path the
// folder follows the name, so renaming the agent would lose them: the console
// always writes it (M9-9).

const NOTES = ['context', 'notes'];
const ENABLED = [...NOTES, 'enabled'];
const PATH = [...NOTES, 'path'];
const NAME = ['identity', 'name'];

export const notesOn = (m: Manifest) => m.ok && m.bool(ENABLED);
const hasPath = (m: Manifest) => m.str(PATH) !== '' || m.includeOf(PATH) !== null;

/**
 * The folder for an agent that names none, as Spec.NotesPath in manifest/ makes
 * it. It is for a path about to be written: of a saved agent mani says the one in
 * use (AgentFile.notesPath), and a rare name could differ here.
 */
export function defaultNotesPath(m: Manifest, file: string): string {
	const base = (file.split('/').at(-1) ?? '').replace(/\.[^.]*$/, '');
	for (const name of [m.str(NAME), base]) {
		const folder = name.toLowerCase().replace(/[^\p{L}\p{N}_-]+/gu, '-').replace(/^-+|-+$/g, '');
		// A device on Windows, where a folder cannot have its name.
		if (folder) return 'notes/' + (/^(con|prn|aux|nul|(com|lpt)[1-9¹²³])$/.test(folder) ? 'agent-' : '') + folder;
	}
	return 'notes/agent';
}

/** Off removes the path too: one without `enabled: true` is a problem of the manifest. */
export function setNotes(m: Manifest, file: string, on: boolean, inUse = defaultNotesPath(m, file)) {
	if (!on) {
		m.set(ENABLED, false);
		m.delete(PATH);
	} else if (!m.has(NOTES)) m.set(NOTES, { enabled: true, path: inUse });
	else {
		m.set(ENABLED, true);
		if (!hasPath(m)) m.set(PATH, inUse);
	}
}

/**
 * Writes the folder in use when the manifest leaves it to the name: inUse, when
 * mani said it. Otherwise it comes from before, the text on disk when m may have
 * renamed the agent. A name only mani can read (an include, a variable) stays as
 * it is: a guess could point the agent elsewhere.
 */
export function pinNotes(m: Manifest, file: string, before?: Manifest, inUse?: string) {
	if (!notesOn(m) || hasPath(m)) return;
	if (inUse) return m.set(PATH, inUse);
	const from = before && notesOn(before) && !hasPath(before) ? before : m;
	if (from.includeOf(NAME) !== null || from.str(NAME).includes('${')) return;
	m.set(PATH, defaultNotesPath(from, file));
}

/** The text of a manifest about to be saved at file, with its notes pinned. */
export function pinned(text: string, file: string, before?: string, inUse?: string): string {
	const m = new Manifest(text);
	pinNotes(m, file, before === undefined ? undefined : new Manifest(before), inUse);
	return m.toString();
}

/** A copy of an agent keeps notes of its own: sharing them is a choice written in both files (M9-4). */
export function ownNotes(m: Manifest, file: string) {
	if (notesOn(m)) m.set(PATH, defaultNotesPath(m, file));
}
