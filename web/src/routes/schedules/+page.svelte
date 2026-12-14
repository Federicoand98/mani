<script lang="ts">
	import { onMount } from 'svelte';
	import { agentsApi, schedulesApi } from '#lib/api/client.ts';
	import type { AgentSummary, Schedule } from '#lib/api/types.ts';
	import Icon from '#lib/components/Icon.svelte';
	import NewScheduleDialog from '#lib/components/NewScheduleDialog.svelte';
	import { m } from '#lib/messages/en.ts';
	import { sourceLabel, when } from '#lib/runs/runs.ts';
	import { deleteTrigger, relative, stateTone, whenLabel } from '#lib/schedules/schedules.ts';
	import { pageTitle, toast } from '#lib/state.svelte.ts';

	const t = m.schedules;
	const POLL_MS = 3000;

	let list = $state<Schedule[] | null>(null);
	let error = $state('');
	let busy = $state('');
	let checkedAt = $state(0);
	let now = $state(Date.now());
	let visible = $state(true);
	/** The row asking to confirm its deletion: path + trigger id. */
	let confirming = $state('');
	/** Deleted rows, hidden until the daemon rescans the file and the list drops them. */
	let gone = $state<string[]>([]);

	let adding = $state(false);
	let agents = $state<AgentSummary[]>([]);

	async function openNew() {
		try {
			agents = (await agentsApi.list()).agents;
			adding = true;
		} catch (e) {
			toast((e as Error).message);
		}
	}

	let seq = 0;

	// load applies only the newest answer: a poll sent before a Pause must not undo it.
	async function load() {
		const n = ++seq;
		checkedAt = Date.now(); // before the request: a slow server still gets one GET every 3 s
		try {
			const res = await schedulesApi.list();
			if (n !== seq) return;
			list = res.schedules;
			const keys = new Set(res.schedules.flatMap((s) => s.triggers.map((tr) => s.path + tr.id)));
			gone = gone.filter((k) => keys.has(k));
			error = '';
		} catch (e) {
			if (n === seq && !list) error = (e as Error).message; // a missed poll is retried on the next tick
		}
	}

	async function act(key: string, call: () => Promise<unknown>, done = '') {
		busy = key;
		try {
			await call();
			if (done) toast(done);
			await load();
		} catch (e) {
			toast((e as Error).message);
		} finally {
			busy = '';
		}
	}

	onMount(() => {
		load();
		const onVis = () => {
			visible = document.visibilityState === 'visible';
			if (visible) load();
		};
		document.addEventListener('visibilitychange', onVis);
		// Decision M5-5: every 3 s, only while the tab is visible.
		const id = setInterval(() => {
			now = Date.now();
			if (visible && now - checkedAt >= POLL_MS) load();
		}, 1000);
		return () => {
			clearInterval(id);
			document.removeEventListener('visibilitychange', onVis);
		};
	});

	const runTone = (s: string) => (s === 'ok' ? 'ok' : s === 'error' ? 'error' : 'muted');
</script>

<svelte:head><title>{pageTitle(t.title)}</title></svelte:head>

<div class="head">
	<div>
		<h1>{t.title}</h1>
		<p class="sm mu">{t.subtitle}</p>
	</div>
	<button class="btn primary" onclick={openNew}><Icon name="plus" size={16} />{t.add}</button>
</div>

<NewScheduleDialog bind:open={adding} {agents} onadded={(msg) => (toast(msg), load())} />

