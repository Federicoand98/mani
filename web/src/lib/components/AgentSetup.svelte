<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { isMap, isNode, isSeq, visit } from 'yaml';
	import { agentsApi, api, secretsApi } from '../api/client.ts';
	import type { MCPTestResult, Secret } from '../api/types.ts';
	import { BUILTIN_TOOLS, Include, Manifest, type Path } from '../agents/doc.ts';
	import type { ManifestState } from '../agents/editor.svelte.ts';
	import { defaultNotesPath, setNotes } from '../agents/notes.ts';
	import { TOOL_INFO } from '../agents/tools.ts';
	import { m as t } from '../messages/en.ts';
	import { app } from '../state.svelte.ts';
	import Icon from './Icon.svelte';
	import MarkdownEditor from './MarkdownEditor.svelte';
	import NativeFolderInput from './NativeFolderInput.svelte';

	type Section = 'agent' | 'tools' | 'policy' | 'context' | 'output' | 'limits' | 'run' | 'records';
	type Kind = 'text' | 'number' | 'textarea' | 'lines' | 'schema' | 'env' | 'array' | 'password';
	let { ed, section, onerrors, mcpSignIn = false }: {
		ed: ManifestState;
		section: Section;
		onerrors?: (errors: string[]) => void;
		/** Opened from a "Needs sign-in": show Tools > MCP and test the remote servers, so Connect appears (M7-11). */
		mcpSignIn?: boolean;
	} = $props();

	let toolsTab = $state(untrack(() => mcpSignIn) ? 'mcp' : 'builtin');
	let policyTab = $state('access');
	let drafts = $state<Record<string, string>>({});
	let sources = $state<Record<string, string>>({});
	let errors = $state<Record<string, string>>({});
	let overrideName = $state('');
	let overrideError = $state('');
	let providerError = $state('');
	let modelError = $state('');
	let models = $state<string[]>([]);
	let modelsLoading = $state(false);
	let providerRetry = $state(0);
	let mcpModes = $state<Record<number, 'local' | 'remote'>>({});
	let mcpTests = $state<Record<string, MCPTestResult & { running?: boolean }>>({});
	let newHeaders = $state<Record<number, { name: string; value: string }>>({});
	let secrets = $state<Secret[]>([]);
	let secretsError = $state('');
	let secretForm = $state<{ name: string; value: string; error: string } | null>(null);
	type Connect = { busy?: boolean; needsClient?: boolean; clientId: string; clientSecret: string; authUrl?: string; waiting?: boolean; error?: string };
	let connects = $state<Record<string, Connect>>({});
	const polls = new Map<string, ReturnType<typeof setInterval>>();
	let destroyed = false;
	onDestroy(() => { destroyed = true; polls.forEach(clearInterval); });
	let modelRetry = $state(0);
	const provider = $derived(ed.str(['identity', 'provider']));
	const model = $derived(ed.str(['identity', 'model']));
	const NOTES_PATH: Path = ['context', 'notes', 'path'];
	const notesEnabled = $derived(ed.bool(['context', 'notes', 'enabled']));
	const connected = $derived(app.providers.some((p) => p.name === provider && p.enabled));
	const verdicts = $derived(ed.map(['policy', 'tools']));
	const fallback = $derived(String(verdicts.default ?? 'allow'));
	const structuredOutput = $derived(ed.has(['output', 'schema']) || !!drafts[key(['output', 'schema'])]?.trim());
	const knownTools = $derived([...new Set(ed.toolNames().filter((name) => name && name !== 'default'))]);
	const overrides = $derived(Object.keys(verdicts).filter((name) => name !== 'default' && !knownTools.includes(name)));
	const customTools = $derived(ed.list(['capabilities', 'tools']).flatMap((value, index) => {
		const name = typeof value === 'string' ? value : String((value as Record<string, unknown> | null)?.name ?? '');
		return !BUILTIN_TOOLS.includes(name) || (value && typeof value === 'object' && Object.keys(value).length > 1)
			? [{ index, name }] : [];
	}));
	const toolTabs = [['builtin', 'Built-in'], ['custom', 'Custom'], ['mcp', 'MCP'], ['subagents', 'Subagents']];
	const policyTabs = [['access', 'Tool access'], ['rules', 'Blocked calls'], ['redact', 'Masked output'], ['network', 'Network']];
	const choices = [['allow', 'Allow'], ['ask', 'Ask'], ['deny', 'Deny']];
	function key(path: Path) { return JSON.stringify(path); }
	const pathText = (path: Path) => path.map((part, i) => typeof part === 'number' ? `[${part}]` : `${i ? '.' : ''}${part}`).join('');
	const fieldId = (path: Path) => `setup-${path.map((part) => encodeURIComponent(String(part))).join('-')}`;
	const jsonKind = (kind: Kind) => kind === 'schema' || kind === 'env' || kind === 'array';
	const canonical = (path: Path) => {
		const node = ed.m.doc.getIn(path, true);
		return ed.has(path) ? JSON.stringify(isNode(node) ? node.toJSON() : node, (_name, value) => value instanceof Include ? `!include ${value.file}` : value, 2) ?? '' : '';
	};

	$effect(() => {
		void ed;
		untrack(() => { drafts = {}; sources = {}; errors = {}; overrideName = ''; overrideError = ''; });
	});

	$effect(() => {
		void ed.rev;
		for (const id of Object.keys(drafts)) {
			if (sources[id] !== canonical(JSON.parse(id))) {
				delete drafts[id];
				delete sources[id];
				delete errors[id];
			}
		}
	});

	$effect(() => {
		const notify = onerrors;
		const all = [...Object.values(errors), overrideError, providerError, modelError].filter(Boolean);
		untrack(() => notify?.(all));
	});

	$effect(() => {
		void providerRetry;
		if (app.providersLoaded) return;
		let active = true;
		providerError = '';
		api.providers().then((result) => {
			if (!active) return;
			app.providers = result.providers;
			app.providersLoaded = true;
		}, (error: unknown) => {
			if (active) providerError = `Providers: ${error instanceof Error ? error.message : String(error)}`;
		});
		return () => { active = false; };
	});

	$effect(() => {
		const name = provider;
		void modelRetry;
		const available = connected;
		let active = true;
		models = [];
		modelError = '';
		modelsLoading = available;
		if (available) api.models(name).then((result) => {
			if (active) { models = [...new Set(result.models)]; modelsLoading = false; }
		}, (error: unknown) => {
			if (active) { modelError = `Models: ${error instanceof Error ? error.message : String(error)}`; modelsLoading = false; }
		});
		return () => { active = false; };
	});

	function includes(path: Path): string[] {
		void ed.rev;
		const node = ed.m.doc.getIn(path, true);
		const files: string[] = [];
		if (isNode(node)) visit(node, { Scalar(_key, scalar) {
			if (scalar.value instanceof Include) files.push(scalar.value.file);
		} });
		return files;
	}

	function patch(m: Manifest, path: Path, value: unknown) {
		const node = m.doc.getIn(path, true);
		if (value && typeof value === 'object' && !Array.isArray(value) && isMap(node) && !Object.values(value).includes('')) {
			const next = value as Record<string, unknown>;
			for (const name of Object.keys(m.map(path))) if (!Object.hasOwn(next, name)) m.delete([...path, name]);
			for (const [name, child] of Object.entries(next)) patch(m, [...path, name], child);
		} else if (Array.isArray(value) && isSeq(node) && value.length && !value.includes('')) {
			for (let i = m.list(path).length - 1; i >= value.length; i--) m.removeAt(path, i);
			for (let i = 0; i < value.length; i++) {
				if (i >= m.list(path).length) m.push(path, value[i]);
				else patch(m, [...path, i], value[i]);
			}
		} else if (canonicalFor(m, path) !== JSON.stringify(value)) m.set(path, value);
	}

	function canonicalFor(m: Manifest, path: Path) {
		const node = m.doc.getIn(path, true);
		return JSON.stringify(isNode(node) ? node.toJSON() : node);
	}

	function set(path: Path, value: unknown) {
		change(path, (m) => {
			// A scalar tool reference becomes a mapping only when its fields are edited.
			if (path[0] === 'capabilities' && path[1] === 'tools' && typeof path[2] === 'number' && path.length > 3) {
				const parent = path.slice(0, 3);
				if (typeof m.get(parent) === 'string') m.set(parent, { name: m.str(parent) });
			}
			// Emptying the only field of a subagent must not remove the subagent.
			if (value === '' && path[1] === 'subagents' && path.length === 4) return m.clear(path);
			patch(m, path, value);
		});
	}

	/** Applies an edit that leaves a manifest that parses, or shows why not at path. */
	function change(path: Path, apply: (m: Manifest) => void) {
		try {
			const candidate = new Manifest(ed.text);
			apply(candidate);
			if (!candidate.ok) throw new Error(candidate.errors[0]);
			ed.edit(apply);
			delete errors[key(path)];
		} catch (error) {
			errors[key(path)] = `${pathText(path)}: ${error instanceof Error ? error.message : String(error)}`;
		}
	}

	function input(path: Path, value: string, kind: Kind, invalid = false) {
		const id = key(path);
		if (jsonKind(kind) || kind === 'lines' || kind === 'number') {
			drafts[id] = value;
			sources[id] = canonical(path);
		}
		try {
			if (invalid) throw new Error('Enter a non-negative whole number.');
			if (jsonKind(kind)) {
				if (!value.trim()) {
					set(path, null);
					sources[id] = canonical(path);
					return;
				}
				const parsed: unknown = JSON.parse(value);
				if (kind === 'array') {
					if (!Array.isArray(parsed) || parsed.some((v) => typeof v !== 'string')) throw new Error('Use a JSON array of strings.');
				} else {
					if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('Use a JSON object.');
					if (kind === 'env' && Object.values(parsed).some((v) => typeof v !== 'string')) throw new Error('Environment values must be strings.');
					if (kind === 'schema' && (parsed as Record<string, unknown>).type !== 'object') throw new Error('Schema type must be "object".');
				}
				set(path, parsed);
			} else if (kind === 'number') set(path, value === '' ? null : Number(value));
			else if (kind === 'lines') set(path, value.split('\n').map((v) => v.trim()).filter(Boolean));
			else set(path, value);
			if (Object.hasOwn(drafts, id)) sources[id] = canonical(path);
		} catch (error) {
			errors[id] = `${pathText(path)}: ${error instanceof Error ? error.message : String(error)}`;
		}
	}

	/** A field an agent file replaces still shows while it holds something to fix. */
	function filled(path: Path): boolean {
		void ed.rev;
		return !!errors[key(path)] || ed.list(path).length > 0 || ed.str(path) !== '';
	}
	function display(path: Path, kind: Kind): string | number {
		void ed.rev;
		if (drafts[key(path)] !== undefined) return drafts[key(path)];
		if (jsonKind(kind)) return canonical(path);
		if (kind === 'number') return ed.num(path);
		if (kind === 'lines') return ed.strings(path).join('\n');
		if (path[0] === 'capabilities' && path[1] === 'tools' && path[3] === 'name' && typeof ed.m.get(path.slice(0, 3)) === 'string') return ed.str(path.slice(0, 3));
		return ed.str(path);
	}

	function add(path: Path, value: unknown) {
		ed.edit((m) => m.push(path, value));
	}

	function remove(path: Path, index: number) {
		ed.edit((m) => m.removeAt(path, index));
		if (path[1] === 'mcp') {
			const byIndex = <T,>(values: Record<number, T>) => Object.fromEntries(Object.entries(values).flatMap(([i, value]) =>
				+i === index ? [] : [[+i > index ? +i - 1 : +i, value]]));
			mcpModes = byIndex(mcpModes);
			newHeaders = byIndex(newHeaders);
		}
		// Indexed drafts follow their entry when an earlier row is removed.
		const shift = <T,>(values: Record<string, T>) => Object.fromEntries(Object.entries(values).flatMap(([id, value]) => {
			const p: Path = JSON.parse(id);
			if (!path.every((part, i) => p[i] === part) || typeof p[path.length] !== 'number') return [[id, value]];
			const n = p[path.length] as number;
			if (n === index) return [];
			if (n > index) p[path.length] = n - 1;
			return [[key(p), value]];
		}));
		drafts = shift(drafts);
		sources = shift(sources);
		errors = shift(errors);
	}

	function setBuiltin(name: string, included: boolean) {
		if (included) ed.edit((m) => m.setTool(name, true));
		else remove(['capabilities', 'tools'], ed.toolNames().indexOf(name));
	}

	function outputFormat(structured: boolean) {
		const path = ['output', 'schema'];
		if (structured) set(path, { type: 'object', properties: {} });
		else {
			set(path, null);
			delete drafts[key(path)];
			delete sources[key(path)];
			delete errors[key(path)];
		}
	}

	function addOverride() {
		const name = overrideName.trim();
		if (!name || name === 'default' || Object.hasOwn(verdicts, name) || knownTools.includes(name)) {
			overrideError = 'Choose a unique tool name.';
			return;
		}
		set(['policy', 'tools', name], fallback);
		overrideName = '';
		overrideError = '';
	}

	// --- MCP servers ---
	const VAR = /\$\{([A-Za-z_][A-Za-z0-9_]*)\}/g;
	const mcpMode = (index: number) => mcpModes[index] ?? (ed.str(['capabilities', 'mcp', index, 'url']) ? 'remote' : 'local');
	const headerVars = (index: number) => [...new Set(Object.values(ed.map(['capabilities', 'mcp', index, 'headers']))
		.flatMap((value) => [...String(value ?? '').matchAll(VAR)].map((m) => m[1])))];

	$effect(() => {
		if (section === 'tools' && toolsTab === 'mcp') untrack(loadSecrets);
	});

	// Once, when the file has loaded: the servers are known only then.
	let signInTested = false;
	$effect(() => {
		if (!mcpSignIn || signInTested) return;
		const servers = ed.list(['capabilities', 'mcp']);
		if (!servers.length) return;
		signInTested = true;
		untrack(() => servers.forEach((_, index) => {
			const name = ed.str(['capabilities', 'mcp', index, 'name']);
			if (name && mcpMode(index) === 'remote') testMcp(name);
		}));
	});

	let secretsEpoch = 0;
	function loadSecrets() {
		const epoch = ++secretsEpoch;
		secretsApi.list().then((result) => { if (epoch === secretsEpoch) { secrets = result.secrets; secretsError = ''; } },
			(error: unknown) => { if (epoch === secretsEpoch) secretsError = t.mcp.secretsError(error instanceof Error ? error.message : String(error)); });
	}

	function setMode(index: number, mode: 'local' | 'remote') {
		const p = ['capabilities', 'mcp', index];
		mcpModes[index] = mode;
		delete mcpTests[ed.str([...p, 'name'])];
		for (const name of ['args', 'url']) { delete drafts[key([...p, name])]; delete sources[key([...p, name])]; delete errors[key([...p, name])]; }
		ed.edit((m) => {
			for (const name of mode === 'remote' ? ['command', 'args'] : ['url', 'headers']) m.delete([...p, name]);
			if (mode === 'remote' && ['none', 'write'].includes(m.str([...p, 'risk']))) m.delete([...p, 'risk']);
		});
	}

	function addHeader(index: number) {
		const draft = newHeaders[index];
		const name = draft?.name.trim() ?? '';
		if (!name || !draft.value) return;
		set(['capabilities', 'mcp', index, 'headers', name], draft.value);
		newHeaders[index] = { name: '', value: '' };
	}

	async function saveSecret() {
		const form = secretForm;
		if (!form?.value) return;
		try {
			await secretsApi.set(form.name, form.value);
			if (secretForm?.name === form.name) secretForm = null;
			loadSecrets();
			ed.scheduleCheck();
		} catch (error) {
			if (secretForm?.name === form.name) secretForm.error = error instanceof Error ? error.message : String(error);
		}
	}

	async function testMcp(name: string) {
		mcpTests[name] = { ok: false, tools: [], running: true };
		try {
			mcpTests[name] = await agentsApi.testMcp({ text: ed.text, path: ed.path, server: name });
		} catch (error) {
			mcpTests[name] = { ok: false, tools: [], error: error instanceof Error ? error.message : String(error) };
		}
	}

	function stopPoll(name: string) {
		clearInterval(polls.get(name));
		polls.delete(name);
	}

	// Connect registers mani with the server's auth server; the sign-in happens in
	// another tab, and its callback on 127.0.0.1 stores the token (M7-11).
	async function connectMcp(name: string) {
		const c = connects[name] ?? { clientId: '', clientSecret: '' };
		stopPoll(name);
		connects[name] = { ...c, busy: true, error: '', authUrl: undefined, waiting: false };
		try {
			const manual = c.needsClient && c.clientId;
			const input = { text: ed.text, path: ed.path, server: name, ...(manual ? { clientId: c.clientId, clientSecret: c.clientSecret } : {}) };
			const res = await agentsApi.connectMcp(input);
			if (res.needsClient) {
				connects[name] = { ...c, needsClient: true, error: c.needsClient ? res.error : '' };
			} else if (res.authUrl && res.id) {
				connects[name] = { ...c, needsClient: false, authUrl: res.authUrl, waiting: true };
				if (destroyed) return;
				window.open(res.authUrl, '_blank', 'noopener');
				const id = res.id;
				polls.set(name, setInterval(() => pollConnect(name, id), 1000));
			} else {
				connects[name] = { ...c, error: res.error || t.mcp.failed };
			}
		} catch (error) {
			connects[name] = { ...c, error: error instanceof Error ? error.message : String(error) };
		}
	}

	async function pollConnect(name: string, id: string) {
		try {
			const st = await agentsApi.connectStatus(id);
			if (!polls.has(name) || st.state === 'pending') return;
			stopPoll(name);
			if (st.state === 'done') {
				delete connects[name];
				testMcp(name);
			} else {
				connects[name] = { ...connects[name], waiting: false, error: st.error || t.mcp.failed };
			}
		} catch (error) {
			stopPoll(name);
			connects[name] = { ...connects[name], waiting: false, error: error instanceof Error ? error.message : String(error) };
		}
	}

	// An empty tools: means every tool, so all ticked removes the key and the last tick stays.
	function setMcpTool(index: number, offered: string[], tool: string, on: boolean) {
		const p = ['capabilities', 'mcp', index, 'tools'];
		const chosen = ed.strings(p).length ? ed.strings(p) : offered;
		const kept = offered.filter((name) => name === tool ? on : chosen.includes(name));
		const missing = ed.strings(p).filter((name) => !offered.includes(name));
		set(p, kept.length === offered.length && !missing.length ? null : [...kept, ...missing]);
	}

	function tabKey(event: KeyboardEvent, group: 'tools' | 'policy') {
		if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
		event.preventDefault();
		const tabs = group === 'tools' ? toolTabs : policyTabs;
		const current = group === 'tools' ? toolsTab : policyTab;
		const index = tabs.findIndex(([id]) => id === current);
		const next = event.key === 'Home' ? 0 : event.key === 'End' ? tabs.length - 1 : (index + (event.key === 'ArrowRight' ? 1 : -1) + tabs.length) % tabs.length;
		if (group === 'tools') toolsTab = tabs[next][0]; else policyTab = tabs[next][0];
		document.getElementById(`setup-tab-${group}-${tabs[next][0]}`)?.focus();
	}
