<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import { ApiError, notesApi } from '../api/client.ts';
	import type { NoteFile, NotesList } from '../api/types.ts';
	import { m } from '../messages/en.ts';
	import { toast } from '../state.svelte.ts';
	import Icon from './Icon.svelte';
	import MarkdownEditor from './MarkdownEditor.svelte';

	// What a saved agent wrote in its Notes, to read, correct and delete (M9-6).
	// The runs of the agent change them too: a clean editor follows the disk, and a
	// save over a note that changed is refused (M3-6).
	let { path, version = '', active = true, dirty = $bindable(false) }: {
		path: string;
		/** Of the manifest: a save may turn the notes on, or move them. */
		version?: string;
		/** Whether the tab is the one shown: hidden, it does not follow the disk. */
		active?: boolean;
		dirty?: boolean;
	} = $props();

	const t = m.notes;
	const INDEX = 'NOTES.md';
	const kb = (n: number) => (n < 1024 ? `${n} B` : n < 1 << 20 ? `${+(n / 1024).toFixed(1)} KB` : `${+(n / (1 << 20)).toFixed(1)} MB`);
	/** The buttons of an alert may be below the edge of the pane. */
	const inView = (el: HTMLElement) => el.scrollIntoView?.({ block: 'nearest' });

	let list = $state<NotesList | null>(null);
	let listError = $state('');
	let open = $state<NoteFile | null>(null);
	let text = $state('');
	let error = $state('');
	let conflict = $state(false);
	let gone = $state(false);
	let busy = $state(false);
	let confirming = $state(false);
	let panel: HTMLElement;

	const edited = $derived(open !== null && text !== open.text);
	const size = $derived(new TextEncoder().encode(text).length);
	const limit = $derived(open?.name === INDEX ? (list?.maxIndexBytes ?? 0) : (list?.maxFileBytes ?? 0));
	// Notes turned off or moved while a note was open: nothing can be saved there.
	const blocked = $derived(listError !== '' || list?.enabled === false);
	$effect(() => { dirty = edited; });

	const missing = (e: unknown) => e instanceof ApiError && e.status === 404;

	function show(note: NoteFile | null) {
		open = note;
		text = note?.text ?? '';
		error = '';
		conflict = gone = confirming = false;
	}

	async function refresh() {
		const name = open?.name;
		try {
			list = await notesApi.list(path);
			listError = '';
		} catch (e) {
			listError = (e as Error).message;
			if (!edited && !busy && e instanceof ApiError && e.status === 400) show(null);
			return;
		}
		if (!list.enabled) {
			if (!edited && !busy) show(null);
			return;
		}
		if (!name || edited || busy) return;
		let note: NoteFile | null = null;
		try {
			note = await notesApi.get(path, name);
		} catch (e) {
			if (!missing(e)) return;
		}
		// Meanwhile the person may have typed, or opened another one.
		if (open?.name === name && !edited && !busy && note?.version !== open.version) show(note);
	}

	$effect(() => {
		void version;
		if (active) untrack(refresh);
	});
	onMount(() => {
		const timer = setInterval(() => {
			if (active && document.visibilityState === 'visible') void refresh();
		}, 3000);
		return () => clearInterval(timer);
	});

	/** Runs one request at a time; busy keeps refresh away from the open note. */
	async function during(fn: () => Promise<void>) {
		if (busy) return;
		busy = true;
		error = '';
		try {
			await fn();
		} catch (e) {
			error = (e as Error).message;
		} finally {
			busy = false;
		}
	}

	async function select(name: string) {
		if (edited && (open?.name === name || !confirm(m.editor.leave))) return;
		await during(() => load(name));
	}

	async function load(name: string) {
		try {
			show(await notesApi.get(path, name));
		} catch (e) {
			if (!missing(e)) throw e;
			show(null);
			await refresh();
		}
	}

	const reload = () => during(() => load(open!.name));

	const save = (force = false) => during(async () => {
		const { name, version } = open!, sent = text;
		try {
			open = await notesApi.save(path, name, { text: sent, version, force });
			conflict = false;
			toast(t.saved(name));
		} catch (e) {
			if (missing(e)) { gone = true; conflict = false; }
			else if (e instanceof ApiError && e.status === 409) conflict = true;
			else throw e;
		}
		await refresh();
	});

	const remove = () => during(async () => {
		const { name } = open!;
		try {
			await notesApi.remove(path, name);
		} catch (e) {
			if (!missing(e)) throw e;
		}
		show(null);
		toast(t.removed(name));
		await refresh();
	});

	// Before the page, whose Ctrl+S saves the manifest.
	function keys(e: KeyboardEvent) {
		if (!(e.ctrlKey || e.metaKey) || e.key !== 's' || !active || !panel.contains(e.target as Node)) return;
		e.preventDefault();
		e.stopPropagation();
		if (edited && !gone && !conflict && !blocked) void save();
	}
