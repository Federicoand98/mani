<script lang="ts">
	import { onMount } from 'svelte';
	import { approvalsApi } from '#lib/api/client.ts';
	import type { Approval } from '#lib/api/types.ts';
	import { RISK_CLASS, RISK_LABEL } from '#lib/agents/tools.ts';
	import { remaining } from '#lib/approvals/approvals.ts';
	import Icon from '#lib/components/Icon.svelte';
	import { m } from '#lib/messages/en.ts';
	import { loadApprovals, pageTitle, toast } from '#lib/state.svelte.ts';

	const t = m.approvals;
	const POLL_MS = 3000;

	let list = $state<Approval[] | null>(null);
	let error = $state('');
	let busy = $state('');
	let checkedAt = $state(0);
	let now = $state(Date.now());
	let visible = $state(true);

	let seq = 0;

	// load applies only the newest answer, as in Schedules.
	async function load() {
		const n = ++seq;
		checkedAt = Date.now();
		try {
			const res = await approvalsApi.list();
			if (n !== seq) return;
			list = res.approvals;
			error = '';
		} catch (e) {
			if (n === seq && !list) error = (e as Error).message;
		}
	}

	// Decision M6-9: Allow and Deny only for this call; a 409 (decided or expired) is a toast.
	async function decide(a: Approval, decision: 'allow' | 'deny') {
		busy = a.id;
		try {
			await approvalsApi.decide(a.id, decision);
			toast(decision === 'allow' ? t.allowed(a.tool) : t.denied(a.tool));
		} catch (e) {
			toast((e as Error).message);
		} finally {
			busy = '';
			loadApprovals();
			load();
		}
	}

	onMount(() => {
		load();
		const onVis = () => {
			visible = document.visibilityState === 'visible';
			if (visible) load();
		};
		document.addEventListener('visibilitychange', onVis);
		// Decision M5-5: every 3 s, only while the tab is visible; the countdown ticks every second.
		const id = setInterval(() => {
			now = Date.now();
			if (visible && now - checkedAt >= POLL_MS) load();
		}, 1000);
		return () => {
			clearInterval(id);
			document.removeEventListener('visibilitychange', onVis);
		};
	});

	const riskOf = (r: string) => (r in RISK_LABEL ? r : 'none') as keyof typeof RISK_LABEL;
	const editorHref = (path: string) => '/agents/' + path.split('/').map(encodeURIComponent).join('/') + '?block=policy';
</script>

<svelte:head><title>{pageTitle(t.title)}</title></svelte:head>

<div>
	<h1>{t.title}</h1>
</div>

{#if error}
	<div class="banner error" role="alert"><Icon name="warn" /><span>{error}</span></div>
{:else if list === null}
	<div class="card stack" aria-busy="true"><span class="sr-only">{t.loading}</span><div class="skeleton" style="width:40%"></div><div class="skeleton"></div></div>
{:else if !list.length}
	<div class="card">
		<div class="empty">
			<div class="icon"><Icon name="hand" size={24} /></div>
			<h2 class="h3">{t.emptyTitle}</h2>
			<p>{t.emptyBody}</p>
			<a class="btn secondary" href="/schedules">{t.openSchedules}</a>
		</div>
	</div>
{:else}
	{#each list as a (a.id)}
		{@const id = 'ap-' + a.id}
		{@const risk = riskOf(a.risk)}
		{@const left = remaining(a.expires, now)}
		{@const gone = left === t.expired}
		<section class="card ask" aria-labelledby={id}>
			<div class="q">
				<Icon name="lock" size={16} />
				<h2 class="h3" {id}>{a.agent}</h2>
				<span>
					{#if a.acting}<b>{a.acting}</b>{#if a.caller}{t.calledBy} <b>{a.caller}</b>,{/if}{:else if a.caller}{t.subagentOf} <b>{a.caller}</b>{/if}
					{t.asks} <code>{a.tool}</code></span>
				<span class="badge {RISK_CLASS[risk]}">{RISK_LABEL[risk]}</span>
				<a class="sm run" href="/runs/{encodeURIComponent(a.runId)}">{t.run}</a>
			</div>
			{#if a.preview}<pre>{a.preview}</pre>{/if}
			<div class="row">
				<span class="sm num" class:bad={gone}>{#if !gone}<span class="mu">{t.left}</span>{' '}{/if}{left}</span>
				<span class="grow"></span>
				{#if a.path}<a class="btn ghost small" href={editorHref(a.path)} title={t.editPolicyHint}>{t.editPolicy}</a>{/if}
				<button class="btn secondary small" disabled={busy !== '' || gone} onclick={() => decide(a, 'deny')}>{t.deny}</button>
				<button class="btn primary small" disabled={busy !== '' || gone} onclick={() => decide(a, 'allow')}>{t.allow}</button>
			</div>
		</section>
	{/each}
{/if}

<style>
	.h3 {
		font-size: 16px;
		line-height: 24px;
	}
	.ask {
		border-color: var(--wa);
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	.q {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		font-size: 14px;
	}
	.run {
		margin-left: auto;
	}
	pre {
		margin: 0;
		background: var(--code-bg);
		color: var(--code-tx);
		border-radius: 8px;
		padding: 10px 12px;
		font-family: var(--f-mono);
		font-size: 12.5px;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		max-height: 200px;
		overflow: auto;
	}
	.row {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}
	.grow {
		flex: 1;
	}
	.num {
		font-variant-numeric: tabular-nums;
	}
	.bad {
		color: var(--er);
	}
</style>
