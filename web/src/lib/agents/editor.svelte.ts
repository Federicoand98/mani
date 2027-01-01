import { agentsApi, ApiError } from '../api/client.ts';
import type { AgentFile, AgentRef, Problem } from '../api/types.ts';
import { Manifest, type Path } from './doc.ts';
import { defaultNotesPath, notesOn, pinned } from './notes.ts';

// A manifest being edited: its text, the problems mani finds in it, and reads
// that touch `rev`, so the fields re-render when the document changes. Writes
// go through edit(). The editor of a saved file (AgentEditor) and the guided
// creation of a new one share it.

export class ManifestState {
	/** Where the file is, or will be: problems are checked against its folder. */
	path: string;
	text = $state('');
	problems = $state<Problem[]>([]);
	/** The other agents with the same folder of notes, as of the last check. */
	notesSharedWith = $state<AgentRef[]>([]);
	/** Of a saved agent: where its notes are while the file on disk leaves it to the name. */
	notesPath = $state<string | undefined>();
	rev = $state(0);
	checking = $state(false);
	checkError = $state('');
	m = new Manifest('');

	/** Nothing is in its notes yet, so their default folder can follow the name. */
	protected isNew = true;
	private autoNotes = '';
	private checkTimer: ReturnType<typeof setTimeout> | undefined;
	private checkEpoch = 0;

	constructor(path: string, text = '') {
		this.path = path;
		if (text) {
			this.text = text;
			this.m = new Manifest(text);
		}
	}

	get parses() {
		void this.rev;
		return this.m.ok;
	}

	// --- reactive reads ---
	str = (p: Path) => (void this.rev, this.m.str(p));
	num = (p: Path) => (void this.rev, this.m.num(p));
	bool = (p: Path, fallback = false) => (void this.rev, this.m.bool(p, fallback));
	has = (p: Path) => (void this.rev, this.m.has(p));
	list = (p: Path) => (void this.rev, this.m.list(p));
	strings = (p: Path) => (void this.rev, this.m.strings(p));
	map = (p: Path) => (void this.rev, this.m.map(p));
	includeOf = (p: Path) => (void this.rev, this.m.includeOf(p));
	toolNames = () => (void this.rev, this.m.toolNames());
	customTools = () => (void this.rev, this.m.customTools());

	/** Applies a change from a field to the document and the text. */
	edit(fn: (m: Manifest) => void) {
		if (!this.m.ok) return;
		const notes = ['context', 'notes', 'path'];
		const before = this.m.str(notes);
		const auto = this.isNew && before !== '' && [this.autoNotes, defaultNotesPath(this.m, this.path)].includes(before);
		fn(this.m);
		if (auto && this.m.str(notes) === before) {
			// While the name is empty, between two names, the folder stays.
			this.autoNotes = this.m.str(['identity', 'name']) ? defaultNotesPath(this.m, this.path) : before;
			this.m.set(notes, this.autoNotes);
		}
		this.text = this.m.toString();
		this.rev++;
		this.scheduleCheck();
	}

	set(p: Path, v: unknown) {
		this.edit((m) => m.set(p, v));
	}

	/** The text changed in the YAML panel. */
	setText(text: string) {
		if (text === this.text) return;
		this.text = text;
		this.m = new Manifest(text);
		this.rev++;
		this.scheduleCheck();
	}

	scheduleCheck() {
		clearTimeout(this.checkTimer);
		this.checkEpoch++;
		this.checking = true;
		this.checkError = '';
		this.checkTimer = setTimeout(() => this.check(), 350);
	}

	async check() {
		clearTimeout(this.checkTimer);
		const text = this.text, path = this.path;
		const epoch = ++this.checkEpoch;
		this.checking = true;
		try {
			const result = await agentsApi.check(text, path);
			if (epoch === this.checkEpoch && text === this.text && path === this.path) {
				this.problems = result.problems;
				this.notesSharedWith = result.notesSharedWith ?? [];
				this.checkError = '';
			}
		} catch (e) {
			if (epoch === this.checkEpoch && text === this.text && path === this.path) this.checkError = (e as Error).message;
		} finally {
			if (epoch === this.checkEpoch && text === this.text && path === this.path) this.checking = false;
		}
	}

	dispose() { clearTimeout(this.checkTimer); this.checkEpoch++; }
}

// The editor of a manifest saved on disk: load, save with a version, and watch
// the file for changes made elsewhere (M3-6).
export class AgentEditor extends ManifestState {
	protected override isNew = false;
	saved = $state('');
	version = $state('');
	loading = $state(true);
	saving = $state(false);
	error = $state('');
	/** The file changed on disk while there were local edits (M3-6). */
	external = $state<{ text: string; version: string } | null>(null);
	/** A save was refused because the file changed since it was loaded. */
	conflict = $state(false);

	private pollTimer: ReturnType<typeof setInterval> | undefined;

	get dirty() {
		return this.text !== this.saved;
	}

	private adopt({ text, version, problems, notesPath }: AgentFile) {
		this.notesPath = notesPath;
		this.text = this.saved = text;
		this.version = version;
		this.problems = problems;
		this.m = new Manifest(text);
		this.rev++;
		// Only a check says who shares the notes.
		if (notesOn(this.m)) void this.check();
		else this.notesSharedWith = [];
	}

	async load() {
		this.loading = !this.version; // a reload keeps the page up, with the note being edited in it
		try {
			const f = await agentsApi.get(this.path);
			this.adopt(f);
			this.error = '';
		} catch (e) {
			this.error = (e as Error).message;
		} finally {
			this.loading = false;
		}
	}

	/** Saves; returns false when the file changed on disk since it was loaded. */
	async save(force = false): Promise<boolean> {
		this.saving = true;
		try {
			this.setText(pinned(this.text, this.path, this.saved, this.notesPath));
			const f = await agentsApi.save(this.path, { text: this.text, version: this.version, force });
			this.adopt(f);
			this.conflict = false;
			this.external = null;
			return true;
		} catch (e) {
			if (e instanceof ApiError && e.status === 409) {
				this.conflict = true;
				return false;
			}
			throw e;
		} finally {
			this.saving = false;
		}
	}

	/** Throws away local edits and takes the file as it is on disk. */
	async reload() {
		this.conflict = false;
		this.external = null;
		await this.load();
	}

	/** Watches the file: reloads when clean, warns when there are edits (M3-6). */
	watch() {
		this.pollTimer = setInterval(async () => {
			if (document.visibilityState !== 'visible' || this.saving) return;
			try {
				const f = await agentsApi.get(this.path);
				if (f.version === this.version) return;
				if (!this.dirty) this.adopt(f);
				else this.external = { text: f.text, version: f.version };
			} catch {
				// deleted or unreachable: the next save reports it
			}
		}, 3000);
		return () => clearInterval(this.pollTimer);
	}
}
