<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { Problem } from '#lib/api/types.ts';
	import { Manifest } from '#lib/agents/doc.ts';
	import type { ManifestState } from '#lib/agents/editor.svelte.ts';
	import { MAIN_SECTIONS, ADVANCED_SECTIONS, NOTES_SECTION, sectionFor, type SetupSection } from '#lib/agents/wizard.ts';
	import AgentSetup from '#lib/components/AgentSetup.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import ResizablePanels from '#lib/components/ResizablePanels.svelte';
	import TrialChat from '#lib/components/TrialChat.svelte';
	import YamlPanel from '#lib/components/editor/YamlPanel.svelte';
	import { m } from '#lib/messages/en.ts';

	let {
		st, title, primary, onprimary, busy = false, ready, path, folder, blockers = [],
		section = $bindable('agent'), error = $bindable(''), trialBusy = $bindable(false), worked = $bindable(false),
		file, notes, actions, children, mcpSignIn = false
	}: {
		st: ManifestState;
		title: string;
		primary: string;
		onprimary: () => void | Promise<void>;
		busy?: boolean;
		/** When given, it alone enables the primary button: editing a saved file may save one with problems. */
		ready?: boolean;
		path: string;
		folder: string;
		blockers?: string[];
		section?: SetupSection;
		error?: string;
		trialBusy?: boolean;
		worked?: boolean;
		file?: Snippet;
		/** The Notes tab of a saved agent; it stays mounted, so an edit survives a look at another tab. */
		notes?: Snippet;
		actions?: Snippet;
		children?: Snippet;
		mcpSignIn?: boolean;
	} = $props();

	let fieldErrors = $state<string[]>([]);
	let preview = $state<'trial' | 'yaml'>('trial');
	let trial = $state<{ text: string; folder: string; path: string; epoch: number } | null>(null);
	let starting = $state(false);
	let workedText = $state('');
	let workedFolder = $state('');
	let epoch = 0;
	// CodeMirror loads on the first visit to the YAML tab, then stays mounted.
	let yamlOpened = $state(false);
	let yaml: { gotoLine(n: number): void } | undefined = $state();
	// A line to show: applied after the YAML pane is visible and CodeMirror has loaded.
	let pendingLine = $state(0);
	// On a phone only one pane shows: the YAML lives in the right one.
	let pane = $state<'edit' | 'try'>('edit');
	$effect(() => { if (preview === 'yaml') yamlOpened = true; });
	$effect(() => {
		if (preview !== 'yaml') pendingLine = 0;
		else if (yaml && pendingLine) { yaml.gotoLine(pendingLine); pendingLine = 0; }
	});
	const toLine = $derived(preview === 'yaml' || !st.parses);
	function showYaml(line = 0) {
		preview = 'yaml'; pane = 'try'; pendingLine = line;
	}

	const advancedSections = $derived(file ? ADVANCED_SECTIONS : ADVANCED_SECTIONS.filter(([key]) => key !== 'file'));
	const advanced = $derived(advancedSections.some(([key]) => key === section));
	const tabs = $derived(advanced ? advancedSections : notes ? [...MAIN_SECTIONS, NOTES_SECTION] : MAIN_SECTIONS);
	const fields = $derived(section === 'file' || section === 'notes' ? null : section);
	let notesOpened = $state(false);
	$effect(() => { if (section === 'notes') notesOpened = true; });
	const invalid = $derived(blockers.length > 0 || fieldErrors.length > 0 || st.problems.length > 0 || !!st.checkError);
	const staleTrial = $derived(trial !== null && (trial.text !== st.text || trial.folder !== folder));
	$effect(() => { worked = workedText !== '' && workedText === st.text && workedFolder === folder; });

	/** The manifest as it stands, checked by mani; null while anything blocks it. */
	export async function validated() {
		if (blockers.length || fieldErrors.length) return null;
		const state = st, text = state.text, destination = path, trialFolder = folder;
		await state.check();
		if (state !== st || text !== st.text || destination !== path) {
			error = 'Settings changed during validation. Try again.';
			return null;
		}
		if (state.checkError || state.problems.length) return null;
		return { text, destination, folder: trialFolder };
	}
	function fix(p: Problem) {
		if (toLine) return showYaml(p.line || 1);
		const next = sectionFor(p);
		// Without a File section, a problem of the file itself has no tab: show the agent.
		section = next === 'file' && !file ? 'agent' : next;
	}
	async function startTrial() {
		if (trialBusy || starting) return;
		starting = true; error = '';
		try {
			const draft = await validated();
			if (draft) {
				trial = { text: draft.text, folder: draft.folder, path: draft.destination, epoch: ++epoch };
				workedText = ''; workedFolder = ''; preview = 'trial';
			}
		} finally { starting = false; }
	}

	function tabKey(e: KeyboardEvent, key: SetupSection) {
		if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return;
		e.preventDefault();
		const index = tabs.findIndex(([value]) => value === key);
		const next = e.key === 'Home' ? 0 : e.key === 'End' ? tabs.length - 1 : (index + (e.key === 'ArrowRight' ? 1 : -1) + tabs.length) % tabs.length;
		section = tabs[next][0];
		document.getElementById(`setup-tab-${tabs[next][0]}`)?.focus();
	}
	function previewKey(e: KeyboardEvent) {
		if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return;
		e.preventDefault();
		preview = e.key === 'Home' ? 'trial' : e.key === 'End' ? 'yaml' : preview === 'trial' ? 'yaml' : 'trial';
		document.getElementById(`preview-tab-${preview}`)?.focus();
	}
