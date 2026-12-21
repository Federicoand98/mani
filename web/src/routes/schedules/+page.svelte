<script lang="ts">
	import { onMount } from 'svelte';
	import { agentsApi, schedulesApi } from '#lib/api/client.ts';
	import type { AgentSummary, Schedule } from '#lib/api/types.ts';
	import Icon from '#lib/components/Icon.svelte';
	import NewScheduleDialog from '#lib/components/NewScheduleDialog.svelte';
	import { m } from '#lib/messages/en.ts';
	import { when } from '#lib/runs/runs.ts';
	import { deleteTrigger, groups, relative } from '#lib/schedules/schedules.ts';
	import { agentHref, signInHref } from '#lib/agents/files.ts';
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

	// Decision M6.5-3: one table, the rows of an agent together; deleted rows left out.
	const shown = $derived(
		groups(list ?? [])
			.map((g) => ({ ...g, rows: g.rows.filter((r) => !gone.includes(g.path + r.id)) }))
			.filter((g) => g.rows.length)
	);

	const editHref = (path: string) => agentHref(path, 'run');
	const fileOf = (path: string) => path.split('/').pop() ?? path;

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
</script>

<svelte:head><title>{pageTitle(t.title)}</title></svelte:head>

<div class="head">
	<h1>{t.title}</h1>
	<button class="btn primary" onclick={openNew}><Icon name="plus" size={16} />{t.add}</button>
</div>

<NewScheduleDialog bind:open={adding} {agents} onadded={(msg) => (toast(msg), load())} />

