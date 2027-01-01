<script lang="ts">
	import { goto } from '$app/navigation';
	import { onDestroy, onMount } from 'svelte';
	import { agentsApi } from '#lib/api/client.ts';
	import type { Problem, Template } from '#lib/api/types.ts';
	import { Manifest } from '#lib/agents/doc.ts';
	import { ManifestState } from '#lib/agents/editor.svelte.ts';
	import { pinned } from '#lib/agents/notes.ts';
	import { creationBlockers, loadDraft, saveDraft, targetPath, type SetupSection } from '#lib/agents/wizard.ts';
	import { RISK_CLASS, TOOL_INFO } from '#lib/agents/tools.ts';
	import AgentWorkbench from '#lib/components/AgentWorkbench.svelte';
	import FolderPicker from '#lib/components/editor/FolderPicker.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import { enabledProviders, pageTitle } from '#lib/state.svelte.ts';

	let templates = $state<Template[]>([]);
	let existing = $state<string[]>([]);
	const defaultFolder = 'agents'; // created with the first agent (M8.5-15)
	let template = $state('');
	let section = $state<SetupSection>('agent');
	let folder = $state(defaultFolder);
	let filename = $state<string | undefined>();
	let restored = $state(false);
	let loaded = $state(false);
	let loadError = $state('');
	let picking = $state(false);
	let saving = $state(false);
	let saveError = $state('');
	let saved = $state<string | null>(null);
	let savedWorked = $state(false);
	let importing = $state(false);
	let importText = $state('');
	let importProblems = $state<Problem[] | null>(null);
	let st = $state(new ManifestState(''));
	let trialBusy = $state(false);
	let worked = $state(false);
	let wb: ReturnType<typeof AgentWorkbench> | undefined = $state();

	const name = $derived(st.str(['identity', 'name']));
	const path = $derived(targetPath(folder, name || 'new-agent', filename));
	const providers = $derived(enabledProviders().map((p) => p.name));
	const blockers = $derived((void st.rev, creationBlockers(st.text, folder, existing, providers, filename)));

	async function load() {
		loadError = '';
		try {
			const [t, a] = await Promise.all([agentsApi.templates(), agentsApi.list()]);
			templates = t.templates;
			existing = a.agents.map((x) => x.path);
		} catch (e) {
			loadError = (e as Error).message;
		}
	}

	onMount(async () => {
		await load();
		const draft = loadDraft();
		if (draft) {
			st.dispose();
			folder = draft.folder;
			filename = draft.filename;
			st = new ManifestState(targetPath(folder, new Manifest(draft.text).str(['identity', 'name']) || 'new-agent', filename), draft.text);
			section = draft.section ?? 'agent';
			template = draft.template;
			restored = true;
		}
		loaded = true;
	});
	onDestroy(() => st.dispose());

	$effect(() => {
		void st.rev;
		if (loaded && template && !saved) saveDraft({ template, text: st.text, step: 1, section, folder, filename, tried: false });
	});
	$effect(() => {
		const state = st;
		void state.rev;
		state.path = path;
		if (template && !saved) state.scheduleCheck();
		return () => state.dispose();
	});

	function pick(t: Template) {
		st.dispose();
		folder = defaultFolder;
		filename = undefined;
		st = new ManifestState(targetPath(folder, new Manifest(t.text).str(['identity', 'name'])), t.text);
		template = t.name;
		section = 'agent'; restored = false; saveError = '';
	}
	function startOver() {
		if (trialBusy || saving) return;
		st.dispose();
		saveDraft(null);
		saved = null; savedWorked = false;
		template = ''; section = 'agent'; filename = undefined;
		restored = false; importing = false; importText = ''; importProblems = null;
		saveError = ''; st = new ManifestState('');
	}
	async function save() {
		if (saving || trialBusy) return;
		saving = true; saveError = '';
		try {
			const draft = await wb?.validated();
			if (!draft) return;
			await agentsApi.create(draft.destination, pinned(draft.text, draft.destination));
			savedWorked = worked; saveDraft(null); saved = draft.destination;
		} catch (e) {
			saveError = (e as Error).message;
		} finally { saving = false; }
	}

	async function checkImport() {
		const text = importText;
		const destination = targetPath(folder, new Manifest(text).str(['identity', 'name']) || 'imported');
		try {
			const result = await agentsApi.check(text, destination);
			if (text === importText) importProblems = result.problems;
		} catch (e) {
			if (text === importText) importProblems = [{ path: '', line: 0, message: (e as Error).message }];
		}
	}
	async function readImport(e: Event) {
		const file = (e.currentTarget as HTMLInputElement).files?.[0];
		if (!file) return;
		try { importText = await file.text(); await checkImport(); }
		catch (e) { saveError = (e as Error).message; }
	}
	async function saveImport() {
		if (saving) return;
		const n = new Manifest(importText).str(['identity', 'name']);
		if (!n) { saveError = 'The file needs identity.name.'; return; }
		saving = true; saveError = '';
		try {
			const destination = targetPath(folder, n);
			await agentsApi.create(destination, pinned(importText, destination));
			saveDraft(null); await goto(`/agents/${destination}`);
		} catch (e) { saveError = (e as Error).message; }
		finally { saving = false; }
	}
	const templateTools = (t: Template) => new Manifest(t.text).toolNames().filter(Boolean);

</script>

<svelte:head><title>{pageTitle('New agent')}</title></svelte:head>

