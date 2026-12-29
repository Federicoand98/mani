import { afterEach, expect, it } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import AskCard from './AskCard.svelte';

let component: ReturnType<typeof mount> | undefined;
afterEach(async () => { if (component) await unmount(component); component = undefined; document.body.innerHTML = ''; });

const shown = (who: { agent: string; caller: string }) => {
	const ask = { kind: 'ask' as const, id: 'r1', tool: 'bash', risk: 'execute', preview: 'echo hi', input: {}, state: 'open' as const, ...who };
	component = mount(AskCard, { target: document.body, props: { ask, agent: 'Chat agent', onanswer: () => {} } });
	flushSync();
	return document.querySelector('[role="alert"]')!.textContent!.replace(/\s+/g, ' ');
};

it('names the agent that acts and who called it', () => {
	const text = shown({ agent: 'helper', caller: 'lead' });
	expect(text).toMatch(/helper.*asks to use bash/);
	expect(text).toContain('called by lead');
	expect(text).not.toContain('Chat agent');
});

it('names only the agent when nobody called it', () => {
	const text = shown({ agent: 'lead', caller: '' });
	expect(text).toContain('lead asks to use bash');
	expect(text).not.toContain('called by');
});

it('says whose subagent asks when it has no name', () => {
	const text = shown({ agent: '', caller: 'lead' });
	expect(text).toContain('A subagent of lead asks to use bash');
	expect(text).not.toContain('called by');
});

it('falls back to the agent of the chat', () => {
	const text = shown({ agent: '', caller: '' });
	expect(text).toContain('Chat agent asks to use bash');
	expect(text).not.toContain('called by');
});
