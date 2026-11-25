<script lang="ts">
	import { m } from '$lib/i18n';
	import { SearchIcon } from '@lucide/svelte';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		onChange: (value: string) => void;
		class?: string;
		placeholder?: string;
		onMouseDown?: (e: MouseEvent) => void;
		onMouseUp?: (e: MouseEvent) => void;
		compact?: boolean;
		value?: string;
		id?: string;
	}

	let {
		onChange,
		class: klass,
		placeholder = m.core_search_projects_placeholder(),
		onMouseDown,
		onMouseUp,
		compact,
		value = '',
		id = `search-input-${placeholder
			.replace(/\.+$/, '')
			.trim()
			.toLowerCase()
			.replace(/\s+/g, '-')}`,
		...restProps
	}: Props = $props();
	let searchTimeout: ReturnType<typeof setTimeout>;
	let input = $state<HTMLInputElement | null>(null);

	function keepEnterInSearch(event: KeyboardEvent) {
		if (event.key !== 'Enter' || event.isComposing || event.keyCode === 229) return;
		event.preventDefault();
	}

	function search(e: Event) {
		const value = (e.target as HTMLInputElement).value;

		// Clear previous timeout
		if (searchTimeout) clearTimeout(searchTimeout);

		// Set new timeout for debounced search
		searchTimeout = setTimeout(() => {
			onChange(value);
		}, 300);
	}

	export function clear() {
		if (input) {
			input.value = '';
		}
		onChange('');
	}
</script>

<label class="relative w-full" {...restProps}>
	<input
		{id}
		bind:this={input}
		{value}
		type="text"
		{placeholder}
		class={twMerge(
			'bg-base-200 peer hover:ring-primary focus:ring-primary w-full rounded-sm px-2.5 py-3 pl-12 ring-2 ring-transparent transition-all duration-200 hover:ring-2 focus:w-full focus:ring-2 focus:outline-hidden',
			compact && 'py-2 pl-8',
			klass
		)}
		oninput={search}
		onkeydown={keepEnterInSearch}
		onmousedown={onMouseDown}
		onmouseup={onMouseUp}
	/>
	<button
		type="button"
		class={twMerge(
			'text-gray peer-focus:text-primary absolute top-1/2 left-4 -translate-y-1/2',
			compact && 'left-2.5'
		)}
		onclick={() => input?.focus()}
	>
		<SearchIcon class={twMerge(compact && 'size-4')} />
	</button>
</label>
