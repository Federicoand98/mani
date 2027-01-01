<script lang="ts">
	import { goto } from '$app/navigation';
	import { outline } from '../agents/draft.ts';
	import { agentHref } from '../agents/files.ts';
	import { pinned } from '../agents/notes.ts';
	import { loadDraft, saveDraft } from '../agents/wizard.ts';
	import { agentsApi } from '../api/client.ts';
	import type { AgentDraft } from '../api/types.ts';
	import { BUILDER } from '../chat/agents.ts';
	import { m } from '../messages/en.ts';
	import Icon from './Icon.svelte';

	// An agent that agent-builder proposed (M8.5-19): nothing is on disk until Save.
	// saved: its file is in the folder, and mention calls it. replaced: a newer
	// draft of the same agent took its place. trial: shown inside the workbench, which
	// is holding another agent.
	let {
		draft,
		saved = false,
		mention = '',
		replaced = false,
		trial = false,
		onsaved
	}: { draft: AgentDraft; saved?: boolean; mention?: string; replaced?: boolean; trial?: boolean; onsaved?: () => void } = $props();

	const t = m.draft;
	const ACCESS: Record<string, string> = { allow: 'ok', ask: 'warn', deny: 'muted' };
	const shown = $derived(outline(draft.text));
	let savedHere = $state(false);
	let saving = $state(false);
	let error = $state('');
	let asking = $state(false); // whether to replace the unsaved agent of the workbench
	const isSaved = $derived(saved || savedHere);

	async function save() {
		if (saving) return;
		saving = true;
		error = '';
		try {
			await agentsApi.create(draft.path, pinned(draft.text, draft.path));
			savedHere = true;
			onsaved?.();
		} catch (e) {
			error = (e as Error).message;
		} finally {
			saving = false;
		}
	}

	function openInWorkbench(replace = false) {
		const other = loadDraft();
		if (other && other.text !== draft.text && !replace) {
			asking = true;
			return;
		}
		saveDraft({ template: BUILDER, text: draft.text, folder: draft.path.slice(0, draft.path.lastIndexOf('/')), step: 1, section: 'agent', tried: false });
		goto('/agents/new');
	}
</script>

<section class="draft" aria-label={t.label(draft.name)}>
	<header>
		<Icon name="agent" size={16} />
		<b class="name">{draft.name}</b>
		{#if replaced}<span class="badge muted">{t.replaced}</span>
		{:else if isSaved}<span class="badge ok">{t.saved}</span>
		{:else}<span class="badge">{t.badge}</span>{/if}
	</header>
	{#if replaced}
		<p class="cap">{t.replacedBody}</p>
	{:else}
		{#if draft.summary}<p>{draft.summary}</p>{/if}
		{#if shown}
			{#if shown.triggers.length}
				<div class="banner info">
					<Icon name="clock" />
					<span><b>{t.runsAlone}:</b> {shown.triggers.join(', ')}.{#if !isSaved}{' '}{t.startsOnSave}{/if}</span>
				</div>
			{/if}
			<div>
				<div class="cap label">{t.tools}</div>
				{#if shown.tools.length}
					<ul class="tools">
						{#each shown.tools as tool, i (i)}
							<li>
								<b class="mono">{tool.name}</b>
								<span class="about">{tool.about}</span>
								<span class="badge {ACCESS[tool.access] ?? ''}">{t.access[tool.access] ?? tool.access}</span>
							</li>
						{/each}
					</ul>
				{:else}<p class="cap">{t.noTools}</p>{/if}
			</div>
			<dl>
				<div><dt class="cap">{t.folder}</dt><dd class:mono={!!shown.folder}>{shown.folder || t.thisFolder}</dd></div>
				<div><dt class="cap">{t.model}</dt><dd class="mono">{shown.model}</dd></div>
				{#if shown.calls.length}<div><dt class="cap">{t.calls}</dt><dd>{shown.calls.join(', ')}</dd></div>{/if}
			</dl>
		{:else}
			<div class="banner error" role="alert"><Icon name="warn" /><span>{t.unreadable}</span></div>
		{/if}
		{#if draft.assumptions.length}
			<div>
				<div class="cap label">{t.assumptions}</div>
				<ul class="assumed">{#each draft.assumptions as a, i (i)}<li>{a}</li>{/each}</ul>
			</div>
		{/if}
		{#if shown?.prompt}<details><summary>{t.instructions}</summary><pre>{shown.prompt}</pre></details>{/if}
		<details><summary>{t.yaml}</summary><pre class="mono">{draft.text}</pre></details>

		{#if isSaved}
			<p class="done" role="status">{t.savedAs} <code>{draft.path}</code>. {t.callIt} <code>@{mention || draft.name}</code>.</p>
			<div class="row"><a class="btn secondary small" href={agentHref(draft.path)}>{t.workbench}</a></div>
		{:else if asking}
			<div class="row" role="alert">
				<span class="grow">{t.unsaved}</span>
				<button class="btn ghost small" onclick={() => (asking = false)}>{t.keep}</button>
				<button class="btn secondary small" onclick={() => openInWorkbench(true)}>{t.replace}</button>
			</div>
		{:else}
			{#if error}<p class="help error" role="alert">{error}</p>{/if}
			<div class="row">
				{#if !trial}<button class="btn secondary small" disabled={saving} onclick={() => openInWorkbench()}>{t.workbench}</button>{/if}
				<button class="btn primary small" disabled={saving || !shown} onclick={save}>{saving ? t.saving : t.save}</button>
			</div>
		{/if}
	{/if}
</section>

<style>
	.draft {
		max-width: 760px;
		width: 100%;
		margin: 0 auto;
		border: 1px solid var(--pr);
		border-radius: 12px;
		background: var(--sf);
		padding: 14px 16px;
		display: flex;
		flex-direction: column;
		gap: 12px;
		font-size: 14px;
	}
	header {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.name {
		flex: 1;
		min-width: 0;
		overflow-wrap: anywhere;
	}
	p {
		margin: 0;
		overflow-wrap: anywhere;
	}
	.label {
		margin-bottom: 4px;
	}
	ul {
		margin: 0;
		padding: 0;
		list-style: none;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.assumed {
		list-style: disc;
		padding-left: 18px;
	}
	.tools li {
		display: flex;
		align-items: baseline;
		gap: 8px;
	}
	.about {
		flex: 1;
		min-width: 0;
		color: var(--mu);
		font-size: 13px;
		overflow-wrap: anywhere;
	}
	dl {
		margin: 0;
		display: flex;
		flex-wrap: wrap;
		gap: 8px 24px;
	}
	dd {
		margin: 0;
		overflow-wrap: anywhere;
	}
	details summary {
		cursor: pointer;
		font-size: 13px;
		font-weight: 600;
	}
	pre {
		margin: 6px 0 0;
		padding: 10px 12px;
		background: var(--sk);
		border-radius: 8px;
		font-size: 12.5px;
		line-height: 19px;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		max-height: 280px;
		overflow: auto;
	}
	.row {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: 8px;
		flex-wrap: wrap;
	}
	.grow {
		flex: 1;
		min-width: 200px;
	}
</style>