</script>

{#snippet field(path: Path, label: string, kind: Kind = 'text', placeholder = '', id = '')}
	{@const fid = id || fieldId(path)}
	{@const error = errors[key(path)]}
	{@const files = includes(path)}
	<div class="field" class:full={kind === 'textarea' || jsonKind(kind) || kind === 'lines'}>
		<label for={fid}>{label}</label>
		{#if kind === 'textarea' || jsonKind(kind) || kind === 'lines'}
			<textarea id={fid} class="input" class:mono={kind !== 'textarea'} rows={jsonKind(kind) ? 5 : 3}
				data-path={pathText(path)} value={display(path, kind)} {placeholder} readonly={files.length > 0}
				aria-invalid={!!error} aria-describedby={error ? `${fid}-error` : undefined} spellcheck={false}
				oninput={(e) => input(path, e.currentTarget.value, kind)}></textarea>
		{:else}
			<input id={fid} class="input" type={kind === 'number' ? 'number' : kind === 'password' ? 'password' : 'text'}
				min={kind === 'number' ? 0 : undefined} step={kind === 'number' ? 1 : undefined}
				data-path={pathText(path)} value={display(path, kind)} {placeholder} readonly={files.length > 0}
				aria-invalid={!!error} aria-describedby={error ? `${fid}-error` : undefined}
				oninput={(e) => input(path, e.currentTarget.value, kind, kind === 'number' && !e.currentTarget.validity.valid)} />
		{/if}
		{#if files.length}<span class="help">Included from {files.join(', ')}.</span>{/if}
		{#if error}<span id={`${fid}-error`} class="field-error" role="alert">{error}</span>{/if}
	</div>
{/snippet}

{#snippet select(path: Path, label: string, options: string[][], fallbackValue = '', id = '')}
	{@const fid = id || fieldId(path)}
	{@const current = ed.str(path) || fallbackValue}
	<div class="field">
		<label for={fid}>{label}</label>
		<select id={fid} class="input" data-path={pathText(path)} value={current} onchange={(e) => set(path, e.currentTarget.value)}>
			{#if !options.some(([value]) => value === current)}<option value={current}>{current || 'Runtime default'}</option>{/if}
			{#each options as [value, text] (value)}<option {value}>{text}</option>{/each}
		</select>
		{#if errors[key(path)]}<span class="field-error" role="alert">{errors[key(path)]}</span>{/if}
	</div>
{/snippet}

{#snippet toggle(path: Path, label: string, fallbackValue = false)}
	<label class="toggle">
		<input type="checkbox" data-path={pathText(path)} checked={ed.bool(path, fallbackValue)} onchange={(e) => set(path, e.currentTarget.checked)} />
		{label}
	</label>
{/snippet}

{#snippet access(name: string, label: string)}
	<div class="seg small" role="group" aria-label={label} data-path={pathText(['policy', 'tools', name])}>
		{#each choices as [value, text] (value)}
			<button type="button" class={value} aria-pressed={(verdicts[name] ?? fallback) === value} onclick={() => set(['policy', 'tools', name], value)}>{text}</button>
		{/each}
	</div>
{/snippet}

<div class="agent-setup">
	<section class="pane" data-section="agent" aria-label="Agent" hidden={section !== 'agent'}>
		<div class="fields">
			<div class="identity-wide">{@render field(['identity', 'name'], 'Name', 'text', '', 'f-name')}</div>
			<div class="identity-wide">{@render field(['identity', 'description'], 'Description', 'text', '', 'f-desc')}</div>
			{@render select(['identity', 'provider'], 'Provider', app.providers.map((p) => [p.name, `${p.label}${p.enabled ? '' : ' (not connected)'}`]), '', 'f-provider')}
			<div class="field">
				<label for="f-model">Model</label>
				<select id="f-model" class="input" data-path="identity.model" value={model} disabled={modelsLoading || !connected} aria-busy={modelsLoading} onchange={(e) => set(['identity', 'model'], e.currentTarget.value)}>
					{#if !model}<option value="" disabled>{modelsLoading ? 'Loading models…' : models.length ? 'Choose a model' : 'No models available'}</option>{/if}
					{#if model && !models.includes(model)}<option value={model}>{model}{models.length ? ' (not listed)' : ''}</option>{/if}
					{#each models as name (name)}<option value={name}>{name}</option>{/each}
				</select>
				{#if connected && !modelsLoading && !modelError && !models.length}<span class="help">No models listed. Add them in <a href="/providers">Providers</a>.</span>{/if}
			</div>
		</div>
		{#if providerError}<div class="field-error" role="alert">{providerError} <button type="button" class="btn ghost small" onclick={() => providerRetry++}>Retry</button></div>{/if}
		{#if modelError}<div class="field-error" role="alert">{modelError} <button type="button" class="btn ghost small" onclick={() => modelRetry++}>Retry</button></div>{/if}
		<div class="field" data-path="identity.prompt">
			<label for="f-prompt">Instructions</label>
			{#if ed.includeOf(['identity', 'prompt'])}
				<span class="help">Included from {ed.includeOf(['identity', 'prompt'])}.</span>
			{:else}
				<MarkdownEditor id="f-prompt" value={ed.str(['identity', 'prompt'])} onchange={(value) => set(['identity', 'prompt'], value)} />
			{/if}
		</div>
		<div data-path="capabilities.workspace">
			<NativeFolderInput id="f-ws" value={ed.str(['capabilities', 'workspace'])} onchange={(value) => set(['capabilities', 'workspace'], value)} />
		</div>
	</section>

	<section class="pane" data-section="tools" aria-label="Tools" hidden={section !== 'tools'}>
		<div class="subtabs" role="tablist" aria-label="Tool source">
			{#each toolTabs as [id, label] (id)}
				<button type="button" id="setup-tab-tools-{id}" role="tab" aria-controls="setup-tools-{id}" aria-selected={toolsTab === id} tabindex={toolsTab === id ? 0 : -1} onclick={() => toolsTab = id} onkeydown={(e) => tabKey(e, 'tools')}>{label}</button>
			{/each}
		</div>
		<div id="setup-tools-builtin" class="tool-list" role="tabpanel" aria-labelledby="setup-tab-tools-builtin" hidden={toolsTab !== 'builtin'}>
			{#each BUILTIN_TOOLS as name (name)}
				<div class="tool-row">
					<label class="toggle"><input type="checkbox" data-tool={name} checked={ed.toolNames().includes(name)} onchange={(e) => setBuiltin(name, e.currentTarget.checked)} /><span class="mono">{name}</span></label>
					<span class="tool-desc">{TOOL_INFO[name].about}</span>
				</div>
			{/each}
		</div>
		<div id="setup-tools-custom" class="pane" role="tabpanel" aria-labelledby="setup-tab-tools-custom" hidden={toolsTab !== 'custom'}>
			{#each customTools as { index, name } (index)}
				{@const p = ['capabilities', 'tools', index]}
				<div class="entry" data-path={pathText(p)}>
					<div class="entry-head"><strong>{name || 'Custom tool'}</strong><button type="button" class="btn ghost small remove" onclick={() => remove(['capabilities', 'tools'], index)}>Remove tool</button></div>
					<div class="fields">
						{@render field([...p, 'name'], 'Name')}
						{@render select([...p, 'risk'], 'Risk', [['', 'Runtime default'], ['none', 'None'], ['network', 'Network'], ['write', 'Write'], ['execute', 'Execute']])}
						{@render field([...p, 'description'], 'Description')}
						{@render field([...p, 'command'], 'Command')}
						{@render field([...p, 'args'], 'Arguments (JSON)', 'array', '["--flag", "value"]')}
						{@render field([...p, 'env'], 'Environment (JSON)', 'env', '{"KEY": "${VALUE}"}')}
						{@render field([...p, 'schema'], 'Input schema (JSON)', 'schema', '{"type":"object","properties":{}}')}
					</div>
				</div>
			{:else}<span class="empty">No custom tools.</span>{/each}
			<button type="button" class="btn secondary small add" onclick={() => add(['capabilities', 'tools'], { name: '', command: '' })}>+ Add custom tool</button>
		</div>
		<div id="setup-tools-mcp" class="pane" role="tabpanel" aria-labelledby="setup-tab-tools-mcp" hidden={toolsTab !== 'mcp'}>
			{#each ed.list(['capabilities', 'mcp']) as _, index (index)}
				{@const p = ['capabilities', 'mcp', index]}
				{@const name = ed.str([...p, 'name'])}
				{@const remote = mcpMode(index) === 'remote'}
				{@const test = mcpTests[name]}
				{@const offered = test?.ok ? test.tools.map((t) => t.name) : []}
				{@const chosen = ed.strings([...p, 'tools'])}
				{@const missing = test?.ok ? chosen.filter((t) => !offered.includes(t)) : []}
				<div class="entry" data-path={pathText(p)}>
					<div class="entry-head"><strong>{ed.str([...p, 'name']) || 'MCP server'}</strong><button type="button" class="btn ghost small remove" onclick={() => remove(['capabilities', 'mcp'], index)}>Remove server</button></div>
					<div class="seg small" role="group" aria-label={t.mcp.location}>
						<button type="button" aria-pressed={!remote} onclick={() => setMode(index, 'local')}>{t.mcp.local}</button>
						<button type="button" aria-pressed={remote} onclick={() => setMode(index, 'remote')}>{t.mcp.remote}</button>
					</div>
					<div class="fields">
						{@render field([...p, 'name'], 'Name')}
						{@render select([...p, 'risk'], t.mcp.risk, remote
							? [['', t.mcp.riskDefaultRemote], ['network', t.mcp.risks.network], ['execute', t.mcp.risks.execute]]
							: [['', t.mcp.riskDefaultLocal], ...(['none', 'network', 'write', 'execute'] as const).map((r) => [r, t.mcp.risks[r]])])}
						{#if remote}
							{@render field([...p, 'url'], 'URL', 'text', 'https://')}
						{:else}
							{@render field([...p, 'command'], 'Command')}
							{@render field([...p, 'args'], 'Arguments (JSON)', 'array', '[]')}
						{/if}
					</div>
					{#if remote}
						{@const headers = ed.map([...p, 'headers'])}
						{@const draft = newHeaders[index] ?? { name: '', value: '' }}
						<div class="headers">
							<span class="subhead">{t.mcp.headers}</span>
							{#each Object.entries(headers) as [header, value] (header)}
								<div class="header-row" data-header={header}>
									<span class="mono header-name">{header}</span>
									<input class="input mono" aria-label={t.mcp.headerValue(header)} value={String(value ?? '')} oninput={(e) => { if (e.currentTarget.value) set([...p, 'headers', header], e.currentTarget.value); }} onblur={(e) => { if (!e.currentTarget.value) e.currentTarget.value = String(value ?? ''); }} />
									<button type="button" class="btn ghost small remove" onclick={() => set([...p, 'headers', header], null)}>{t.mcp.remove}</button>
								</div>
							{/each}
							<div class="header-row">
								<input class="input mono" aria-label={t.mcp.newHeaderName} placeholder="Authorization" value={draft.name} oninput={(e) => newHeaders[index] = { ...draft, name: e.currentTarget.value }} />
								<input class="input mono" aria-label={t.mcp.newHeaderValue} placeholder={'Bearer ${TOKEN}'} value={draft.value} oninput={(e) => newHeaders[index] = { ...draft, value: e.currentTarget.value }} />
								<button type="button" class="btn secondary small" onclick={() => addHeader(index)}>{t.mcp.addHeader}</button>
							</div>
							<span class="help">{t.mcp.varsHelp}</span>
							{#each headerVars(index) as variable (variable)}
								{@const secret = secrets.find((s) => s.name === variable)}
								<div class="secret-row" data-secret={variable}>
									<span class="mono">{variable}</span>
									{#if secret?.env}
										<span class="badge">{t.mcp.envCovered}</span>
									{:else if secretForm?.name === variable}
										<input class="input" type="password" aria-label={t.mcp.secretValue(variable)} autocomplete="off" value={secretForm.value} oninput={(e) => { if (secretForm) secretForm.value = e.currentTarget.value; }} onkeydown={(e) => { if (e.key === 'Enter') { e.preventDefault(); saveSecret(); } }} />
										<button type="button" class="btn secondary small" disabled={!secretForm.value} onclick={saveSecret}>{t.mcp.save}</button>
										<button type="button" class="btn ghost small" onclick={() => secretForm = null}>{t.mcp.cancel}</button>
										{#if secretForm.error}<span class="field-error" role="alert">{secretForm.error}</span>{/if}
									{:else}
										<span class="help">{secret ? t.mcp.secretSet : t.mcp.secretMissing}</span>
										<button type="button" class="btn ghost small" onclick={() => secretForm = { name: variable, value: '', error: '' }}>{secret ? t.mcp.replaceSecret : t.mcp.setSecret}</button>
									{/if}
								</div>
							{/each}
							{#if secretsError}<span class="field-error" role="alert">{secretsError}</span>{/if}
						</div>
					{/if}
					<div class="mcp-test">
						<button type="button" class="btn secondary small" disabled={!name || test?.running} onclick={() => testMcp(name)}>{test?.running ? t.mcp.testing : t.mcp.test}</button>
						{#if test && !test.running}
							{#if test.ok}<span class="help" role="status">{t.mcp.connected(test.transport ?? '')}</span>
							{:else}<span class="field-error" role="alert">{test.error || t.mcp.failed}</span>{/if}
						{/if}
						{#if remote && test?.needsSignIn && !test.running && !connects[name]?.needsClient}
							{@const c = connects[name]}
							<button type="button" class="btn primary small" disabled={c?.busy} onclick={() => connectMcp(name)}>{c?.busy ? t.mcp.connecting : t.mcp.connect}</button>
						{/if}
					</div>
					{#if remote && connects[name] && mcpTests[name]?.needsSignIn}
						{@const c = connects[name]}
						<div class="connect" data-connect={name}>
							{#if c.needsClient}
								<span class="help">{t.mcp.needsClient}</span>
								<form class="client-form" onsubmit={(e) => { e.preventDefault(); connectMcp(name); }}>
									<label class="field"><span class="label">{t.mcp.clientId}</span><input class="input mono" required value={c.clientId} oninput={(e) => c.clientId = e.currentTarget.value} /></label>
									<div class="field"><label class="field"><span class="label">{t.mcp.clientSecret}</span><input class="input mono" type="password" autocomplete="new-password" aria-describedby="client-secret-help-{index}" value={c.clientSecret} oninput={(e) => c.clientSecret = e.currentTarget.value} /></label><span class="help" id="client-secret-help-{index}">{t.mcp.clientSecretHelp}</span></div>
									<button type="submit" class="btn secondary small" disabled={c.busy || !c.clientId}>{t.mcp.connect}</button>
								</form>
							{/if}
							{#if c.waiting}
								<span class="help" role="status">{t.mcp.waiting}</span>
								<a href={c.authUrl} target="_blank" rel="noopener noreferrer">{t.mcp.openSignIn}</a>
							{/if}
							{#if c.error}<span class="field-error" role="alert">{c.error}</span>{/if}
						</div>
					{/if}
					{#if test?.ok}
						<div class="tool-list">
							{#each test.tools as tool (tool.name)}
								{@const on = !chosen.length || chosen.includes(tool.name)}
								{@const last = on && offered.filter((t) => !chosen.length || chosen.includes(t)).length === 1}
								<div class="tool-row">
									<label class="toggle"><input type="checkbox" data-mcp-tool={tool.name} checked={on} disabled={last} onchange={(e) => setMcpTool(index, offered, tool.name, e.currentTarget.checked)} /><span class="mono">{tool.name}</span></label>
									<span class="tool-desc">{tool.description}</span>
								</div>
							{:else}<span class="empty">{t.mcp.noTools}</span>{/each}
						</div>
						{#if missing.length}
							<div class="field-error" data-missing-tools>{t.mcp.missing} {#each missing as tool (tool)}<span class="mono">{tool}</span> <button type="button" class="btn ghost small" aria-label={t.mcp.removeTool(tool)} disabled={chosen.length === 1} onclick={() => set([...p, 'tools'], chosen.filter((name) => name !== tool))}>{t.mcp.remove}</button> {/each}</div>
						{/if}
					{/if}
				</div>
			{:else}<span class="empty">No MCP servers.</span>{/each}
			<button type="button" class="btn secondary small add" onclick={() => add(['capabilities', 'mcp'], { name: '' })}>+ Add MCP server</button>
		</div>
		<div id="setup-tools-subagents" class="pane" role="tabpanel" aria-labelledby="setup-tab-tools-subagents" hidden={toolsTab !== 'subagents'}>
			{#each ed.list(['capabilities', 'subagents']) as _, index (index)}
				{@const p = ['capabilities', 'subagents', index]}
				{@const file = ed.str([...p, 'agent'])}
				<div class="entry" data-path={pathText(p)}>
					<div class="entry-head"><strong>{ed.str([...p, 'name']) || 'Subagent'}</strong><button type="button" class="btn ghost small remove" onclick={() => remove(['capabilities', 'subagents'], index)}>Remove subagent</button></div>
					<div class="fields">
						{@render field([...p, 'name'], 'Name')}
						{@render field([...p, 'description'], 'Description')}
						{@render field([...p, 'agent'], t.subagents.agentFile, 'text', t.subagents.agentFileExample)}
						<!-- The file has its own model, tools and prompt: one written here too is a problem to fix. -->
						{#if !file || filled([...p, 'model'])}{@render field([...p, 'model'], 'Model', 'text', 'Inherit agent model')}{/if}
						{#if !file || filled([...p, 'tools'])}{@render field([...p, 'tools'], 'Tools (JSON)', 'array', '["read", "grep"]')}{/if}
						{#if !file || filled([...p, 'prompt'])}{@render field([...p, 'prompt'], 'Instructions', 'textarea')}{/if}
					</div>
				</div>
			{:else}<span class="empty">No subagents.</span>{/each}
			<button type="button" class="btn secondary small add" onclick={() => add(['capabilities', 'subagents'], { name: '', description: '', prompt: '' })}>+ Add subagent</button>
		</div>
	</section>

	<section class="pane" data-section="policy" aria-label="Policy" hidden={section !== 'policy'}>
		<div class="subtabs" role="tablist" aria-label="Policy type">
			{#each policyTabs as [id, label] (id)}
				<button type="button" id="setup-tab-policy-{id}" role="tab" aria-controls="setup-policy-{id}" aria-selected={policyTab === id} tabindex={policyTab === id ? 0 : -1} onclick={() => policyTab = id} onkeydown={(e) => tabKey(e, 'policy')}>{label}</button>
			{/each}
		</div>
		<div id="setup-policy-access" class="pane" role="tabpanel" aria-labelledby="setup-tab-policy-access" hidden={policyTab !== 'access'}>
			<div class="policy-default"><span>Other tools</span>{@render access('default', 'Other tools access')}</div>
			<div class="tool-list">
				{#each [...knownTools, ...overrides] as name (name)}
					<div class="tool-row">
						<div class="tool-access-name"><span class="mono">{name}</span>{#if !Object.hasOwn(verdicts, name)}<small>Default</small>{/if}</div>
						{@render access(name, `Access for ${name}`)}
						{#if Object.hasOwn(verdicts, name)}<button type="button" class="btn ghost small" aria-label={knownTools.includes(name) ? `Use default for ${name}` : `Remove override ${name}`} onclick={() => set(['policy', 'tools', name], null)}>{knownTools.includes(name) ? 'Use default' : 'Remove'}</button>{/if}
					</div>
				{/each}
			</div>
			<div class="override-add">
				<label class="field"><span>Tool name</span><input class="input mono" aria-invalid={!!overrideError} placeholder="MCP tool name" value={overrideName} oninput={(e) => { overrideName = e.currentTarget.value; overrideError = ''; }} onkeydown={(e) => { if (e.key === 'Enter') { e.preventDefault(); addOverride(); } }} /></label>
				<button type="button" class="btn secondary small" onclick={addOverride}>+ Tool override</button>
			</div>
			{#if overrideError}<span class="field-error" role="alert">{overrideError}</span>{/if}
		</div>
		<div id="setup-policy-rules" class="pane" role="tabpanel" aria-labelledby="setup-tab-policy-rules" hidden={policyTab !== 'rules'}>
			{#each ed.list(['policy', 'rules']) as _, index (index)}
				{@const p = ['policy', 'rules', index]}
				<div class="entry" data-path={pathText(p)}>
					<div class="entry-head"><strong>Blocked call {index + 1}</strong><button type="button" class="btn ghost small remove" onclick={() => remove(['policy', 'rules'], index)}>Remove rule</button></div>
					<div class="fields">
						{@render field([...p, 'tool'], 'Tool')}
						{@render field([...p, 'label'], 'Rule name')}
						{@render field([...p, 'pattern'], 'Argument pattern (regex)', 'textarea', 'rm\\s+-rf')}
					</div>
				</div>
			{:else}<span class="empty">No blocked argument patterns.</span>{/each}
			<button type="button" class="btn secondary small add" onclick={() => add(['policy', 'rules'], { tool: 'bash', label: '', pattern: '', action: 'deny' })}>+ Block a call</button>
		</div>
		<div id="setup-policy-redact" class="pane" role="tabpanel" aria-labelledby="setup-tab-policy-redact" hidden={policyTab !== 'redact'}>
			{#each ed.list(['policy', 'redact']) as _, index (index)}
				{@const p = ['policy', 'redact', index]}
				<div class="entry" data-path={pathText(p)}>
					<div class="entry-head"><strong>Output mask {index + 1}</strong><button type="button" class="btn ghost small remove" onclick={() => remove(['policy', 'redact'], index)}>Remove mask</button></div>
					{@render field([...p, 'pattern'], 'Pattern (regex)')}
					{@render field([...p, 'with'], 'Replace with')}
				</div>
			{:else}<span class="empty">No output masks.</span>{/each}
			<button type="button" class="btn secondary small add" onclick={() => add(['policy', 'redact'], { pattern: '', with: '[redacted]' })}>+ Mask a pattern</button>
		</div>
		<div id="setup-policy-network" class="pane" role="tabpanel" aria-labelledby="setup-tab-policy-network" hidden={policyTab !== 'network'}>
			{@render field(['policy', 'network', 'allow'], 'Allowed hosts', 'lines', 'All public hosts')}
			{@render field(['policy', 'network', 'deny'], 'Blocked hosts', 'lines', '*.internal')}
			<span class="help">Network tools only. Private addresses stay blocked.</span>
		</div>
	</section>

	<section class="pane" data-section="context" aria-label="Context" hidden={section !== 'context'}>
		{@render toggle(['context', 'inject'], 'Load AGENTS.md', true)}
		{@render toggle(['context', 'compaction', 'enabled'], 'Compact history', true)}
		<div class="fields">
			{@render select(['context', 'compaction', 'mode'], 'History strategy', [['summary', 'Summarize old turns'], ['trim', 'Trim old messages']], 'trim')}
			<div hidden={ed.str(['context', 'compaction', 'mode']) !== 'summary'}>{@render field(['context', 'compaction', 'keep_turns'], 'Recent turns to keep', 'number', '0')}</div>
			<div hidden={ed.str(['context', 'compaction', 'mode']) === 'summary'}>{@render field(['context', 'compaction', 'keep'], 'Messages to keep', 'number', '20')}</div>
			{@render field(['context', 'window'], 'Context ceiling (tokens)', 'number', 'Provider model limit', 'f-window')}
		</div>
		<div class="notes">
			<label class="toggle">
				<input type="checkbox" data-path="context.notes.enabled" checked={notesEnabled} aria-describedby="f-notes-help" onchange={(e) => { const on = e.currentTarget.checked; change(NOTES_PATH, (m) => setNotes(m, ed.path, on, ed.notesPath)); }} />
				{t.notes.toggle}
			</label>
			<p class="help" id="f-notes-help">{t.notes.toggleHelp}</p>
			{#if notesEnabled}
				{@render field(NOTES_PATH, t.notes.folder, 'text', (void ed.rev, ed.notesPath ?? defaultNotesPath(ed.m, ed.path)), 'f-notes-path')}
				{#if ed.notesSharedWith.length}<div class="banner info" role="status"><Icon name="warn" /><span>{t.notes.shared(ed.notesSharedWith.map((a) => a.name).join(', '))}</span></div>{/if}
			{:else if errors[key(NOTES_PATH)]}<span class="field-error" role="alert">{errors[key(NOTES_PATH)]}</span>{/if}
		</div>
	</section>

	<section class="pane" data-section="output" aria-label="Output" hidden={section !== 'output'}>
		<div class="field">
			<label for="f-output-format">Response format</label>
			<select id="f-output-format" class="input" value={structuredOutput ? 'json' : 'text'} onchange={(e) => outputFormat(e.currentTarget.value === 'json')}>
				<option value="text">Text</option><option value="json">Structured JSON</option>
			</select>
		</div>
		<div hidden={!structuredOutput}>{@render field(['output', 'schema'], 'Response schema (JSON)', 'schema')}</div>
	</section>

	<section class="pane" data-section="limits" aria-label="Limits" hidden={section !== 'limits'}>
		<div class="fields">
			{@render field(['limits', 'max_tokens'], 'Tokens per run', 'number', 'No limit', 'f-max_tokens')}
			{@render field(['limits', 'max_output_tokens'], 'Output tokens per call', 'number', 'Provider model limit', 'f-max_output_tokens')}
			{@render field(['limits', 'max_tool_calls'], 'Tool calls per run', 'number', 'No limit', 'f-max_tool_calls')}
			{@render field(['limits', 'max_iterations'], 'Model iterations', 'number', 'No limit', 'f-max_iterations')}
			{@render field(['limits', 'max_duration'], 'Run timeout', 'text', 'No limit', 'f-max_duration')}
			{@render field(['limits', 'tool_timeout'], 'Tool timeout', 'text', 'No limit', 'f-tool_timeout')}
			{@render field(['limits', 'subagent_depth'], 'Subagent depth', 'number', '5', 'f-subagent_depth')}
		</div>
	</section>

	<section class="pane" data-section="run" aria-label="Run" hidden={section !== 'run'}>
		<div class="subhead"><h2>Triggers</h2><button type="button" class="btn secondary small" onclick={() => add(['run', 'triggers'], { type: 'every', prompt: '' })}>+ Add trigger</button></div>
		{#each ed.list(['run', 'triggers']) as _, index (index)}
			{@const p = ['run', 'triggers', index]}
			{@const type = ed.str([...p, 'type'])}
			<div class="entry" data-path={pathText(p)}>
				<div class="entry-head"><strong>{ed.str([...p, 'name']) || `Trigger ${index + 1}`}</strong><button type="button" class="btn ghost small remove" onclick={() => remove(['run', 'triggers'], index)}>Remove trigger</button></div>
				<div class="fields">
					{@render select([...p, 'type'], 'Type', [['every', 'Interval'], ['daily', 'Daily'], ['webhook', 'Webhook']])}
					{@render field([...p, 'name'], 'Name')}
					<div hidden={type !== 'every'}>{@render field([...p, 'every'], 'Every', 'text', '30m')}</div>
					<div hidden={type !== 'daily'}>{@render field([...p, 'at'], 'At', 'text', '07:00')}</div>
					<div hidden={type !== 'webhook'}>{@render field([...p, 'addr'], 'Listen address', 'text', ':8080')}</div>
					<div hidden={type !== 'webhook'}>{@render field([...p, 'path'], 'Path', 'text', '/hook')}</div>
					<div hidden={type !== 'webhook'}>{@render field([...p, 'token'], 'Token', 'password', '${MANI_WEBHOOK_TOKEN}')}</div>
					{@render select([...p, 'memory'], 'Memory', [['', 'Fresh'], ['persistent', 'Persistent']])}
					{@render field([...p, 'prompt'], 'Task', 'textarea')}
				</div>
				{@render toggle([...p, 'catch_up'], 'Catch up a missed run')}
			</div>
		{:else}<span class="empty">On demand only.</span>{/each}
		{#if ed.list(['run', 'triggers']).length && (fallback === 'ask' || Object.values(verdicts).includes('ask'))}<span class="notice">When mani web starts the agent from a trigger, calls set to Ask wait in Approvals; elsewhere they are denied.</span>{/if}
		<h2>Task queue</h2>
		<div class="fields">
			{@render field(['run', 'scheduler', 'path'], 'Queue folder', 'text', 'In-memory')}
			{@render field(['run', 'scheduler', 'concurrency'], 'Concurrent tasks', 'number', '1')}
			{@render field(['run', 'scheduler', 'max_pending'], 'Pending task limit', 'number', '64')}
			{@render field(['run', 'scheduler', 'retry', 'max_attempts'], 'Retry attempts', 'number', '3')}
			{@render field(['run', 'scheduler', 'retry', 'backoff'], 'Retry backoff', 'text', '30s')}
			{@render field(['run', 'approval_timeout'], 'Approval timeout', 'text', '1h')}
		</div>
	</section>

	<section class="pane" data-section="records" aria-label="Records" hidden={section !== 'records'}>
		{@render toggle(['observability', 'tracing'], 'Trace model and tool calls', true)}
		{@render toggle(['observability', 'journal', 'enabled'], 'Record runs')}
		<div class="fields">
			{@render select(['observability', 'journal', 'backend'], 'Journal backend', [['jsonl', 'JSONL'], ['sqlite', 'SQLite']], 'jsonl')}
			{@render field(['observability', 'journal', 'retention'], 'Retention entries', 'number', 'All entries')}
			{@render field(['observability', 'journal', 'path'], 'Journal path', 'text', './runs')}
		</div>
	</section>
</div>

<style>
	[hidden] { display: none !important; }
	.agent-setup { min-width: 0; }
	.pane { display: flex; flex-direction: column; gap: 22px; min-width: 0; }
	.fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px; }
	.field { min-width: 0; }
	.field.full { grid-column: 1 / -1; }
	.identity-wide { grid-column: 1 / -1; }
	.field > span:first-child { font-size: 14px; line-height: 20px; font-weight: 600; }
	textarea.input { height: auto; min-height: 80px; padding: 10px 12px; resize: vertical; }
	.subtabs { display: flex; gap: 18px; border-bottom: 1px solid var(--bd); overflow-x: auto; }
	.subtabs button { background: none; border: 0; border-bottom: 2px solid transparent; padding: 0 0 11px; font-size: 13px; font-weight: 600; color: var(--mu); white-space: nowrap; cursor: pointer; }
	.subtabs button[aria-selected="true"] { border-color: var(--pr); color: var(--pr); }
	.toggle { display: inline-flex; align-items: center; gap: 9px; font-size: 14px; cursor: pointer; }
	.toggle input { width: 17px; height: 17px; accent-color: var(--pr); margin: 0; }
	.tool-row { display: flex; align-items: center; gap: 12px; padding: 13px 0; border-bottom: 1px solid var(--bd); flex-wrap: wrap; }
	.tool-row:first-child { padding-top: 0; }
	.tool-row:last-child { border-bottom: 0; }
	.tool-row .toggle, .tool-access-name { flex: 1; min-width: 0; }
	.tool-desc { font-size: 13px; color: var(--mu); }
	.tool-access-name { display: flex; align-items: baseline; gap: 10px; flex-wrap: wrap; overflow-wrap: anywhere; }
	.tool-access-name small { color: var(--mu); font-size: 12px; }
	.policy-default { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding-bottom: 16px; border-bottom: 1px solid var(--bd); font-size: 14px; font-weight: 600; flex-wrap: wrap; }
	.seg { flex-shrink: 0; }
	.seg button { padding: 0 12px; }
	.entry { display: grid; gap: 12px; border: 1px solid var(--bd); border-radius: var(--r-card); padding: 16px; min-width: 0; }
	.entry-head, .subhead { display: flex; justify-content: space-between; align-items: center; gap: 10px; }
	.entry-head strong { font-size: 14px; overflow-wrap: anywhere; }
	.entry .fields { gap: 12px; }
	.remove, .field-error { color: var(--er); }
	.field-error { font-size: 13px; line-height: 20px; overflow-wrap: anywhere; }
	.empty { color: var(--mu); font-size: 14px; }
	.add { align-self: flex-start; }
	.headers { display: grid; gap: 8px; }
	.notes { display: grid; gap: 12px; justify-items: start; }
	.notes > :global(.field), .notes > .banner { width: 100%; }
	.entry > .seg { justify-self: start; }
	.connect { display: flex; flex-direction: column; gap: 6px; margin-top: 8px; }
	.client-form { display: flex; align-items: flex-start; gap: 12px; flex-wrap: wrap; }
	.header-row, .secret-row, .mcp-test { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
	.header-row .input { flex: 1; min-width: 140px; }
	.header-name { flex: 1; min-width: 140px; overflow-wrap: anywhere; }
	.secret-row .input { flex: 1; min-width: 160px; }
	.badge { font-size: 12px; color: var(--mu); border: 1px solid var(--bd); border-radius: 999px; padding: 1px 8px; }
	.override-add { display: flex; align-items: flex-end; gap: 12px; flex-wrap: wrap; }
	.override-add .field { flex: 1; }
	h2 { font-size: 16px; line-height: 24px; }
	.notice { font-size: 13px; color: var(--mu); }
	@media (max-width: 640px) {
		.fields { grid-template-columns: minmax(0, 1fr); }
		.tool-desc { display: none; }
	}
</style>