{#if error}
	<div class="banner error" role="alert"><Icon name="warn" /><span>{error}</span></div>
{:else if list === null}
	<div class="card stack" aria-busy="true"><span class="sr-only">{t.loading}</span><div class="skeleton" style="width:40%"></div><div class="skeleton"></div></div>
{:else if !shown.length}
	<div class="card">
		<div class="empty">
			<div class="icon"><Icon name="clock" size={24} /></div>
			<h2 class="h3">{t.emptyTitle}</h2>
			<p>{t.emptyBody}</p>
			<button class="btn primary" onclick={openNew}><Icon name="plus" size={16} />{t.add}</button>
		</div>
	</div>
{:else}
	<div class="card flush table-wrap">
		<table class="table sched">
			<colgroup><col class="c-agent" /><col /><col /><col class="hide-s" /><col class="c-act" /></colgroup>
			<thead>
				<tr><th>{t.colAgent}</th><th>{t.colWhen}</th><th>{t.colNext}</th><th class="hide-s">{t.colLast}</th><th><span class="sr-only">{t.actions}</span></th></tr>
			</thead>
			{#each shown as g (g.path)}
				{@const running = g.state === 'active'}
				<tbody aria-label={g.agent}>
					{#each g.rows as r, i (r.id)}
						<tr class:paused={g.paused} class:confirm={confirming === g.path + r.id}>
							{#if i === 0}
								<td class="agent" rowspan={g.rows.length}>
									<a class="name" href={editHref(g.path)} title={g.path}>{g.agent}</a>
									<div class="meta">
										{#if g.paused}
											<button class="btn secondary small" disabled={busy !== ''} onclick={() => act(g.path, () => schedulesApi.resume(g.path))}><Icon name="play" size={14} />{t.resume}</button>
											<span class="badge muted">{t.paused}</span>
										{:else}
											<button class="btn ghost small" disabled={busy !== ''} onclick={() => act(g.path, () => schedulesApi.pause(g.path))}><Icon name="stop" size={14} />{t.pause}</button>
										{/if}
										{#if g.failed}
											<a class="badge error" href="/runs?agent={encodeURIComponent(g.agent)}&status=error" title={t.openFailed}>{t.failed(g.failed)}</a>
										{/if}
										{#if g.lastRun}
											{@const status = m.runs.statuses[g.lastRun.status] ?? g.lastRun.status}
											<a class="last" href="/runs/{g.lastRun.id}" title={t.lastRun(status)} aria-label={t.lastRun(status)}><span class="dot-s {g.lastRun.status}"></span></a>
										{/if}
									</div>
								</td>
							{/if}
							{#if confirming === g.path + r.id}
								<td colspan="2" class="sm">{t.confirmDelete(r.when, fileOf(g.path))}</td>
								<td class="r" colspan="2">
									<button class="btn ghost small" disabled={busy !== ''} onclick={() => (confirming = '')}>{t.cancel}</button>
									<button class="btn danger small" disabled={busy !== ''} onclick={() => act(g.path + r.id, async () => { await deleteTrigger(g.path, r.trigger); gone.push(g.path + r.id); confirming = ''; }, t.deleted(r.when))}>{t.delete}</button>
								</td>
							{:else}
								<td><span class="when">{r.when}</span>{#if r.task}<span class="task" title={r.task}>{r.task}</span>{/if}</td>
								<td class="sm num">
									{#if g.state === 'locked'}<span class="quiet" title={g.error}><Icon name="lock" size={16} />{t.locked}</span>
									{:else if g.state === 'error' && g.needsSignIn}<a class="bad" href={signInHref(g.path)} title={g.error}><Icon name="lock" size={16} />{t.needsSignIn}</a>
									{:else if g.state === 'error' || r.error}<span class="bad" title={r.error || g.error}><Icon name="warn" size={16} /><span class="msg">{r.error || g.error}</span></span>
									{:else if g.paused}{t.paused}
									{:else if r.next}<span title={when(r.next)}>{relative(r.next, now)}</span>
									{:else}<span class="mu">{r.trigger.type === 'webhook' ? t.onRequest : t.notRunning}</span>{/if}
								</td>
								<td class="sm num hide-s">{#if r.last}{when(r.last)}{:else}<span class="mu">{t.never}</span>{/if}</td>
								<td class="r">
									<button class="btn ghost small" aria-label={t.runNowOf(r.when)} disabled={busy !== '' || !running} onclick={() => act(g.path + r.id, () => schedulesApi.runNow(g.path, r.id), t.queued(r.when))}><Icon name="play" size={14} /><span class="lbl">{t.runNow}</span></button>
									<button class="icon-btn danger" aria-label={t.deleteOf(r.when)} disabled={busy !== ''} onclick={() => (confirming = g.path + r.id)}><Icon name="trash" size={16} /></button>
								</td>
							{/if}
						</tr>
					{/each}
				</tbody>
			{/each}
		</table>
	</div>
{/if}

<style>
	.head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 16px;
		flex-wrap: wrap;
	}
	.h3 {
		font-size: 16px;
		line-height: 24px;
	}
	.sched {
		table-layout: fixed;
	}
	.c-agent {
		width: 22%;
	}
	.c-act {
		width: 148px;
	}
	.sched td {
		padding: 10px 16px;
	}
	.sched tbody + tbody {
		border-top: 1px solid var(--bd);
	}
	.agent {
		vertical-align: top;
		border-right: 1px solid color-mix(in srgb, var(--bd) 55%, transparent);
	}
	.name {
		display: block;
		font-weight: 700;
		color: var(--tx);
		text-decoration: none;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.name:hover {
		text-decoration: underline;
		text-underline-offset: 3px;
	}
	.meta {
		display: flex;
		align-items: center;
		gap: 6px;
		margin-top: 8px;
		flex-wrap: wrap;
	}
	.meta .btn.ghost {
		margin-left: -10px;
	}
	.meta .badge {
		text-decoration: none;
	}
	.last {
		display: inline-grid;
		place-items: center;
		width: 24px;
		height: 24px;
	}
	.dot-s {
		width: 8px;
		height: 8px;
		border-radius: 50%;
		background: var(--mu);
	}
	.dot-s.ok {
		background: var(--ok);
	}
	.dot-s.error {
		background: var(--er);
	}
	.when {
		font-weight: 600;
	}
	.task {
		display: block;
		font-size: 13px;
		line-height: 18px;
		color: var(--mu);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.paused td:not(.agent) {
		color: var(--mu);
	}
	.paused td:not(.agent) .when {
		font-weight: 500;
	}
	.bad,
	.quiet {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		max-width: 100%;
	}
	.bad {
		color: var(--er);
	}
	.bad :global(svg),
	.quiet :global(svg) {
		flex: none;
	}
	.quiet {
		color: var(--mu);
	}
	.msg {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.confirm td:not(.agent) {
		background: var(--ert);
	}
	.r {
		text-align: right;
		white-space: nowrap;
	}
	.r .btn.ghost:disabled {
		background: transparent;
		border-color: transparent;
		opacity: 0.4;
	}
	.icon-btn {
		width: 32px;
		height: 32px;
		border-radius: 8px;
		border: 0;
		background: transparent;
		color: var(--mu);
		display: inline-grid;
		place-items: center;
		cursor: pointer;
		vertical-align: middle;
	}
	.icon-btn.danger:hover {
		background: var(--ert);
		color: var(--er);
	}
	.icon-btn:disabled {
		opacity: 0.4;
		cursor: not-allowed;
	}
	.num {
		font-variant-numeric: tabular-nums;
	}
	@media (max-width: 720px) {
		.sched {
			table-layout: auto;
		}
		.sched td {
			padding: 10px;
		}
		.task,
		.hide-s {
			display: none;
		}
		.c-act {
			width: 84px;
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
