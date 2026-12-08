<script lang="ts">
	import type { Component, Snippet } from 'svelte';

	// A warning in the banner chain. Any actions, such as a dismiss button, follow its text.
	interface Props {
		icon: Component;
		text: string;
		children?: Snippet;
	}

	let { icon: Icon, text, children }: Props = $props();
</script>

<div class="bg-base-100 w-full min-h-8.5">
	<div
		class="bg-warning/10 text-warning w-full py-2 px-4 flex items-center justify-center gap-2"
		role="status"
	>
		<Icon class="size-4 shrink-0" />
		<p class="text-xs font-light max-w-2xl">{text}</p>
		{@render children?.()}
	</div>
</div>
