import { expect, it } from 'vitest';
import type { ChatMessage } from '../api/types.ts';
import { toItems } from './items.ts';

it('matches results to calls made together, and keeps who answered', () => {
	const delegation = { agent: 'b', task: 'two', status: 'done', input_tokens: 1, output_tokens: 1, tools: [] };
	const messages: ChatMessage[] = [
		{ role: 'user', parts: [{ type: 'text', text: 'go' }] },
		{ role: 'assistant', agent: 'helper', parts: [{ type: 'text', text: 'on it' }, { type: 'tool_call', name: 'delegate', input: '1' }, { type: 'tool_call', name: 'delegate', input: '2', delegation }] },
		{ role: 'tool', parts: [{ type: 'tool_result', name: 'delegate', text: 'first' }] },
		{ role: 'tool', parts: [{ type: 'tool_result', name: 'delegate', text: 'second', isError: true }] },
		{ role: 'assistant', parts: [{ type: 'tool_call', name: 'respond', input: '{"ok":true}' }] }
	];
	expect(toItems(messages)).toMatchObject([
		{ kind: 'msg', role: 'user', agent: '' },
		{ kind: 'msg', agent: 'helper' },
		{ kind: 'tool', input: '1', result: 'first' },
		{ kind: 'tool', input: '2', result: 'second', isError: true, delegation },
		{ kind: 'msg', parts: [{ text: expect.stringContaining('"ok": true') }] }
	]);
});

it('puts drafts after their call, and drops the card of a proposal that went well', () => {
	const drafts = [{ name: 'a', path: 'agents/a.yaml', text: '', summary: '', assumptions: [] }];
	const call = (name: string, more = {}) => ({ role: 'assistant', parts: [{ type: 'tool_call', name, input: '{}', ...more }] });
	const result = (name: string, isError = false) => ({ role: 'tool', parts: [{ type: 'tool_result', name, text: 'r', isError }] });
	expect(toItems([
		call('propose_agent'), result('propose_agent', true), call('propose_agent', { drafts }), result('propose_agent'),
		call('delegate', { drafts }), result('delegate')
	])).toMatchObject([
		{ kind: 'tool', name: 'propose_agent', isError: true },
		{ kind: 'draft', draft: drafts[0] },
		{ kind: 'tool', name: 'delegate', result: 'r' },
		{ kind: 'draft', draft: drafts[0] }
	]);
});
