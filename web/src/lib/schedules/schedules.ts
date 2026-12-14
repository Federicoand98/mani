import type { Schedule, ScheduleTrigger } from '#lib/api/types.ts';
import { AgentEditor } from '#lib/agents/editor.svelte.ts';
import { m } from '#lib/messages/en.ts';

const t = m.schedules;

/** "in 40s", "in 4m", "in 2h 5m", "in 2d 3h"; "due" once it has come; "" without a start. */
export function relative(iso: string, now = Date.now()): string {
	if (!iso) return '';
	const s = Math.floor((Date.parse(iso) - now) / 1000);
	if (s <= 0) return t.due;
	if (s < 60) return t.inTime(`${s}s`);
	const min = Math.floor(s / 60);
	if (min < 60) return t.inTime(`${min}m`);
	const h = Math.floor(min / 60);
	if (h < 24) return t.inTime(`${h}h ${min % 60}m`);
	return t.inTime(`${Math.floor(h / 24)}d ${h % 24}h`);
}

/** The badge class of a daemon state (M6-5, M6-6). */
export const stateTone = (state: string) =>
	({ active: 'ok', paused: 'muted', locked: 'warn', error: 'error' })[state] ?? 'muted';

/** The planned starts of every agent, soonest first, at most n (the Home "Next starts"). */
export const nextStarts = (list: Schedule[], n = 5) =>
	list
		.flatMap((s) => s.triggers.filter((t) => t.next).map((t) => ({ agent: s.agent, path: s.path, id: t.id, next: t.next })))
		.sort((a, b) => Date.parse(a.next) - Date.parse(b.next))
		.slice(0, n);

/** "every 30m", "daily 07:00", "webhook /hook" (M6.5-3); an unknown type is its own name. */
export function whenLabel(t: ScheduleTrigger): string {
	if (t.type === 'every') return `every ${t.every ?? ''}`.trimEnd();
	if (t.type === 'daily') return `daily ${t.at ?? ''}`.trimEnd();
	if (t.type === 'webhook') return `webhook ${t.path || '/hook'}`;
	return t.type;
}

/** One entry per agent with triggers, in API order, its rows together (M6.5-5, M6.5-11, M6.5-12). */
export const groups = (list: Schedule[]) =>
	list
		.filter((s) => s.triggers.length)
		.map((s) => ({
			agent: s.agent,
			path: s.path,
			state: s.state,
			error: s.error,
			paused: s.state === 'paused',
			failed: s.queue.stats?.failed ?? 0,
			lastRun: s.lastRun,
			rows: s.triggers.map((t) => ({ id: t.id, when: whenLabel(t), task: t.prompt ?? '', next: t.next, last: t.last, error: t.error }))
		}));

/** Where a trigger of the API sits in run.triggers: by name, else by what it does (app.TriggerID). */
export function triggerIndex(triggers: unknown[], tr: ScheduleTrigger): number {
	const s = (v: unknown) => (v === undefined || v === null ? '' : String(v));
	// The API has the values after ${VAR} expansion, the file before: a field with ${ matches any value.
	const same = (file: unknown, api: unknown) => s(file).includes('${') || s(file) === s(api);
	const hashed = /^[0-9a-f]{12}$/.test(tr.id); // else the id is a name
	return triggers.findIndex((x) => {
		const o = (x ?? {}) as Record<string, unknown>;
		if (s(o.name) || !hashed) return same(o.name, tr.id);
		return same(o.type, tr.type) && same(o.every, tr.every) && same(o.at, tr.at) && same(o.prompt, tr.prompt);
	});
}

/** Removes a trigger from its manifest, with the version of the file: a conflict throws, never overwrites (M6.5-1). */
export async function deleteTrigger(path: string, tr: ScheduleTrigger) {
	const ed = new AgentEditor(path);
	try {
		await ed.load();
		if (ed.error) throw new Error(ed.error);
		const i = triggerIndex(ed.m.list(['run', 'triggers']), tr);
		if (i < 0 || !ed.parses) throw new Error(t.triggerGone);
		ed.edit((doc) => doc.removeAt(['run', 'triggers'], i));
		if (!(await ed.save())) throw new Error(t.deleteConflict);
	} finally {
		ed.dispose();
	}
}
