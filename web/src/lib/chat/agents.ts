import type { AgentSummary } from '../api/types.ts';
import { m } from '../messages/en.ts';

// Who answers in the chat: the assistant, an agent of the folder or the model alone.

/** The agent of a conversation the assistant answers (assistantAgent in assistant.go). */
export const ASSISTANT = 'assistant';
/** A valid manifest here answers instead of the included assistant. */
export const ASSISTANT_FILE = 'agents/assistant.yaml';
/** The included agent that drafts new ones (agentBuilder in builder.go): it has no file, and answers only when called. */
export const BUILDER = 'agent-builder';
export const builder = { path: BUILDER, name: BUILDER, mention: BUILDER, description: m.chat.builderBody } as AgentSummary;

/** The newest draft for each file: an older one gave way to it. */
export function newestDrafts<T extends { path: string }>(drafts: T[]): Set<T> {
	return new Set(new Map(drafts.map((d) => [d.path, d])).values());
}

/** The agent a message starts by calling with @name (M8.5-14), or null. */
export function mentioned(text: string, agents: AgentSummary[]): AgentSummary | null {
	if (!text.startsWith('@')) return null;
	const said = text.slice(1).toLowerCase();
	const found = agents.filter((a) => {
		const name = a.mention.toLowerCase();
		return name && said.startsWith(name) && /^($|[\s,:;!?])/.test(said.slice(name.length));
	});
	// "review bot" wins over "review"
	return found.sort((a, b) => b.mention.length - a.mention.length)[0] ?? null;
}

const MAX_SHOWN = 8;

/** The agents to offer while an @name is being typed at the start of the message. */
export function completions(text: string, caret: number, agents: AgentSummary[]): AgentSummary[] {
	const rest = text.slice(caret);
	if (!text.startsWith('@') || caret < 1 || /^\S/.test(rest)) return []; // inside a word
	const typed = text.slice(1, caret).toLowerCase();
	// In a whole name with something after the caret: Enter sends.
	if (rest.trim() && caret <= (mentioned(text, agents)?.mention.length ?? -1) + 1) return [];
	const callable = agents.filter((a) => a.mention);
	const starts = callable.filter((a) => a.mention.toLowerCase().startsWith(typed));
	const inside = callable.filter((a) => !starts.includes(a) && a.mention.toLowerCase().includes(typed));
	return [...starts, ...inside].slice(0, MAX_SHOWN);
}

/** Puts the chosen name in place of what was typed up to the caret. */
export function complete(text: string, caret: number, name: string): { text: string; caret: number } {
	const head = `@${name} `;
	return { text: head + text.slice(caret).trimStart(), caret: head.length };
}

/** Whether a provider refused a request because its model takes no tools, in the words of the ones mani speaks to. */
export const cannotUseTools = (error: string) =>
	/(does not|doesn't|do not|don't) support (the )?(use of )?(tool|function)|no endpoints found that support tool|(tool|function)[ -]?(use|calling|calls?|s)? (is|are) not supported|enable-auto-tool-choice/i.test(error);
