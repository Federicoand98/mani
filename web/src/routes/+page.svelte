<script lang="ts">
	import Icon from '#lib/components/Icon.svelte';
	import { m } from '#lib/messages/en.ts';
	import { app, enabledProviders, pageTitle } from '#lib/state.svelte.ts';

	const t = m.home;
	import { onMount } from 'svelte';
	import { agentsApi, api, approvalsApi, runsApi, schedulesApi } from '#lib/api/client.ts';
	import type { AgentSummary, Approval, RunList, Schedule } from '#lib/api/types.ts';
	import { remaining } from '#lib/approvals/approvals.ts';
	import { when } from '#lib/runs/runs.ts';
	import { nextStarts, relative } from '#lib/schedules/schedules.ts';
	import { signInHref } from '#lib/agents/files.ts';

	const connected = $derived(enabledProviders().length);
	let chats = $state(0);
	let agents = $state<AgentSummary[]>([]);
	const agentCount = $derived(agents.length);
	agentsApi.list().then((r) => (agents = r.agents), () => {});
	api.conversations().then((r) => (chats = r.conversations.length), () => {});

	// Recent runs (decision M5-7): the last day, errors first.
	let recent = $state<RunList | null>(null);
	runsApi.list('?period=24h&limit=200').then((r) => (recent = r), () => {});
	const errors = $derived(recent?.runs.filter((r) => r.status === 'error') ?? []);
	const runningCount = $derived(recent?.runs.filter((r) => r.status === 'running').length ?? 0);
	const highlights = $derived((errors.length ? errors : (recent?.runs ?? [])).slice(0, 3));

	// Waiting for you and Next starts (M6): refreshed every 3 s while the tab is visible (M5-5).
	let approvals = $state<Approval[]>([]);
	let schedules = $state<Schedule[]>([]);
	let now = $state(Date.now());
	// Agents that will not start: locked, in error, or with a webhook that cannot listen (M6-8).
	// Plus the agents without a schedule whose last start needed a sign-in (chat, a run by hand: M7-11).
	const stuck = $derived([
		...schedules.flatMap((s) => {
			const why = s.state === 'locked' || s.state === 'error' ? s.error : s.triggers.find((t) => t.error)?.error;
			return why ? [{ agent: s.agent, path: s.path, error: why, signIn: s.state === 'error' && s.needsSignIn }] : [];
		}),
		...agents
			.filter((a) => a.needsSignIn && !schedules.some((s) => s.path === a.path))
			.map((a) => ({ agent: a.name, path: a.path, error: a.startError, signIn: true }))
	]);
	const starts = $derived(nextStarts(schedules));
	function poll() {
		if (app.connection !== 'ok' || document.visibilityState !== 'visible') return;
		approvalsApi.list().then((r) => (approvals = r.approvals), () => {});
		schedulesApi.list().then((r) => (schedules = r.schedules), () => {});
	}
	onMount(() => {
		poll();
		let ticks = 0;
		const id = setInterval(() => {
			now = Date.now();
			if (++ticks % 3 === 0) poll();
		}, 1000);
		return () => clearInterval(id);
	});
</script>

<svelte:head><title>{pageTitle(t.title)}</title></svelte:head>

<div>
	<h1>{t.title}</h1>
</div>

