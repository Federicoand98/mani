import { afterEach, expect, it } from 'vitest';
import { flushSync } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import BlockRun from './BlockRun.svelte';
import { ManifestState } from '../../agents/editor.svelte.ts';

class Draft extends ManifestState {
	override scheduleCheck() {}
}

let component: ReturnType<typeof createClassComponent> | undefined;
afterEach(() => {
	component?.$destroy();
	component = undefined;
	document.body.innerHTML = '';
});

const field = () => document.querySelector<HTMLInputElement>('[data-path="run.approval_timeout"]');

it('edits run.approval_timeout once the agent has a trigger', () => {
	const ed = new Draft('a.yaml', 'identity:\n  name: a\nrun:\n  triggers:\n    - { type: every, every: 30m, prompt: go }  # keep\n');
	component = createClassComponent({ component: BlockRun, target: document.body, props: { ed } });
	flushSync();
	const input = field()!;
	expect(input.placeholder).toBe('1h');
	input.value = '10m';
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	expect(ed.str(['run', 'approval_timeout'])).toBe('10m');
	expect(ed.text).toContain('# keep');
});

it('hides the approval timeout without triggers', () => {
	component = createClassComponent({ component: BlockRun, target: document.body, props: { ed: new Draft('a.yaml', 'identity:\n  name: a\n') } });
	flushSync();
	expect(field()).toBeNull();
});
