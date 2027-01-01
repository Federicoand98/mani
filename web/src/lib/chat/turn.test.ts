import { describe, expect, it } from 'vitest';
import { idle, openAsks, reduce, start, textOf, type Turn } from './turn.ts';

const run = (t: Turn, ...msgs: [string, unknown?, number?][]) =>
	msgs.reduce((acc, [type, payload, now]) => reduce(acc, { type, payload }, now ?? 0), t);

describe('reduce', () => {
	it('builds the reply from tokens and sums the usage', () => {
		const t = run(start(1000), ['token', { text: 'Hel' }, 1200], ['token', { text: 'lo' }, 1300], ['usage', { input: 10, output: 2 }], ['usage', { input: 5, output: 1 }], ['done']);
		expect(textOf(t)).toBe('Hello');
		expect(t.usage).toEqual({ input: 15, output: 3 });
		expect(t.status).toBe('idle');
		expect(t.ended).toBe('done');
		expect(t.firstTokenAt).toBe(1200);
	});

	it('keeps text, tool calls and results in the order they happened', () => {
		const t = run(
			start(0),
			['token', { text: 'Let me look. ' }],
			['tool_call', { name: 'read', input: { path: 'a.txt' } }],
			['tool_result', { name: 'read', result: 'hello', is_error: false }],
			['token', { text: 'It says hello.' }]
		);
		expect(t.segments.map((s) => s.kind)).toEqual(['text', 'tool', 'text']);
		expect(t.segments[1]).toMatchObject({ name: 'read', input: { path: 'a.txt' }, result: 'hello', isError: false });
		expect(textOf(t)).toBe('Let me look. It says hello.');
	});

	it('pairs a result with the latest open call of the same tool', () => {
		const t = run(start(0), ['tool_call', { name: 'bash' }], ['tool_result', { name: 'bash', result: '1' }], ['tool_call', { name: 'bash' }], ['tool_result', { name: 'bash', result: '2' }]);
		expect(t.segments.map((s) => (s.kind === 'tool' ? s.result : ''))).toEqual(['1', '2']);
	});

	it('shows a draft in place of the proposal that made it, and keeps a refused one', () => {
		const call: [string, unknown] = ['tool_call', { name: 'propose_agent', input: {} }];
		const result = (is_error: boolean): [string, unknown] => ['tool_result', { name: 'propose_agent', result: 'r', is_error }];
		const draft = (id: string, path: string, text: string): [string, unknown] => ['agent_draft', { id, path, text }];
		const t = run(start(0), call, result(true), call, result(false), draft('1', 'a', 'old'), draft('1', 'b', 'b'), draft('1', 'a', 'new'), draft('2', 'a', 'other call'));
		expect(t.segments).toMatchObject([
			{ kind: 'tool', isError: true },
			{ kind: 'draft', draft: { text: 'new' } },
			{ kind: 'draft', draft: { text: 'b' } },
			{ kind: 'draft', draft: { text: 'other call' } }
		]);
	});

	it('follows each delegation in the place of its call', () => {
		const call = (agent: string, task: string): [string, unknown] => ['tool_call', { name: 'delegate', input: { agent, task } }];
		const now = (id: string, agent: string, task: string, status: string, answer?: string): [string, unknown] => [
			'delegation',
			{ id, agent, task, status, input_tokens: 1, output_tokens: 1, tools: [], answer }
		];
		const t = run(
			start(0),
			call('a', 'one'),
			call('b', 'two'),
			now('2', 'b', 'two', 'running'),
			now('1', 'a', 'one', 'running'),
			now('1', 'a', 'one', 'done', 'first'),
			['tool_result', { name: 'delegate', result: 'first' }],
			now('2', 'b', 'two', 'error', 'second')
		);
		expect(t.segments).toMatchObject([
			{ kind: 'delegation', delegation: { id: '1', status: 'done', answer: 'first' } },
			{ kind: 'delegation', delegation: { id: '2', status: 'error', answer: 'second' } }
		]);
		// A tab opened after the call began never saw it.
		expect(run(run(start(0), ['busy']), now('1', 'a', 'one', 'running')).segments).toHaveLength(1);
	});

	it('tracks an approval from request to answer, once even if sent twice', () => {
		const req = { request_id: 'r1', tool_name: 'bash', risk_level: 'execute', preview: 'echo hi', input: { command: 'echo hi' } };
		let t = run(start(0), ['permission_request', req], ['permission_request', req]);
		expect(openAsks(t)).toHaveLength(1);
		t = run(t, ['permission_resolved', { request_id: 'r1', decision: 'allow_conversation' }]);
		expect(openAsks(t)).toHaveLength(0);
		expect(t.segments[0]).toMatchObject({ kind: 'ask', state: 'allow_conversation', tool: 'bash' });
	});

	it.each([
		[{ agent: 'helper', caller: 'lead' }, { agent: 'helper', caller: 'lead' }],
		[{ agent: 'lead' }, { agent: 'lead', caller: '' }],
		[{ caller: 'lead' }, { agent: '', caller: 'lead' }],
		[{}, { agent: '', caller: '' }]
	])('keeps who asks and who called it: %o', (sent, want) => {
		const t = run(start(0), ['permission_request', { request_id: 'r1', tool_name: 'bash', ...sent }]);
		expect(openAsks(t)[0]).toMatchObject(want);
	});

	it('times the reasoning until the first token', () => {
		const t = run(start(1000), ['thinking', { text: 'hmm' }, 1100], ['thinking', { text: '…' }, 1500], ['token', { text: 'ok' }, 4000]);
		expect(t.thinking).toBe('hmm…');
		expect(t.thinkingMs).toBe(3000);
	});

	it('keeps the error message and the structured answer', () => {
		expect(run(start(0), ['error', { message: 'ollama: HTTP 404: model not found' }]).error).toContain('model not found');
		expect(run(start(0), ['structured', { sentiment: 'negative' }]).structured).toEqual({ sentiment: 'negative' });
	});

	it('marks a reply already running in the background', () => {
		expect(run(idle(), ['busy']).status).toBe('busy');
	});
});
