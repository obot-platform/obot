<script lang="ts">
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { AdminService } from '$lib/services';
	import { untrack } from 'svelte';

	interface Props {
		scopes?: string[];
		readonly?: boolean;
		canQueryScopes?: boolean;
		advertisedScopes?: unknown;
		queryURL?: string;
		tunnelName?: string;
	}
	let {
		scopes = $bindable(),
		readonly,
		canQueryScopes,
		advertisedScopes,
		queryURL,
		tunnelName
	}: Props = $props();
	const scopeFieldId = $props.id();
	const savedOptions = untrack(() => [...new Set(scopes)]);
	let checkedScopes = $state([...savedOptions]);
	let customRows = $state([{ value: '' }]);

	let cachedOptions = $derived(
		Array.isArray(advertisedScopes)
			? [...new Set(advertisedScopes.filter((scope): scope is string => typeof scope === 'string'))]
			: []
	);

	let queryTarget = $derived(JSON.stringify([queryURL, tunnelName]));
	const originalTarget = untrack(() => queryTarget);
	let loadingScopes = $state(false);
	let fetchedScopes = $state<string[]>();
	let scopeError = $state('');
	let scopeOptions = $derived(
		fetchedScopes ?? (queryTarget === originalTarget ? cachedOptions : [])
	);
	let controller = $derived.by(() => {
		// Each target owns its request, including cancellation on unmount.
		return { target: queryTarget, request: new AbortController() };
	});
	$effect(() => {
		const { request } = controller;
		fetchedScopes = undefined;
		scopeError = '';
		loadingScopes = false;
		return () => request.abort();
	});
	async function queryScopes() {
		if (!queryURL || loadingScopes) return;
		const { request } = controller;
		loadingScopes = true;
		scopeError = '';
		try {
			const scopes = await AdminService.queryRemoteOAuthScopes(
				queryURL,
				tunnelName,
				request.signal
			);
			if (!request.signal.aborted) fetchedScopes = scopes;
		} catch (error) {
			if (!request.signal.aborted)
				scopeError = error instanceof Error ? error.message : m.mcps_oauth_query_failed();
		} finally {
			if (!request.signal.aborted) loadingScopes = false;
		}
	}

	let visibleScopes = $derived([...new Set([...scopeOptions, ...savedOptions, ...checkedScopes])]);

	function updateScopes() {
		const custom = customRows.flatMap((row) => row.value.trim().split(/\s+/).filter(Boolean));
		scopes = [...new Set([...checkedScopes, ...custom])];
	}

	function toggleScope(scope: string, selected: boolean) {
		if (selected) {
			checkedScopes = [...new Set([...checkedScopes, scope])];
		} else {
			checkedScopes = checkedScopes.filter((value) => value !== scope);
			for (const row of customRows) {
				const tokens = row.value.trim().split(/\s+/);
				if (tokens.includes(scope)) row.value = tokens.filter((token) => token !== scope).join(' ');
			}
			customRows = customRows.filter((row) => row.value.trim());
			customRows.push({ value: '' });
		}
		updateScopes();
	}

	function editCustomScope(row: { value: string }, value: string) {
		row.value = value;
		if (customRows.at(-1)?.value.trim()) customRows.push({ value: '' });
		while (customRows.length > 1 && !customRows.at(-2)?.value.trim()) customRows.pop();
		updateScopes();
	}
</script>

<fieldset
	class="min-w-0"
	aria-labelledby={scopeFieldId}
	aria-describedby={scopeFieldId + '-hint'}
	disabled={readonly}
>
	<div class="flex items-center justify-between gap-2">
		<h4 id={scopeFieldId} class="text-sm font-medium">{m.mcps_oauth_requested_scopes()}</h4>
		{#if canQueryScopes && !readonly}
			<button
				type="button"
				class="btn btn-secondary shrink-0"
				disabled={!queryURL || loadingScopes}
				onclick={queryScopes}
			>
				{#if loadingScopes}<Loading class="size-4" />{/if}
				{m.mcps_oauth_query_scopes()}
			</button>
		{/if}
	</div>
	<p id={scopeFieldId + '-hint'} class="text-muted-content text-xs">
		{m.mcps_oauth_requested_scopes_hint()}
	</p>
	{#if scopeError}<p role="alert">{scopeError}</p>
	{:else if fetchedScopes?.length === 0}<p role="status">{m.mcps_oauth_query_empty()}</p>{/if}
	<ul class="mt-2 flex list-none flex-col gap-1 p-0">
		{#each visibleScopes as scope (scope)}
			<li>
				<label class="flex w-fit max-w-full items-start gap-2 py-1 text-sm">
					<input
						type="checkbox"
						class="mt-0.5 shrink-0"
						checked={scopes?.includes(scope) ?? false}
						onchange={(event) => toggleScope(scope, event.currentTarget.checked)}
					/>
					<span class="min-w-0 [overflow-wrap:anywhere]">{scope}</span>
				</label>
			</li>
		{/each}
		{#if !readonly}
			{#each customRows as row (row)}
				<li>
					<input
						class="input w-full"
						aria-label={m.mcps_oauth_custom_scope()}
						placeholder={m.mcps_oauth_custom_scope()}
						value={row.value}
						oninput={(event) => editCustomScope(row, event.currentTarget.value)}
						onblur={() => {
							if (!row.value.trim() && row !== customRows.at(-1)) {
								customRows = customRows.filter((item) => item !== row);
							}
						}}
					/>
				</li>
			{/each}
		{/if}
	</ul>
</fieldset>
