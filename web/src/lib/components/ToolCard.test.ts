import { afterEach, expect, it } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import ToolCard from './ToolCard.svelte';

let component: ReturnType<typeof mount> | undefined;
afterEach(async () => { if (component) await unmount(component); document.body.innerHTML = ''; });

it('shows a chevron in the header that tells open from closed', () => {
	component = mount(ToolCard, { target: document.body, props: { name: 'glob', input: { pattern: '*' }, result: 'a.txt' } });
	flushSync();
	expect(document.querySelector('summary .chev svg')).not.toBeNull();
});