{#if approvals.length || stuck.length}
	<section class="card start waiting">
		<div class="row between">
			<h2>{t.waiting}</h2>
			{#if approvals.length}<a class="btn ghost small" href="/approvals">{t.openApprovals}</a>{/if}
		</div>
		<div class="recent">
			{#each approvals.slice(0, 3) as a (a.id)}
				<a class="step" href="/approvals">
					<span class="tick warn"><Icon name="lock" /></span>
					<span class="grow"><b class="sm">{t.asks(a.acting || a.agent, a.tool)}</b><span class="sm mu ellipsis">{a.preview}</span></span>
					<span class="cap num">{remaining(a.expires, now)}</span>
				</a>
			{/each}
			{#each stuck as s (s.path)}
				<a class="step" href={s.signIn ? signInHref(s.path) : '/schedules'}>
					<span class="tick warn"><Icon name={s.signIn ? 'lock' : 'warn'} /></span>
					<span class="grow"><b class="sm">{s.signIn ? t.needsSignIn(s.agent) : t.notStarting(s.agent)}</b><span class="sm mu ellipsis">{s.error}</span></span>
					<span class="cap">{s.signIn ? t.signIn : t.openSchedules}</span>
				</a>
			{/each}
		</div>
	</section>
{/if}

<section class="card start">
	<h2>{t.getStarted}</h2>
	<a class="step" href="/providers">
		<span class:done={connected > 0} class="tick"><Icon name={connected > 0 ? 'check' : 'circle'} /></span>
		<span class="grow">
			<b>{t.connect}</b>
			<span class="sm mu">{connected > 0 ? t.connectDone(connected) : t.connectTodo}</span>
		</span>
		{#if connected > 0}<span class="cap">{t.done}</span>{/if}
	</a>
	<a class="step" href="/chat">
		<span class:done={chats > 0} class="tick"><Icon name={chats > 0 ? 'check' : 'circle'} /></span>
		<span class="grow">
			<b>{t.chat}</b>
			<span class="sm mu">{chats > 0 ? t.chatDone(chats) : t.chatTodo}</span>
		</span>
		{#if chats > 0}<span class="cap">{t.done}</span>{/if}
	</a>
	<a class="step" href={agentCount > 0 ? "/agents" : "/agents/new"}>
		<span class:done={agentCount > 0} class="tick"><Icon name={agentCount > 0 ? 'check' : 'circle'} /></span>
		<span class="grow">
			<b>{t.agents}</b>
			<span class="sm mu">{agentCount > 0 ? t.agentsDone(agentCount) : t.agentsTodo}</span>
		</span>
	</a>
	<div class="next">
		<span class="cap">{t.next}</span>
		<ul>
			{#each t.nextItems as item (item)}<li class="sm mu">{item}</li>{/each}
		</ul>
	</div>
</section>

{#if schedules.length}
	<section class="card start">
		<div class="row between">
			<h2>{t.nextStarts}</h2>
			<a class="btn ghost small" href="/schedules">{t.openSchedules}</a>
		</div>
		{#if starts.length}
			<div class="recent">
				{#each starts as s (s.path + s.id)}
					<a class="step" href="/schedules">
						<span class="grow"><b class="sm">{s.agent}</b><span class="sm mu ellipsis">{s.id}</span></span>
						<span class="cap num" title={new Date(s.next).toLocaleString()}>{relative(s.next, now)}</span>
					</a>
				{/each}
			</div>
		{:else}
			<p class="sm mu">{t.noStarts}</p>
		{/if}
	</section>
{/if}

{#if recent && (recent.runs.length || agentCount > 0)}
	<section class="card start">
		<div class="row between">
			<h2>{t.recentRuns}</h2>
			<a class="btn ghost small" href="/runs">{t.allRuns}</a>
		</div>
		{#if recent.runs.length}
			<div class="row counts sm">
				<span><b>{recent.runs.length}{recent.next ? '+' : ''}</b> <span class="mu">{t.today}</span></span>
				<a href="/runs?status=error&period=24h"><b class:bad={errors.length > 0}>{errors.length}</b> <span class="mu">{t.errors}</span></a>
				{#if runningCount}<span><b>{runningCount}</b> <span class="mu">{t.running}</span></span>{/if}
			</div>
			<div class="recent">
				{#each highlights as r (r.id)}
					<a class="step" href="/runs/{r.id}">
						<span class="badge {r.status === 'error' ? 'error' : r.status === 'ok' ? 'ok' : 'muted'}">{m.runs.statuses[r.status] ?? r.status}</span>
						<span class="grow"><b class="sm">{r.agent || m.runs.unknownAgent}</b><span class="sm mu ellipsis">{r.task}</span></span>
						<span class="cap">{when(r.startedAt)}</span>
					</a>
				{/each}
			</div>
		{:else}
			<p class="sm mu">{t.noRuns}</p>
		{/if}
	</section>
{/if}

<style>
	.between {
		justify-content: space-between;
	}
	.counts {
		gap: 16px;
	}
	.counts a {
		color: inherit;
		text-decoration: none;
	}
	.bad {
		color: var(--er);
	}
	.recent {
		display: flex;
		flex-direction: column;
	}
	.ellipsis {
		display: block;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.start {
		display: flex;
		flex-direction: column;
		gap: 12px;
		max-width: 640px;
	}
	.step {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 12px;
		margin: 0 -12px;
		border-radius: 10px;
		color: var(--tx);
		text-decoration: none;
	}
	.step:hover {
		background: var(--sk);
		color: var(--tx);
	}
	.step b {
		display: block;
		font-size: 15px;
	}
	.tick {
		color: var(--bs);
		display: grid;
	}
	.tick.done {
		color: var(--ok);
	}
	.tick.warn {
		color: var(--wa);
	}
	.waiting {
		border-color: var(--wa);
	}
	.num {
		font-variant-numeric: tabular-nums;
	}
	.grow {
		flex: 1;
		min-width: 0;
	}
	.next {
		border-top: 1px solid var(--bd);
		padding-top: 12px;
	}
	.next ul {
		margin: 6px 0 0;
		padding-left: 20px;
	}
</style>
