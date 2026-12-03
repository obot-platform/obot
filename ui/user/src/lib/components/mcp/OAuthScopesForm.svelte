<script lang="ts">
	import { m } from '$lib/i18n';
	import { untrack } from 'svelte';

	let { scopes = $bindable(), readonly }: { scopes?: string[]; readonly?: boolean } = $props();
	const scopeFieldId = $props.id();
	const savedOptions = untrack(() => [...new Set(scopes)]);
	let checkedScopes = $state([...savedOptions]);
	let customRows = $state([{ value: '' }]);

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
	<legend id={scopeFieldId} class="text-sm font-medium">{m.mcps_oauth_requested_scopes()}</legend>
	<p id={scopeFieldId + '-hint'} class="text-muted-content text-xs">
		{m.mcps_oauth_requested_scopes_hint()}
	</p>
	<ul class="mt-2 flex list-none flex-col gap-1 p-0">
		{#each savedOptions as scope (scope)}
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
