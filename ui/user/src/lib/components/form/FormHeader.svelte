<script lang="ts">
	import IconButton from '$lib/components/primitives/IconButton.svelte';
	import { Trash2 } from '@lucide/svelte';
	import type { Snippet } from 'svelte';

	interface Props {
		title: string;
		readonly?: boolean;
		onDelete?: () => void;
		deleteLabel?: string;
		deleteDisabled?: boolean;
		beside?: Snippet;
		below?: Snippet;
	}

	let { title, readonly, onDelete, deleteLabel, deleteDisabled, beside, below }: Props = $props();
</script>

<header class="flex w-full flex-col gap-2">
	<div class="flex w-full items-center justify-between gap-4">
		<div class="flex min-w-0 items-center gap-2">
			<h1 class="min-w-0 text-2xl font-semibold">{title}</h1>
			{#if beside}
				{@render beside()}
			{/if}
		</div>
		{#if onDelete && !readonly}
			<IconButton
				variant="danger2"
				disabled={deleteDisabled}
				tooltip={{ text: deleteLabel ?? '' }}
				onclick={onDelete}
			>
				<Trash2 class="size-4" />
			</IconButton>
		{/if}
	</div>
	{#if below}
		{@render below()}
	{/if}
</header>
