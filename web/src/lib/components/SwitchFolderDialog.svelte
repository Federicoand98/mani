<script lang="ts">
	import { Dialog } from 'bits-ui';
	import { goto } from '$app/navigation';
	import { foldersApi } from '../api/client.ts';
	import { folderName, reloadConsole } from '../folders.ts';
	import { m } from '../messages/en.ts';
	import { app, loadFolders } from '../state.svelte.ts';
	import Icon from './Icon.svelte';
	import NativeFolderInput from './NativeFolderInput.svelte';

	/** path is the folder to open, or '' to ask for one. */
	let { open = $bindable(false), path }: { open: boolean; path: string } = $props();

	const t = m.folders;
	let typed = $state('');
	let busy = $state(false);
	let error = $state('');
	let known = $state<boolean | null>(null); // what stops: null while asking, false when mani did not say
	const target = $derived(path || typed.trim());

	$effect(() => {
		if (!open) return;
		typed = '';
		error = '';
		known = null;
		loadFolders().then((ok) => (known = ok));
	});

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (busy || !target || known === null) return;
		busy = true;
		error = '';
		const to = target;
		try {
			await foldersApi.check(to);
			// Leaving the page first lets the editor ask about unsaved changes.
			await goto('/');
			if (location.pathname !== '/') {
				open = false;
				return;
			}
			await foldersApi.open(to);
			reloadConsole();
		} catch (e) {
			error = (e as Error).message;
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Portal>
		<Dialog.Overlay class="scrim" />
		<Dialog.Content class="modal">
			<Dialog.Title>{#snippet child({ props })}<h2 {...props}>{path ? t.openTitle(folderName(path, app.folders?.home)) : t.askTitle}</h2>{/snippet}</Dialog.Title>
			<form class="stack" onsubmit={submit} novalidate>
				{#if path}
					<code class="target">{path}</code>
				{:else}
					<NativeFolderInput id="open-folder" label={t.folder} placeholder="" value={typed} onchange={(v) => { typed = v; error = ''; }} />
				{/if}
				{#if known === null}
					<p class="sm mu">{t.checking}</p>
				{:else if known && (app.folders?.schedules || app.folders?.replying)}
					<div class="banner info">
						<Icon name="warn" />
						<div>
							{#if app.folders.schedules}<p><b>{t.schedules(app.folders.schedules)}</b> {t.schedulesHelp}</p>{/if}
							{#if app.folders.replying}<p><b>{t.replying}</b> {t.replyingHelp}</p>{/if}
						</div>
					</div>
				{:else}
					<p class="sm mu">{known ? t.nothingStops : t.unknownStops}</p>
				{/if}
				{#if error}<div class="banner error" role="alert"><Icon name="x" /><span>{error}</span></div>{/if}
				<div class="modal-foot">
					<span></span>
					<div class="row">
						<Dialog.Close type="button" class="btn secondary">{t.cancel}</Dialog.Close>
						<button class="btn primary" disabled={busy || !target || known === null}>{busy ? t.opening : t.confirm}</button>
					</div>
				</div>
			</form>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>

<style>
	.target {
		overflow-wrap: anywhere;
	}
	.banner p {
		margin: 0;
	}
</style>
