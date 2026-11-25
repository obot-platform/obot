<script lang="ts">
	import ResponsiveDialog from '$lib/components/ResponsiveDialog.svelte';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import type { PickerConfig, PickerItem } from '../defineForm';
	import { SvelteSet } from 'svelte/reactivity';

	interface Props {
		picker: PickerConfig;
		exclude?: (string | number)[];
		onConfirm: (selected: PickerItem[]) => void;
	}

	let { picker, exclude = [], onConfirm }: Props = $props();

	let dialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let query = $state('');
	let items = $state<PickerItem[]>([]);
	let loading = $state(false);
	let error = $state('');
	let selected = new SvelteSet<string | number>();
	let controller: AbortController | undefined;

	let visible = $derived(items.filter((item) => !exclude.includes(item.id)));

	export function open() {
		query = '';
		selected.clear();
		dialog?.open();
		void refresh();
	}

	async function refresh() {
		controller?.abort();
		controller = new AbortController();
		const current = controller;
		loading = true;
		error = '';
		try {
			const result = await picker.load(query, current.signal);
			if (current !== controller || current.signal.aborted) return;
			items = result;
		} catch (err) {
			if (current.signal.aborted) return;
			error = err instanceof Error ? err.message : m.core_unknown_error_occurred();
		} finally {
			if (!current.signal.aborted) loading = false;
		}
	}

	function confirm() {
		onConfirm(items.filter((item) => selected.has(item.id)));
		dialog?.close();
	}
</script>

<ResponsiveDialog bind:this={dialog} title={picker.title()}>
	<div class="flex flex-col gap-3">
		<label class="flex flex-col gap-1 text-sm font-light">
			{m.core_search_placeholder()}
			<input
				type="search"
				class="text-input-filled"
				bind:value={query}
				oninput={() => void refresh()}
				onkeydown={(event) => {
					if (event.key === 'Enter') event.preventDefault();
				}}
			/>
		</label>
		{#if loading}
			<div class="flex justify-center py-6"><Loading class="size-6" /></div>
		{:else if error}
			<p class="text-error text-sm" role="alert">{error}</p>
		{:else if visible.length === 0}
			<p class="text-muted-content py-6 text-center text-sm">
				{picker.empty?.() ?? m.core_no_results_found()}
			</p>
		{:else}
			<ul class="flex max-h-80 flex-col gap-2 overflow-y-auto">
				{#each visible as item (item.id)}
					<li>
						<label class="flex items-center gap-2 text-sm">
							<input
								type="checkbox"
								class="checkbox checkbox-sm"
								checked={selected.has(item.id)}
								onchange={(event) => {
									if (event.currentTarget.checked) selected.add(item.id);
									else selected.delete(item.id);
								}}
							/>
							<span>
								{#each picker.columns as column, index (column.key)}
									{#if index > 0}<span class="text-muted-content"> · </span>{/if}
									{item[column.key] ?? ''}
								{/each}
							</span>
						</label>
					</li>
				{/each}
			</ul>
		{/if}
		<div class="flex justify-end gap-2">
			<button type="button" class="btn btn-secondary text-sm" onclick={() => dialog?.close()}>
				{m.common_cancel()}
			</button>
			<button type="button" class="btn btn-primary text-sm" onclick={confirm}>
				{picker.confirmLabel?.() ?? m.core_add()}
			</button>
		</div>
	</div>
</ResponsiveDialog>