{#if error}
	<div class="banner error" role="alert"><Icon name="warn" /><span>{error}</span></div>
{:else if list === null}
	<div class="card stack" aria-busy="true"><span class="sr-only">{t.loading}</span><div class="skeleton" style="width:40%"></div><div class="skeleton"></div></div>
{:else if !list.length}
	<div class="card">
		<div class="empty">
			<div class="icon"><Icon name="clock" size={24} /></div>
			<h2 class="h3">{t.emptyTitle}</h2>
			<p>{t.emptyBody}</p>
			<a class="btn secondary" href="/agents">{t.openAgents}</a>
		</div>
	</div>
{:else}
	{#each list as s (s.path)}
		{@const id = 'sc-' + s.path}
		{@const running = s.state === 'active'}
		<section class="card flush" aria-labelledby={id}>
			<div class="top">
				<div class="grow">
					<h2 class="h3" {id}>{s.agent}</h2>
					<a class="cap mono" href="/agents/{s.path.split('/').map(encodeURIComponent).join('/')}?block=run" title={t.editRun}>{s.path}</a>
				</div>
				<span class="badge {stateTone(s.state)}">{t.states[s.state] ?? s.state}</span>
				{#if s.state === 'paused'}
					<button class="btn secondary small" disabled={busy !== ''} onclick={() => act(s.path, () => schedulesApi.resume(s.path))}><Icon name="play" size={14} />{t.resume}</button>
				{:else}
					<button class="btn secondary small" disabled={busy !== ''} onclick={() => act(s.path, () => schedulesApi.pause(s.path))}><Icon name="stop" size={14} />{t.pause}</button>
				{/if}
			</div>

			{#if (s.state === 'locked' || s.state === 'error') && s.error}
				<div class="banner {s.state === 'error' ? 'error' : 'info'} inset"><Icon name={s.state === 'error' ? 'warn' : 'lock'} /><span><b>{s.state === 'error' ? t.errorTitle : t.lockedTitle}</b> {s.error}</span></div>
			{/if}

			<div class="table-wrap">
				<table class="table">
					<thead>
						<tr><th class="w-id">{t.colTrigger}</th><th class="w-type hide-s">{t.colType}</th><th>{t.colNext}</th><th class="hide-s">{t.colLast}</th><th class="w-act"></th></tr>
					</thead>
					<tbody>
						{#each s.triggers.filter((tr) => !gone.includes(s.path + tr.id)) as tr (tr.id)}
							{#if confirming === s.path + tr.id}
							<tr class="confirm">
								<td colspan="5">
									<div class="ask sm">
										<span class="grow">{t.confirmDelete(whenLabel(tr), s.path.split('/').pop() ?? s.path)}</span>
										<button class="btn ghost small" disabled={busy !== ''} onclick={() => (confirming = '')}>{t.cancel}</button>
										<button class="btn danger small" disabled={busy !== ''} onclick={() => act(s.path + tr.id, async () => { await deleteTrigger(s.path, tr); gone.push(s.path + tr.id); confirming = ''; }, t.deleted(whenLabel(tr)))}>{t.delete}</button>
									</div>
								</td>
							</tr>
							{:else}
							<tr>
								<td class="mono sm id" title={tr.id}>{tr.id}</td>
								<td class="sm hide-s">{t.types[tr.type] ?? tr.type}</td>
								<td class="sm num">
									{#if tr.error}<span class="bad">{tr.error}</span>
									{:else if tr.next}<span title={when(tr.next)}>{relative(tr.next, now)}</span>
									{:else}<span class="mu">{tr.type === 'webhook' ? t.onRequest : t.notRunning}</span>{/if}
								</td>
								<td class="sm num hide-s">{#if tr.last}{when(tr.last)}{:else}<span class="mu">{t.never}</span>{/if}</td>
								<td class="r">
									<button class="btn ghost small" aria-label={t.runNowOf(tr.id)} disabled={busy !== '' || !running} onclick={() => act(s.path + tr.id, () => schedulesApi.runNow(s.path, tr.id), t.queued(tr.id))}><Icon name="play" size={14} /><span class="lbl">{t.runNow}</span></button>
									<button class="btn ghost small" aria-label={t.deleteOf(tr.id)} disabled={busy !== ''} onclick={() => (confirming = s.path + tr.id)}><Icon name="trash" size={14} /></button>
								</td>
							</tr>
							{/if}
						{/each}
					</tbody>
				</table>
			</div>

			<div class="foot sm">
				<span>
					{#if s.queue.durable}
						{t.durableQueue(s.queue.path ?? '')}{#if s.queue.stats}{" "}<span class="mu">- {t.counts(s.queue.stats.pending, s.queue.stats.running, s.queue.stats.failed)}</span>{/if}
					{:else}
						{t.memoryQueue} <span class="mu">{t.memoryHint}</span>
					{/if}
				</span>
				{#if s.lastRun}
					<a class="last" href="/runs/{s.lastRun.id}">
						<span class="mu">{t.lastRun}</span>
						<span class="badge {runTone(s.lastRun.status)}">{m.runs.statuses[s.lastRun.status] ?? s.lastRun.status}</span>
						{sourceLabel(s.lastRun.source)} <span class="mu num">{when(s.lastRun.startedAt)}</span>
					</a>
				{:else}
					<span class="mu">{t.noRun}</span>
				{/if}
			</div>
		</section>
	{/each}
{/if}

<style>
	.head {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}
	.h3 {
		font-size: 16px;
		line-height: 24px;
	}
	.grow {
		flex: 1;
		min-width: 0;
	}
	.top {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 14px 16px;
		flex-wrap: wrap;
	}
	.top a {
		color: var(--mu);
	}
	.inset {
		margin: 0 16px 12px;
	}
	.table {
		table-layout: fixed;
	}
	.w-id {
		width: 28%;
	}
	.w-type {
		width: 14%;
	}
	.id {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.w-act {
		width: 180px;
	}
	.confirm td {
		background: var(--ert);
	}
	.ask {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.table .r {
		text-align: right;
	}
	.bad {
		color: var(--er);
	}
	.foot {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 12px 16px;
		border-top: 1px solid var(--bd);
		flex-wrap: wrap;
	}
	.last {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		color: inherit;
		text-decoration: none;
	}
	.last:hover {
		text-decoration: underline;
	}
	.num {
		font-variant-numeric: tabular-nums;
	}
	@media (max-width: 720px) {
		.hide-s {
			display: none;
		}
		.w-id {
			width: 38%;
		}
		.w-act {
			width: 112px;
		}
		.r .btn {
			padding: 0 10px;
		}
		.lbl {
			position: absolute;
			width: 1px;
			height: 1px;
			overflow: hidden;
			clip-path: inset(50%);
		}
	}
</style>