</script>

<header class="head">
	<h1>{title}</h1>
	<div class="row">
		{@render actions?.()}
		<button class="btn primary" disabled={busy || !(ready ?? !(invalid || st.checking || trialBusy || starting))} onclick={onprimary}>{busy ? 'Saving…' : primary}</button>
	</div>
</header>
{@render children?.()}
{#if error}<p class="error-line help error" role="alert">{error}</p>{/if}
<ResizablePanels bind:mobile={pane}>
	{#snippet left()}
		{#if advanced}<div class="advanced-back"><button class="btn ghost small" onclick={() => (section = 'agent')}><Icon name="back" size={16} />Agent settings</button></div>{/if}
		<div class="tabs" role="tablist" aria-label={advanced ? 'Advanced options' : 'Agent settings'}>
			{#each tabs as [key, label] (key)}
				<button role="tab" id="setup-tab-{key}" aria-controls="setup-panel" aria-selected={section === key} tabindex={section === key ? 0 : -1} onclick={() => (section = key)} onkeydown={(e) => tabKey(e, key)}>{label}</button>
			{/each}
		</div>
		<div class="form-scroll" id="setup-panel" role="tabpanel" aria-labelledby="setup-tab-{section}">
			{#if !st.parses && st.text}<div class="banner error parse"><Icon name="warn" /><span>{m.editor.noParse}</span><button class="btn secondary small" onclick={() => showYaml()}>{m.editor.editAsYaml}</button></div>{/if}
			<fieldset disabled={busy || !st.parses} hidden={!fields}>
				<AgentSetup ed={st} section={fields ?? 'agent'} onerrors={(errors) => (fieldErrors = errors)} {mcpSignIn} />
			</fieldset>
			{#if section === 'file' && file}<div class="file-panel stack">{@render file()}</div>{/if}
			{#if notes && notesOpened}<div hidden={section !== 'notes'}>{@render notes()}</div>{/if}
			{#if blockers.length || fieldErrors.length || st.problems.length || st.checkError}
				<div class="validation" role="status">
					{#each [...blockers, ...fieldErrors] as message, i (i)}<p>{message}</p>{/each}
					{#if st.checkError}<p>{st.checkError}</p><button class="btn secondary small" onclick={() => st.check()}>Retry validation</button>{/if}
					{#each st.problems as p, i (i)}<div><span>{p.message}</span><button class="btn ghost small" onclick={() => fix(p)}>{toLine ? m.editor.goToLine : 'Fix'}</button></div>{/each}
				</div>
			{/if}
		</div>
		<footer class="editor-footer"><button class="btn ghost small" aria-expanded={advanced} onclick={() => (section = advanced ? 'agent' : 'output')}><Icon name="sliders" size={16} />Advanced options</button><span class="cap mono" title={path}>{path}</span></footer>
	{/snippet}
	{#snippet right()}
		<div class="preview-head">
			<div class="tabs" role="tablist" aria-label="Preview mode">
				<button role="tab" id="preview-tab-trial" aria-controls="trial-preview" aria-selected={preview === 'trial'} tabindex={preview === 'trial' ? 0 : -1} onclick={() => (preview = 'trial')} onkeydown={previewKey}>Try agent</button>
				<button role="tab" id="preview-tab-yaml" aria-controls="yaml-preview" aria-selected={preview === 'yaml'} tabindex={preview === 'yaml' ? 0 : -1} onclick={() => (preview = 'yaml')} onkeydown={previewKey}>YAML</button>
			</div>
			{#if trial}<button class="btn ghost small" disabled={trialBusy || invalid || st.checking || starting} onclick={startTrial}>{staleTrial ? 'Apply changes' : 'Clear'}</button>{/if}
		</div>
		<div class="trial-preview" id="trial-preview" role="tabpanel" aria-labelledby="preview-tab-trial" hidden={preview !== 'trial'}>
			{#if trial}
				{#if staleTrial}<p class="trial-note">Settings changed. Apply changes for a new trial.</p>{/if}
				{#key trial.epoch}
					{@const snapshot = trial}
					<TrialChat text={snapshot.text} folder={snapshot.folder} path={snapshot.path} who={new Manifest(snapshot.text).str(['identity', 'name'])} onbusy={(b) => (trialBusy = b)} onworked={() => { workedText = snapshot.text; workedFolder = snapshot.folder; }} />
				{/key}
				{#if worked}<p class="trial-note success" role="status">Your agent works.</p>{/if}
			{:else}
				<div class="trial-empty"><Icon name="agent" size={28} /><button class="btn primary" disabled={invalid || st.checking || starting} onclick={startTrial}>{starting ? 'Starting…' : 'Start trial'}</button><p class="help">Tools run for real. Trial history is not saved.</p></div>
			{/if}
		</div>
		<div class="yaml-preview" id="yaml-preview" role="tabpanel" aria-labelledby="preview-tab-yaml" hidden={preview !== 'yaml'}>
			{#if yamlOpened}<YamlPanel text={st.text} problems={st.problems} onchange={(x) => st.setText(x)} bind:ref={yaml} />{/if}
		</div>
	{/snippet}
</ResizablePanels>

<style>
	[hidden] { display: none !important; }
	.head { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 20px 28px; border-bottom: 1px solid var(--bd); flex-shrink: 0; }
	.head h1 { font-size: 24px; line-height: 32px; }
	.tabs { display: flex; flex-shrink: 0; gap: 22px; border-bottom: 1px solid var(--bd); padding: 0 28px; overflow-x: auto; }
	.tabs button { background: none; border: 0; border-bottom: 2px solid transparent; padding: 15px 0 13px; font-size: 14px; line-height: 20px; font-weight: 600; color: var(--mu); white-space: nowrap; cursor: pointer; }
	.tabs button[aria-selected='true'] { border-color: var(--pr); color: var(--pr); }
	.form-scroll { flex: 1; min-height: 0; overflow: auto; padding: 24px 28px; scrollbar-gutter: stable; }
	fieldset { border: 0; margin: 0; padding: 0; min-width: 0; }
	.editor-footer { padding: 12px 20px; display: flex; align-items: center; justify-content: space-between; gap: 8px; border-top: 1px solid var(--bd); }
	.editor-footer .cap { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.advanced-back { padding: 10px 20px; border-bottom: 1px solid var(--bd); }
	.preview-head { display: flex; align-items: center; justify-content: space-between; border-bottom: 1px solid var(--bd); padding: 0 24px; gap: 10px; }
	.preview-head .tabs { border: 0; padding: 0; }
	.trial-preview, .yaml-preview { display: flex; flex-direction: column; flex: 1; min-height: 0; padding: 20px 24px; gap: 12px; }
	.trial-empty { margin: auto; display: flex; flex-direction: column; gap: 16px; align-items: center; text-align: center; max-width: 32ch; color: var(--mu); }
	.yaml-preview { overflow: auto; }
	.parse { margin-bottom: 20px; align-items: center; }
	.trial-note { font-size: 13px; line-height: 20px; color: var(--mu); }
	.success { color: var(--ok); }
	.validation { margin-top: 24px; font-size: 13px; line-height: 20px; color: var(--er); display: grid; gap: 8px; }
	.validation > div { display: flex; justify-content: space-between; align-items: center; gap: 8px; }
	.error-line { padding: 8px 28px; }
	@media (max-width: 760px) {
		.head { padding: 16px; flex-wrap: wrap; }
		.head h1 { font-size: 22px; }
		.head .btn { padding: 0 12px; }
		.tabs { padding: 0 16px; gap: 20px; }
		.form-scroll { padding: 20px 16px; }
		.editor-footer { padding: 10px 12px; }
		.preview-head { padding: 0 16px; }
		.trial-preview, .yaml-preview { padding: 16px; }
	}
</style>
