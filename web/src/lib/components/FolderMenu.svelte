<script lang="ts">
	import { DropdownMenu } from 'bits-ui';
	import { folderName } from '../folders.ts';
	import { m } from '../messages/en.ts';
	import { app, loadFolders } from '../state.svelte.ts';
	import Icon from './Icon.svelte';

	/** onpick gets the folder to open, or '' to ask for one. */
	let { onpick }: { onpick: (path: string) => void } = $props();

	const t = m.folders;
	const home = $derived(app.folders?.home ?? '');
	const name = $derived(folderName(app.folder, home));
</script>

<DropdownMenu.Root onOpenChange={(open) => open && loadFolders()}>
	<DropdownMenu.Trigger class="folder-btn" title={app.folder} aria-label={t.active(name)}>
		<Icon name="folder" size={16} /><b>{name}</b>
	</DropdownMenu.Trigger>
	<DropdownMenu.Portal>
		<DropdownMenu.Content class="folder-menu" align="start" sideOffset={6}>
			{#if home}
				<DropdownMenu.Item class="folder-item" disabled={app.folder === home} onSelect={() => onpick(home)}><b>{t.home}</b><span>{home}</span></DropdownMenu.Item>
			{/if}
			{#each app.folders?.recent ?? [] as path (path)}
				<DropdownMenu.Item class="folder-item" onSelect={() => onpick(path)}><b>{folderName(path)}</b><span>{path}</span></DropdownMenu.Item>
			{/each}
			<DropdownMenu.Separator class="folder-sep" />
			<DropdownMenu.Item class="folder-item" onSelect={() => onpick('')}><b>{t.open}</b></DropdownMenu.Item>
		</DropdownMenu.Content>
	</DropdownMenu.Portal>
</DropdownMenu.Root>
<span class="path" title={app.folder}>{app.folder}</span>

<style>
	/* bits-ui renders these elements, the menu in a portal: the classes are global. */
	:global(.folder-btn) {
		display: flex;
		align-items: center;
		gap: 8px;
		flex: none;
		max-width: 260px;
		height: 36px;
		padding: 0 12px;
		border: 1px solid var(--bd);
		border-radius: 8px;
		background: var(--sf);
		color: var(--tx);
		font-size: 14px;
		cursor: pointer;
	}
	:global(.folder-btn:hover) {
		background: var(--sk);
	}
	:global(.folder-btn b),
	.path {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.path {
		min-width: 0;
		font-family: var(--f-mono);
		font-size: 12.5px;
		color: var(--mu);
	}
	:global(.folder-menu) {
		z-index: 50;
		min-width: 260px;
		max-width: min(520px, calc(100vw - 32px));
		padding: 6px;
		background: var(--sf);
		border: 1px solid var(--bd);
		border-radius: 12px;
		box-shadow: var(--sh3);
	}
	:global(.folder-item) {
		display: flex;
		flex-direction: column;
		padding: 8px 10px;
		border-radius: 8px;
		font-size: 14px;
		cursor: pointer;
		outline: none;
	}
	:global(.folder-item[data-highlighted]) {
		background: var(--prt);
	}
	:global(.folder-item[data-disabled]) {
		opacity: 0.55;
		cursor: default;
	}
	:global(.folder-item span) {
		font-family: var(--f-mono);
		font-size: 12.5px;
		color: var(--mu);
		overflow-wrap: anywhere;
	}
	:global(.folder-sep) {
		height: 1px;
		margin: 6px 0;
		background: var(--bd);
	}
	@media (max-width: 640px) {
		.path {
			display: none;
		}
	}
</style>
