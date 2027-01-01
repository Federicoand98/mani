<script lang="ts">
	import { Dialog } from 'bits-ui';
	import { renderMarkdown } from '../chat/markdown.ts';
	import { m } from '../messages/en.ts';
	import { isRelease, setSeen, type Section } from '../whatsnew/whatsnew.ts';

	let { open = $bindable(false), sections, version }: { open: boolean; sections: Section[]; version: string } = $props();

	const t = m.whatsNew;
	const CHANGELOG = 'https://github.com/Federicoand98/mani/blob/master/CHANGELOG.md';
</script>

<!-- M8-18: however it closes (button, Esc, outside), the release in use counts as seen; a dev build never does. -->
<Dialog.Root bind:open onOpenChange={(o) => !o && isRelease(version) && setSeen(version)}>
	<Dialog.Portal>
		<Dialog.Overlay class="scrim" />
		<Dialog.Content class="modal">
			<Dialog.Title>{#snippet child({ props })}<h2 {...props}>{t.title}</h2>{/snippet}</Dialog.Title>
			{#each sections as s (s.version)}
				<section class="stack">
					<h3>{s.version}</h3>
					<!-- eslint-disable-next-line svelte/no-at-html-tags -- sanitized by renderMarkdown -->
					<div class="notes">{@html renderMarkdown(s.body, { breaks: false })}</div>
				</section>
			{/each}
			<div class="modal-foot">
				<a href={CHANGELOG} target="_blank" rel="noopener noreferrer">{t.changelog}</a>
				<Dialog.Close class="btn primary">{t.close}</Dialog.Close>
			</div>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>

<style>
	.notes :global(ul) {
		margin: 0;
		padding-left: 20px;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
</style>
