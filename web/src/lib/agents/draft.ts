import { m } from '../messages/en.ts';
import { Manifest } from './doc.ts';
import { TOOL_INFO } from './tools.ts';

// What a draft would do, read from its manifest and not from the words of the
// model that wrote it: the person approves what mani will enforce.

export type Access = 'allow' | 'ask' | 'deny';

export type Outline = {
	model: string;
	folder: string; // '' = the working folder
	tools: { name: string; about: string; access: Access }[];
	calls: string[]; // the agents its manifest lists
	triggers: string[];
	prompt: string;
};

const t = m.draft;
const obj = (v: unknown) => (v && typeof v === 'object' ? v : {}) as Record<string, unknown>;
const text = (v: unknown) => (v === undefined || v === null ? '' : String(v));
const line = (command: unknown, args: unknown) => [command, ...(Array.isArray(args) ? args : [])].map(text).join(' ');

function when(v: unknown): string {
	const trigger = obj(v);
	switch (trigger.type) {
		case 'every':
			return t.every(text(trigger.every));
		case 'daily':
			return t.daily(text(trigger.at));
		case 'webhook':
			return t.webhook(text(trigger.path) || '/hook');
		default:
			return text(trigger.type);
	}
}

/** null when the YAML does not parse. */
export function outline(yaml: string): Outline | null {
	const doc = new Manifest(yaml);
	if (!doc.ok) return null;
	const policy = doc.map(['policy', 'tools']);
	// As app/builder.go resolves it: the tool, then default, then allow.
	const access = (name: string) => (Object.hasOwn(policy, name) ? policy[name] : (policy.default ?? 'allow')) as Access;

	const tools = doc.list(['capabilities', 'tools']).map((v) => {
		const custom = obj(v);
		const name = typeof v === 'string' ? v : text(custom.name);
		return { name, about: custom.command ? t.command(line(custom.command, custom.args)) : (TOOL_INFO[name]?.about ?? ''), access: access(name) };
	});
	const servers = doc.list(['capabilities', 'mcp']).map((v) => {
		const s = obj(v);
		const only = Array.isArray(s.tools) ? s.tools.map(text) : [];
		return { name: text(s.name), about: t.mcp(text(s.url) || line(s.command, s.args), only), access: access('default') };
	});
	const workspace = doc.str(['capabilities', 'workspace']);
	return {
		model: [doc.str(['identity', 'provider']), doc.str(['identity', 'model'])].filter(Boolean).join(' / '),
		folder: workspace === '.' || workspace === './' ? '' : workspace,
		tools: [...tools, ...servers],
		calls: doc.list(['capabilities', 'subagents']).map((v) => text(obj(v).name) || text(obj(v).agent)),
		triggers: doc.list(['run', 'triggers']).map(when),
		prompt: doc.str(['identity', 'prompt']).trim()
	};
}
