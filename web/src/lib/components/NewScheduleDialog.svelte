<script lang="ts">
	import { Dialog } from 'bits-ui';
	import type { AgentSummary } from '../api/types.ts';
	import { m } from '../messages/en.ts';
	import { addTrigger, draftError, whenLabel, type TriggerDraft } from '../schedules/schedules.ts';
	import Icon from './Icon.svelte';

	// M6.5-2: adds one entry to run.triggers of an agent without problems.
	let { open = $bindable(false), agents, onadded }: { open: boolean; agents: AgentSummary[]; onadded: (msg: string) => void } = $props();

	const t = m.schedules;
	const TYPES = ['every', 'daily', 'webhook'] as const;
	const blank = (): TriggerDraft => ({ type: 'every', every: '30m', at: '07:00', addr: '', path: '/hook', prompt: '' });

	const valid = $derived(agents.filter((a) => a.status === 'ok'));
	let agent = $state('');
	let d = $state(blank());
	let invalid = $state<{ field: keyof TriggerDraft; message: string } | null>(null);
	let error = $state('');
	let busy = $state(false);

	$effect(() => {
		if (open && !valid.some((a) => a.path === agent)) agent = valid[0]?.path ?? '';
	});

	function reset() {
		d = blank();
		invalid = null;
		error = '';
		busy = false;
	}

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		invalid = draftError(d);
		if (invalid || !agent) return;
		busy = true;
		error = '';
		try {
			await addTrigger(agent, d);
			const name = valid.find((a) => a.path === agent)?.name ?? agent;
			const when = whenLabel({ id: '', type: d.type, every: d.every.trim(), at: d.at, path: d.path.trim(), next: '', last: '' });
			open = false;
			reset();
			onadded(t.added(when, name));
		} catch (err) {
			error = (err as Error).message;
		} finally {
			busy = false;
		}
	}

	const help = (field: keyof TriggerDraft, text = '') => (invalid?.field === field ? invalid.message : text);
</script>

<Dialog.Root bind:open onOpenChange={(o) => !o && reset()}>
	<Dialog.Portal>
		<Dialog.Overlay class="scrim" />
		<Dialog.Content class="modal">
			<Dialog.Title>{#snippet child({ props })}<h2 {...props}>{t.add}</h2>{/snippet}</Dialog.Title>
			{#if !valid.length}
				<p class="sm mu">{t.noAgents}</p>
				<div class="modal-foot"><span></span><Dialog.Close class="btn secondary">{t.cancel}</Dialog.Close></div>
			{:else}
				<form class="stack" onsubmit={submit} novalidate>
					<div class="field">
						<label for="ns-agent">{t.agent}</label>
						<select id="ns-agent" class="input" bind:value={agent}>
							{#each valid as a (a.path)}<option value={a.path} title={a.path}>{a.name || a.path}</option>{/each}
						</select>
					</div>
					<div class="field">
						<span class="label" id="ns-type">{t.when}</span>
						<div class="seg" role="group" aria-labelledby="ns-type">
							{#each TYPES as ty (ty)}
								<button type="button" aria-pressed={d.type === ty} onclick={() => ((d.type = ty), (invalid = null))}>{t.types[ty]}</button>
							{/each}
						</div>
					</div>
					{#if d.type === 'every'}
						<div class="field">
							<label for="ns-every">{t.interval}</label>
							<input id="ns-every" class="input mono" bind:value={d.every} aria-invalid={invalid?.field === 'every'} aria-describedby="ns-every-help" />
							<p class="help" class:error={invalid?.field === 'every'} id="ns-every-help">{help('every', t.intervalHelp)}</p>
						</div>
					{:else if d.type === 'daily'}
						<div class="field">
							<label for="ns-at">{t.at}</label>
							<input id="ns-at" class="input" type="time" bind:value={d.at} aria-invalid={invalid?.field === 'at'} aria-describedby="ns-at-help" />
							<p class="help error" id="ns-at-help">{help('at')}</p>
						</div>
					{:else}
						<div class="form-grid">
							<div class="field">
								<label for="ns-addr">{t.addr}</label>
								<input id="ns-addr" class="input mono" placeholder=":8080" bind:value={d.addr} />
							</div>
							<div class="field">
								<label for="ns-path">{t.path}</label>
								<input id="ns-path" class="input mono" bind:value={d.path} aria-invalid={invalid?.field === 'path'} aria-describedby="ns-path-help" />
								<p class="help error" id="ns-path-help">{help('path')}</p>
							</div>
						</div>
						<p class="help">{t.tokenHelp} <code>MANI_WEBHOOK_TOKEN</code>.</p>
					{/if}
					<div class="field">
						<label for="ns-task">{t.task}</label>
						<textarea id="ns-task" class="input" rows="3" bind:value={d.prompt} aria-invalid={invalid?.field === 'prompt'} aria-describedby="ns-task-help"></textarea>
						<p class="help error" id="ns-task-help">{help('prompt')}</p>
					</div>
					{#if error}
						<div class="banner error" role="alert"><Icon name="x" /><span>{error}</span></div>
					{/if}
					<div class="modal-foot">
						<span></span>
						<div class="row">
							<Dialog.Close type="button" class="btn secondary">{t.cancel}</Dialog.Close>
							<button class="btn primary" disabled={busy}>{busy ? t.adding : t.addSchedule}</button>
						</div>
					</div>
				</form>
			{/if}
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>

<style>
	.help:empty {
		display: none;
	}
</style>
