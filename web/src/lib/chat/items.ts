import type { AgentDraft, ChatMessage, ChatPart, Delegation } from '../api/types.ts';

// What the log shows of a saved conversation: text stays a message, each tool
// call becomes a card, and a saved result is matched back to its call. A draft of
// an agent follows the call that made it, and stands for a proposal that went well.
export type Item =
	| { kind: 'msg'; i: number; role: string; agent: string; parts: ChatPart[] }
	| { kind: 'tool'; i: number; name: string; input: string; result?: string; isError?: boolean; delegation?: Delegation }
	| { kind: 'draft'; i: number; draft: AgentDraft };

/** The tool of agent-builder (builder.go). */
export const PROPOSE = 'propose_agent';

export function toItems(messages: ChatMessage[]): Item[] {
	const out: Item[] = [];
	messages.forEach((msg, i) => {
		if (msg.role === 'tool') {
			for (const p of msg.parts) {
				// Results are saved in the order of their calls.
				const open = out.find((x): x is Extract<Item, { kind: 'tool' }> => x.kind === 'tool' && x.name === p.name && x.result === undefined);
				if (open) {
					open.result = p.text ?? '';
					open.isError = p.isError;
				}
			}
			return;
		}
		let text: ChatPart[] = [];
		const flush = () => {
			if (text.length) out.push({ kind: 'msg', i, role: msg.role, agent: msg.agent ?? '', parts: text });
			text = [];
		};
		for (const p of msg.parts) {
			if (p.type === 'tool_call' && p.name === 'respond') {
				// A structured answer arrives as a call to respond: show it as the reply.
				text.push({ type: 'text', text: '```json\n' + JSON.stringify(JSON.parse(p.input || '{}'), null, 2) + '\n```' });
			} else if (p.type === 'tool_call') {
				flush();
				out.push({ kind: 'tool', i, name: p.name ?? '', input: p.input ?? '', delegation: p.delegation });
				for (const draft of p.drafts ?? []) out.push({ kind: 'draft', i, draft });
			} else text.push(p);
		}
		flush();
	});
	return out.filter((x) => !(x.kind === 'tool' && x.name === PROPOSE && x.result !== undefined && !x.isError));
}