<div class="new-agent">
	{#snippet loadBanner()}
		{#if loadError}<div class="banner error" role="alert"><span>{loadError}</span><button class="btn secondary small" onclick={load}>Retry</button></div>{/if}
	{/snippet}
	{#if template && !saved && !importing}
		<AgentWorkbench bind:this={wb} {st} title="New agent" primary="Create agent" onprimary={save} busy={saving} {path} {folder} {blockers}
			bind:section bind:error={saveError} bind:trialBusy bind:worked>
			{#snippet actions()}<button class="btn ghost" disabled={saving || trialBusy} onclick={startOver}>Start over</button>{/snippet}
			{#snippet file()}
				<label class="field"><span>File name</span><input class="input mono" value={filename ?? `${name || 'new-agent'}.yaml`} oninput={(e) => (filename = e.currentTarget.value)} disabled={saving} /></label>
				<div class="field"><span class="label">Manifest folder</span><div class="row"><code>{folder}</code><button class="btn secondary small" disabled={saving} onclick={() => (picking = true)}>Change folder</button></div></div>
			{/snippet}
			{@render loadBanner()}
			{#if restored}<div class="draft-note" role="status">Your draft is back where you left it.</div>{/if}
		</AgentWorkbench>
	{:else}
		<header class="head">
			<h1>New agent</h1>
			{#if importing || saved}<div class="row"><button class="btn ghost" disabled={saving} onclick={startOver}>Start over</button></div>{/if}
		</header>
		{@render loadBanner()}
		{#if saved}
			<section class="card done">
				<Icon name="check" size={28} /><h2>{savedWorked ? 'Your agent works' : 'Your agent is saved'}</h2>
				<p class="sm mu">Saved as <code>{saved}</code>.</p>
				<div class="row"><a class="btn primary" href="/chat?agent={encodeURIComponent(saved)}"><Icon name="chat" size={16} />Open in chat</a><a class="btn secondary" href="/agents/{saved}">Open in the editor</a><a class="btn secondary" href="/agents/{saved}?block=run">Schedule it</a></div>
			</section>
		{:else if importing}
			<section class="import stack">
				<h2>Import YAML</h2>
				<label class="field"><span>File</span><input type="file" accept=".yaml,.yml" onchange={readImport} /></label>
				<label class="field"><span>Or paste it</span><textarea class="input mono" rows="14" bind:value={importText} onchange={checkImport}></textarea></label>
				<div class="row"><span class="label">Save in</span><code>{targetPath(folder, new Manifest(importText).str(['identity', 'name']) || 'imported')}</code><button class="btn ghost small" onclick={() => (picking = true)}>Change folder</button></div>
				{#if importProblems?.length}<ul class="problems">{#each importProblems as p, i (i)}<li>{p.message}</li>{/each}</ul>{:else if importProblems}<p class="help">The manifest is valid.</p>{/if}
				{#if saveError}<p class="help error" role="alert">{saveError}</p>{/if}
				<div class="row"><button class="btn secondary" onclick={startOver}>Back</button><button class="btn primary" disabled={saving || !importText.trim()} onclick={saveImport}>Save and open</button></div>
			</section>
		{:else if !template}
			<section class="start">
				<h2>Start from</h2>
				{#if !loaded}<p class="sm mu">Loading templates…</p>{/if}
				<div class="templates" role="group" aria-label="Start from">
					{#each templates as t (t.name)}
						<button class="tpl" onclick={() => pick(t)}><b>{t.title}</b><span class="sm mu">{t.about}</span><span class="row">{#each templateTools(t) as tool (tool)}<span class="badge {RISK_CLASS[TOOL_INFO[tool]?.risk ?? 'none']}">{tool}</span>{/each}</span></button>
					{/each}
					<button class="tpl" onclick={() => { importing = true; folder = defaultFolder; }}><b>Import YAML</b><span class="sm mu">Use an existing manifest.</span></button>
				</div>
			</section>
		{/if}
	{/if}
</div>
<FolderPicker bind:open={picking} current={folder} onpick={(p) => (folder = p === '.' ? '.' : p.replace(/^\.\//, ''))} />

<style>
	.new-agent { height: calc(100dvh - 64px); min-height: 0; display: flex; flex-direction: column; }
	.head { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 20px 28px; border-bottom: 1px solid var(--bd); flex-shrink: 0; }
	.head h1 { font-size: 24px; line-height: 32px; }
	.start, .import { padding: 28px; overflow: auto; }
	.start h2 { margin-bottom: 20px; }
	.templates { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; }
	.tpl { display: flex; flex-direction: column; gap: 10px; text-align: left; padding: 18px; border-radius: var(--r-card); border: 1px solid var(--bd); background: var(--sf); cursor: pointer; }
	.tpl:hover { border-color: var(--pr); }
	.import { max-width: 880px; }
	.import textarea { height: auto; min-height: 240px; padding: 12px; resize: vertical; }
	.draft-note { font-size: 13px; line-height: 20px; padding: 8px 28px; border-bottom: 1px solid var(--bd); background: var(--prt); color: var(--pr); }
	.done { margin: 28px; max-width: 760px; display: flex; flex-direction: column; gap: 16px; align-items: flex-start; }
	.done > :global(svg) { color: var(--ok); }
	@media (max-width: 760px) {
		.head { padding: 16px; flex-wrap: wrap; }
		.head h1 { font-size: 22px; }
		.head .btn { padding: 0 12px; }
		.templates { grid-template-columns: minmax(0, 1fr); }
		.start, .import { padding: 20px 16px; }
	}
</style>