</script>

<svelte:window onkeydowncapture={keys} />

<section class="notes" aria-label={t.files} bind:this={panel}>
	{#if listError}
		<div class="banner error" role="alert">
			<Icon name="warn" /><span class="grow"><b>{t.refused}</b> {listError}</span>
			<button type="button" class="btn secondary small" onclick={refresh}>{t.retry}</button>
		</div>
	{:else if !list}
		<p class="help" aria-busy="true">{t.loading}</p>
	{:else if !list.enabled}
		<div class="none"><h2>{t.offTitle}</h2><p class="help">{t.offBody}</p></div>
	{:else if !list.files.length && !open}
		<div class="none"><h2>{t.emptyTitle}</h2><p class="help">{t.emptyBody}</p><code>{list.folder}</code></div>
	{:else}
		<div class="summary">
			<code>{list.folder}</code>
			<span class="cap">{t.used(list.files.length, list.maxFiles, kb(list.bytes), kb(list.maxBytes))}</span>
		</div>
		<ul>
			{#each list.files as f (f.name)}
				<li><button type="button" class="file" aria-pressed={open?.name === f.name} onclick={() => select(f.name)}><span class="mono">{f.name}</span><span class="cap">{kb(f.size)}</span></button></li>
			{/each}
		</ul>
		<p class="help">{t.indexHelp}</p>
	{/if}

	{#if error}<p class="help error" role="alert">{error}</p>{/if}

	{#if open}
		<div class="field">
			<div class="title"><label for="note-text">{t.text}</label><span class="cap mono">{open.name}</span></div>
			{#key open.name}
				<MarkdownEditor id="note-text" label={t.editor} path="" value={text} onchange={(value) => (text = value)} />
			{/key}
			{#if limit}<span class="help" class:error={size > limit}>{t.size(kb(size), kb(limit))}</span>{/if}
		</div>
		{#if gone || blocked}
			<div class="banner error" role="alert" {@attach inView}>
				<Icon name="warn" /><b class="grow">{gone ? t.gone : t.blocked}</b>
				<button type="button" class="btn danger small" onclick={() => show(null)}>{t.discard}</button>
			</div>
		{:else if conflict}
			<div class="banner error" role="alert" {@attach inView}>
				<Icon name="warn" /><b class="grow">{t.conflict}</b>
				<button type="button" class="btn secondary small" disabled={busy} onclick={reload}>{m.editor.reload}</button>
				<button type="button" class="btn danger small" disabled={busy} onclick={() => save(true)}>{m.editor.overwrite}</button>
			</div>
		{:else if confirming}
			<div class="actions" role="alert">
				<span class="grow">{t.removeAsk(open.name)}</span>
				<button type="button" class="btn ghost small" onclick={() => (confirming = false)}>{t.cancel}</button>
				<button type="button" class="btn danger small" disabled={busy} onclick={remove}>{t.removeYes}</button>
			</div>
		{:else}
			<div class="actions">
				<button type="button" class="btn ghost small" disabled={busy} onclick={() => (confirming = true)}>{t.remove}</button>
				<button type="button" class="btn primary small" disabled={busy || !edited} onclick={() => save()}>{t.save}</button>
			</div>
		{/if}
	{/if}
</section>

<style>
	.notes { display: flex; flex-direction: column; gap: 16px; min-width: 0; }
	.none { display: grid; gap: 8px; justify-items: start; }
	h2 { font-size: 16px; line-height: 24px; }
	.summary, .title { display: flex; align-items: baseline; justify-content: space-between; gap: 4px 12px; flex-wrap: wrap; }
	.summary code, .title .mono { overflow-wrap: anywhere; }
	.title label { font-size: 14px; line-height: 20px; font-weight: 600; }
	ul { list-style: none; margin: 0; padding: 0; border: 1px solid var(--bd); border-radius: var(--r-card); max-height: 240px; overflow: auto; }
	li + li { border-top: 1px solid var(--bd); }
	.file { display: flex; justify-content: space-between; align-items: center; gap: 12px; width: 100%; padding: 10px 14px; border: 0; background: none; color: inherit; text-align: left; cursor: pointer; }
	.file .mono { overflow-wrap: anywhere; }
	.file .cap { flex-shrink: 0; }
	.file:hover { background: var(--bg); }
	.file[aria-pressed='true'] { background: var(--prt); color: var(--pr); }
	.actions { display: flex; align-items: center; justify-content: flex-end; gap: 8px; flex-wrap: wrap; }
	.banner { align-items: center; flex-wrap: wrap; }
	.grow { flex: 1; min-width: 160px; overflow-wrap: anywhere; }
</style>
