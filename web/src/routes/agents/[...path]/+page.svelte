<script lang="ts">
	import { beforeNavigate } from '$app/navigation';
	import { page } from '$app/state';
	import { onMount } from 'svelte';
	import { AgentEditor } from '#lib/agents/editor.svelte.ts';
	import { sectionFor, type SetupSection } from '#lib/agents/wizard.ts';
	import AgentWorkbench from '#lib/components/AgentWorkbench.svelte';
	import NotesPanel from '#lib/components/NotesPanel.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import { m } from '#lib/messages/en.ts';
	import { toast, pageTitle } from '#lib/state.svelte.ts';

	const t = m.editor;
	const path = page.params.path ?? '';
	const folder = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : '.';
	const ed = new AgentEditor(path);
	// ?block=run opens a section directly ("Schedule it", Schedules, Approvals, Runs): block names map like problem paths.
	const asked = page.url.searchParams.get('block');
	const first = asked ? sectionFor({ path: asked, line: 0, message: '' }) : 'agent';
	let section = $state<SetupSection>(first === 'file' ? 'agent' : first);
	let trialBusy = $state(false);
	let noteDirty = $state(false);

	onMount(() => {
		ed.load();
		const stop = ed.watch();
		const keys = (e: KeyboardEvent) => {
			if ((e.ctrlKey || e.metaKey) && e.key === 's') {
				e.preventDefault();
				if (ed.dirty && !ed.saving) save();
			}
		};
		const unload = (e: BeforeUnloadEvent) => {
			if (ed.dirty || noteDirty) e.preventDefault();
		};
		window.addEventListener('keydown', keys);
		window.addEventListener('beforeunload', unload);
		return () => {
			stop();
			ed.dispose();
			window.removeEventListener('keydown', keys);
			window.removeEventListener('beforeunload', unload);
		};
	});

	beforeNavigate((nav) => {
		if ((ed.dirty || noteDirty) && !confirm(t.leave)) nav.cancel();
	});

	// A file reloaded from disk while clean: say so, quietly.
	let lastVersion = '';
	$effect(() => {
		const v = ed.version;
		if (lastVersion && v !== lastVersion && !ed.saving && !ed.dirty) toast(t.reloadedExternal);
		lastVersion = v;
	});

	async function save(force = false) {
		try {
			lastVersion = '';
			if (await ed.save(force)) toast(t.saved);
		} catch (e) {
			toast((e as Error).message);
		}
	}

	const name = $derived(ed.str(['identity', 'name']) || path.split('/').at(-1) || path);
</script>

<svelte:head><title>{pageTitle(name)}</title></svelte:head>

<div class="edit-agent">
	{#if ed.error}
		<div class="card missing">
			<div class="empty">
				<div class="icon"><Icon name="warn" size={24} /></div>
				<h1 class="h3">{t.notFound}</h1>
				<p class="mono">{path}</p>
				<a class="btn primary" href="/agents">{t.back}</a>
			</div>
		</div>
	{:else if ed.loading}
		<div class="card stack missing" aria-busy="true"><div class="skeleton" style="width:40%"></div><div class="skeleton"></div><div class="skeleton" style="width:60%"></div></div>
	{:else}
		<AgentWorkbench st={ed} title={name} primary={t.save} onprimary={() => save()} busy={ed.saving} ready={ed.dirty} {path} {folder} bind:section bind:trialBusy mcpSignIn={asked === 'capabilities.mcp'}>
			{#snippet actions()}
				{#if ed.dirty}<span class="badge warn">{t.unsaved}</span>{/if}
				<a class="btn secondary" href="/chat?agent={encodeURIComponent(path)}"><Icon name="chat" size={16} />{t.tryInChat}</a>
			{/snippet}
			{#snippet notes()}<NotesPanel {path} version={ed.version} active={section === 'notes'} bind:dirty={noteDirty} />{/snippet}
			{#if ed.conflict}
				<div class="banner error" role="alert">
					<Icon name="warn" />
					<div class="grow"><b>{t.conflictTitle}</b></div>
					<button class="btn secondary small" onclick={() => ed.reload()}>{t.reload}</button>
					<button class="btn danger small" onclick={() => save(true)}>{t.overwrite}</button>
				</div>
			{:else if ed.external}
				<div class="banner info" role="alert">
					<Icon name="warn" />
					<div class="grow"><b>{t.externalTitle}</b> {t.externalBody}</div>
					<button class="btn secondary small" onclick={() => ed.reload()}>{t.reload}</button>
				</div>
			{/if}
		</AgentWorkbench>
	{/if}
</div>

<style>
	.edit-agent { height: calc(100dvh - 64px); min-height: 0; display: flex; flex-direction: column; }
	.missing { margin: 28px; }
	.h3 { font-size: 16px; line-height: 24px; }
	.grow { flex: 1; }
	.banner { align-items: center; margin: 12px 28px 0; }
</style>
