<script lang="ts">
	import { onMount } from 'svelte';
	import { secretsApi } from '../api/client.ts';
	import type { Secret } from '../api/types.ts';
	import { m } from '../messages/en.ts';

	const t = m.secrets;
	// Same rule as the server: a name a manifest can write as ${NAME}.
	const validName = /^[A-Za-z_][A-Za-z0-9_]*$/;

	let secrets = $state<Secret[] | null>(null);
	let listError = $state('');
	let notice = $state('');
	// One open form at a time: a new secret (fixed = false) or a replacement of a listed one.
	let form = $state<{ name: string; value: string; fixed: boolean; error: string; busy: boolean } | null>(null);
	let confirming = $state<string | null>(null);
	const badName = $derived(!!form && !form.fixed && form.name !== '' && !validName.test(form.name));
	// Add never overwrites: an existing value can't be seen again, so that is Replace's job.
	const taken = $derived(!!form && !form.fixed && !!secrets?.some((s) => s.name === form!.name));
	const busy = $derived(!!form?.busy);

	const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

	async function load() {
		try {
			secrets = (await secretsApi.list()).secrets;
			listError = '';
		} catch (e) { listError = t.error(message(e)); }
	}
	onMount(load);

	async function save() {
		const f = form;
		if (!f || !f.value || !validName.test(f.name) || taken) return;
		f.busy = true; f.error = '';
		try {
			await secretsApi.set(f.name, f.value);
			if (form === f) form = null;
			notice = t.saved(f.name);
			await load();
		} catch (e) {
			if (form === f) f.error = t.error(message(e));
			else listError = t.error(message(e));
		} finally { f.busy = false; }
	}

	async function remove(name: string) {
		confirming = null;
		try {
			await secretsApi.remove(name);
			notice = t.removed(name);
			await load();
		} catch (e) { listError = t.error(message(e)); }
	}

	function open(name: string, fixed: boolean) {
		confirming = null; notice = '';
		form = { name, value: '', fixed, error: '', busy: false };
	}
</script>

{#snippet valueForm(label: string)}
	{#if form}
		<form class="secret-form" onsubmit={(e) => (e.preventDefault(), save())}>
			{#if !form.fixed}
				<div class="field">
					<label for="secret-name">{t.name}</label>
					<input id="secret-name" class="input" autocomplete="off" spellcheck="false" bind:value={form.name} aria-invalid={badName || taken} aria-describedby="secret-name-help" disabled={form.busy} />
				</div>
			{/if}
			<div class="field">
				<label for="secret-value">{label}</label>
				<input id="secret-value" class="input" type="password" autocomplete="new-password" data-1p-ignore data-lpignore="true" bind:value={form.value} disabled={form.busy} />
			</div>
			{#if badName}<p class="help error" id="secret-name-help" role="alert">{t.badName}</p>{:else if taken}<p class="help error" id="secret-name-help" role="alert">{t.exists}</p>{/if}
			{#if form.error}<p class="help error" role="alert">{form.error}</p>{/if}
			<div class="row">
				<button class="btn secondary small" type="submit" disabled={form.busy || !form.value || !validName.test(form.name) || taken}>{t.save}</button>
				<button class="btn ghost small" type="button" disabled={form.busy} onclick={() => (form = null)}>{t.cancel}</button>
			</div>
		</form>
	{/if}
{/snippet}

<section class="card stack" style="max-width:640px">
	<h2>{t.title}</h2>
	<p class="help">{t.help}</p>
	{#if listError}<p class="help error" role="alert">{listError}</p>{/if}
	{#if secrets}
		{#if secrets.length === 0}
			<p class="help">{t.empty}</p>
		{:else}
			<ul class="secrets">
				{#each secrets as secret (secret.name)}
					<li data-secret={secret.name}>
						<div class="line">
							<code>{secret.name}</code>
							{#if secret.env}<span class="badge">{t.envCovered}</span>{/if}
							<span class="spacer"></span>
							{#if confirming === secret.name}
								<button class="btn ghost small" onclick={() => (confirming = null)}>{t.cancel}</button>
								<button class="btn danger small" aria-label={t.confirmRemoveOf(secret.name)} onclick={() => remove(secret.name)}>{t.confirmRemove}</button>
							{:else}
								<button class="btn ghost small" aria-label={t.replaceOf(secret.name)} disabled={busy} onclick={() => open(secret.name, true)}>{t.replace}</button>
								<button class="btn ghost small" aria-label={t.removeOf(secret.name)} disabled={busy} onclick={() => { form = null; confirming = secret.name; }}>{t.remove}</button>
							{/if}
						</div>
						{#if form?.fixed && form.name === secret.name}{@render valueForm(t.value(secret.name))}{/if}
					</li>
				{/each}
			</ul>
		{/if}
	{/if}
	{#if form && !form.fixed}
		{@render valueForm(t.newValue)}
	{:else}
		<div><button class="btn secondary small" disabled={busy} onclick={() => open('', false)}>{t.add}</button></div>
	{/if}
	<p class="help" role="status">{notice}</p>
</section>

<style>
	.secrets { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 8px; }
	.secrets li { display: flex; flex-direction: column; gap: 8px; }
	.line { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
	.spacer { flex: 1; }
	.secret-form { display: flex; flex-direction: column; gap: 8px; }
	.row { display: flex; gap: 8px; }
</style>
