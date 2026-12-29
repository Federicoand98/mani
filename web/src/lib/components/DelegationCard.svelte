<script lang="ts">
	import type { Delegation } from '../api/types.ts';
	import { m } from '../messages/en.ts';
	import Icon from './Icon.svelte';

	// What a called agent did (M8.5-8), live and in a saved conversation. answer is
	// what the caller got back: the result of its call to delegate.
	let { delegation: d, answer }: { delegation: Delegation; answer?: string } = $props();

	const t = m.delegation;
	const BADGE: Record<string, string> = { done: 'ok', error: 'error', blocked: 'warn', cancelled: 'muted' };
	const status = (s: string) => t.status[s] ?? s;
	const count = (n: number) => n.toLocaleString('en');
</script>

<details class="delegation" open={d.status === 'error' || undefined}>
	<summary>
		<Icon name="agent" size={14} />
		<b>{d.agent || t.unnamed}</b>
		<span class="task">{d.task}</span>
		<span class="cap num">{t.tokens(count(d.input_tokens + d.output_tokens))}</span>
		<span class="badge {BADGE[d.status] ?? ''}">{status(d.status)}</span>
		<span class="chev"><Icon name="chevron" size={14} /></span>
	</summary>
	<div class="body">
		<div class="cap label">{t.task}</div>
		<pre>{d.task}</pre>
		<div class="cap label">{t.tools}</div>
		{#if d.tools.length}
			<ul>
				{#each d.tools as tool, i (i)}
					<li>
						<b class="mono">{tool.name}</b>
						<span class="arg mono" title={tool.arg}>{tool.arg}</span>
						{#if tool.agent}<span class="cap">{t.by(tool.agent)}</span>{/if}
						<span class="badge {BADGE[tool.status] ?? ''}">{status(tool.status)}</span>
					</li>
				{/each}
			</ul>
		{:else}
			<p class="cap none">{t.noTools}</p>
		{/if}
		{#if answer}
			<div class="cap label">{d.status === 'error' ? t.error : t.answer}</div>
			<pre class:err={d.status === 'error'}>{answer}</pre>
		{/if}
		<p class="cap none">{t.usage(count(d.input_tokens), count(d.output_tokens))}</p>
	</div>
</details>

<style>
	.delegation {
		max-width: 760px;
		width: 100%;
		margin: 0 auto;
		border: 1px solid var(--bd);
		border-left: 3px solid var(--pr);
		border-radius: 10px;
		background: var(--sf);
		font-size: 13px;
		overflow: hidden;
	}
	summary {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 8px 12px;
		cursor: pointer;
		list-style: none;
	}
	summary::-webkit-details-marker {
		display: none;
	}
	summary b,
	summary .num {
		white-space: nowrap;
	}
	.task,
	.arg {
		flex: 1;
		min-width: 0;
		color: var(--mu);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.arg {
		font-size: 12px;
	}
	.chev {
		display: inline-grid;
		color: var(--mu);
		transition: transform 0.15s;
	}
	.delegation[open] .chev {
		transform: rotate(90deg);
	}
	.body {
		border-top: 1px solid var(--bd);
		padding: 8px 12px 12px;
		background: var(--sk);
	}
	.label {
		margin: 8px 0 4px;
	}
	.none {
		margin: 8px 0 0;
	}
	ul {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	li {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	pre {
		margin: 0;
		font-family: inherit;
		line-height: 20px;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		max-height: 240px;
		overflow: auto;
	}
	pre.err {
		color: var(--er);
	}
</style>
