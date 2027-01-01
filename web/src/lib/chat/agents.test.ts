import { describe, expect, it } from 'vitest';
import type { AgentSummary } from '../api/types.ts';
import { cannotUseTools, complete, completions, mentioned, newestDrafts } from './agents.ts';

const agent = (mention: string) => ({ mention, path: mention + '.yaml' }) as AgentSummary;
const agents = ['review', 'review bot', 'agents/review', 'Clerk', ''].map(agent); // '' has problems

describe('mentioned', () => {
	it.each([
		['@review the diff', 'review'],
		['@review bot the diff', 'review bot'],
		['@review, look', 'review'],
		['@clerk', 'Clerk'],
		['@agents/review go', 'agents/review'],
		['@reviewer go', undefined],
		['@types/node is broken', undefined],
		['ask @review', undefined],
		['@ hi', undefined],
		['hello', undefined]
	])('%s', (text, want) => {
		expect(mentioned(text, agents)?.mention).toBe(want);
	});
});

describe('completions', () => {
	it.each([
		['@', 1, ['review', 'review bot', 'agents/review', 'Clerk']],
		['@rev', 4, ['review', 'review bot', 'agents/review']],
		['@review b', 9, ['review bot']],
		['@cl do it', 3, ['Clerk']],
		['@cl do it', 9, []],
		['@clerk do it', 3, []],
		['@clerk do it', 6, []],
		['@review bot look', 7, []],
		['@review b look', 9, ['review bot']],
		['ask @re', 7, []],
		['@re', 0, []]
	])('%s with the caret at %i', (text, caret, want) => {
		expect(completions(text, caret, agents).map((a) => a.mention)).toEqual(want);
	});

	it('replaces what was typed and keeps the rest', () => {
		expect(complete('@cl do it', 3, 'Clerk')).toEqual({ text: '@Clerk do it', caret: 7 });
		expect(complete('@', 1, 'review bot')).toEqual({ text: '@review bot ', caret: 12 });
	});
});

it.each([
	['agent: ollama HTTP 400: {"error":"registry.ollama.ai/library/gemma:2b does not support tools"}', true],
	['No endpoints found that support tool use. Try disabling "read".', true],
	['"auto" tool choice requires --enable-auto-tool-choice and --tool-call-parser to be set', true],
	['this model does not support function calling', true],
	['tool use is not supported by this model', true],
	['the model does not support images', false],
	['ollama HTTP 500: tool runner crashed', false],
	['', false]
])('knows a model without tools: %s', (error, want) => {
	expect(cannotUseTools(error)).toBe(want);
});

it('keeps the last draft of each file', () => {
	const drafts = [{ path: 'a', n: 1 }, { path: 'b', n: 2 }, { path: 'a', n: 3 }];
	expect([...newestDrafts(drafts)].map((d) => d.n).sort()).toEqual([2, 3]);
});
