import { afterEach, expect, it } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import DelegationCard from './DelegationCard.svelte';

let component: ReturnType<typeof mount> | undefined;
afterEach(async () => { if (component) await unmount(component); component = undefined; document.body.innerHTML = ''; });

const shown = (props: { status: string; agent?: string; answer?: string }) => {
	const delegation = {
		agent: 'scout', task: 'Read the notes', input_tokens: 1200, output_tokens: 34,
		tools: [{ name: 'read', arg: 'notes.txt', status: 'done' }, { name: 'bash', arg: 'ls', agent: 'deep', status: 'blocked' }],
		...props
	};
	component = mount(DelegationCard, { target: document.body, props: { delegation, answer: props.answer } });
	flushSync();
	const card = document.querySelector('details')!;
	return { card, head: card.querySelector('summary')!.textContent!.replace(/\s+/g, ' '), text: card.textContent!.replace(/\s+/g, ' ') };
};

it('shows agent, task, tokens, state, tools and answer', () => {
	const { card, head, text } = shown({ status: 'done', answer: 'Buy coffee' });
	expect(head).toMatch(/scout.*Read the notes.*1,234 tokens.*Done/);
	expect(text).toMatch(/read notes\.txt Done/);
	expect(text).toMatch(/bash ls by deep Denied/);
	expect(text).toContain('Answer Buy coffee');
	expect(card.open).toBe(false);
});

it('opens on an error, and names a subagent that has no name', () => {
	const { card, head, text } = shown({ status: 'error', agent: '', answer: 'max iterations' });
	expect(card.open).toBe(true);
	expect(head).toContain('Subagent');
	expect(text).toContain('Error max iterations');
});
