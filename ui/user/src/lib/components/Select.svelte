<script module lang="ts">
	import { m } from '$lib/i18n';

	export interface SelectProps<T> {
		id?: string;
		disabled?: boolean;
		readonly?: boolean;
		options: T[];
		query?: string;
		selected?: string | number;
		multiple?: boolean;
		valueFormat?: 'comma-separated' | 'json';
		onSelect?: (option: T, value?: string | number) => void;
		class?: string;
		classes?: {
			root?: string;
			clear?: string;
			option?: string;
			buttonContent?: string;
		};
		position?: 'top' | 'bottom';
		placeholder?: string;
		searchPlaceholder?: string;
		clearAllLabel?: string;
		onClear?: (option?: T, value?: string | number) => void;
		onClearAll?: () => void;
		buttonStartContent?: Snippet;
		onKeyDown?: (event: KeyboardEvent, params?: { query?: string; results?: T[] }) => void;
		searchInDropdown?: boolean;
		buttonReadOnly?: boolean;
		buttonTitle?: string;
		displayCount?: boolean;
		ariaLabelledby?: string;
		ariaDescribedby?: string;
		invalid?: boolean;
		/**
		 * Renders at most this many matching options, and asks to narrow the search for the rest.
		 * The rest are only reachable by searching, so the cap applies only to a Select that has a
		 * search input: one with searchInDropdown, or a multiple one that is not read-only.
		 * Give capped options distinct labels: options that share a label cannot be told apart by any
		 * search, so if more of them than the cap match, the rest are unreachable.
		 */
		maxRenderedOptions?: number;
	}
</script>

<script
	lang="ts"
	generics="T extends { id: string | number; label: string; disabled?: boolean; searchText?: string }"
>
	import { parseMultiValue, serializeMultiValue } from '$lib/multiValue';
	import { ChevronDown, X, Check, SearchIcon } from '@lucide/svelte';
	import { tick, type Snippet } from 'svelte';
	import { flip } from 'svelte/animate';
	import { fade } from 'svelte/transition';
	import { twMerge } from 'tailwind-merge';

	let {
		id = 'select',
		disabled,
		readonly,
		options,
		onSelect,
		selected = $bindable(),
		query = $bindable(),
		multiple = false,
		valueFormat = 'comma-separated',
		class: klass,
		classes,
		position = 'bottom',
		placeholder,
		searchPlaceholder,
		clearAllLabel,
		onClear,
		onClearAll,
		buttonStartContent,
		onKeyDown,
		searchInDropdown,
		buttonReadOnly,
		buttonTitle,
		displayCount,
		ariaLabelledby,
		ariaDescribedby,
		invalid,
		maxRenderedOptions
	}: SelectProps<T> = $props();
	const selectedValues = $derived.by(() => {
		if (multiple) {
			if (typeof selected === 'string') {
				if (valueFormat === 'json') return parseMultiValue(selected);
				const values =
					selected
						.split(',')
						.map((d) => d.trim())
						.filter(Boolean) ?? [];
				return values;
			}

			if (typeof selected === 'number') {
				return [selected] as number[];
			}

			return [];
		}

		return [selected].filter(Boolean) as (string | number)[];
	});

	let input = $state<HTMLInputElement>();
	let optionHighlightIndex = $state(-1);

	// An option matches the query by its label, or by searchText: other names it is known by,
	// such as a model's ID when its label is a display name.
	let availableOptions = $derived(
		options.filter((option) =>
			[option.label, option.searchText ?? ''].some((text) =>
				text.toLowerCase().includes(query?.toLowerCase() ?? '')
			)
		)
	);

	// The options that are rendered. With thousands of options, rendering all of them makes the
	// page slow and heavy, so maxRenderedOptions lists the first matches and asks for a narrower query.
	// Options whose label or searchText is exactly the query come first, so that an option can be
	// reached by typing it in full, even one whose text is part of more than the cap of others. That
	// holds only for distinct labels, which is why the prop asks for them.
	let hasSearchInput = $derived(searchInDropdown || (multiple && !readonly && !buttonReadOnly));
	let renderedOptions = $derived.by(() => {
		if (!maxRenderedOptions || !hasSearchInput || availableOptions.length <= maxRenderedOptions) {
			return availableOptions;
		}
		const q = query?.toLowerCase() ?? '';
		const isExact = (option: T) =>
			q !== '' && [option.label, option.searchText ?? ''].some((text) => text.toLowerCase() === q);
		return [
			...availableOptions.filter(isExact),
			...availableOptions.filter((option) => !isExact(option))
		].slice(0, maxRenderedOptions);
	});
	let hiddenOptionCount = $derived(availableOptions.length - renderedOptions.length);

	// The option list is only rendered while the dropdown is open: a closed dropdown is hidden, but
	// its options would still be built and kept in the page. It is set on beforetoggle, which comes
	// before the dropdown is shown, so an open dropdown is never painted without its options.
	let open = $state(false);

	let selectedOptions = $derived(
		selectedValues
			.filter(Boolean)
			.map((selectedValue) => options.find((option) => option.id === selectedValue))
			.filter(Boolean) as T[]
	);

	let buttonReadOnlySummary = $derived.by(() => {
		const labels = selectedOptions.map((o) => o.label);
		const n = labels.length;
		if (n === 0) {
			return placeholder ?? '';
		}
		if (n === 1) {
			return labels[0] ?? '';
		}
		if (n === 2) {
			return `${labels[0]}, ${labels[1]}`;
		}
		return m.core_select_summary_more({
			first: labels[0],
			second: labels[1],
			count: n - 2
		});
	});

	let buttonReadOnlySummaryTitle = $derived(selectedOptions.map((o) => o.label).join(', '));

	let popover = $state<HTMLDivElement>();

	function onInput(e: Event) {
		optionHighlightIndex = -1;
		query = (e.target as HTMLInputElement).value;
	}

	function serializeValues(values: (string | number)[]) {
		return valueFormat === 'json' ? serializeMultiValue(values) : values.join(',');
	}

	function handleSelect(option: T) {
		if (option.disabled) return;

		const key = option.id.toString();
		const isSelected = selectedValues.some((d) => d === key);

		if (multiple) {
			if (isSelected) {
				selected = serializeValues(selectedValues.filter((d) => d !== key));
			} else {
				selected = serializeValues([key, ...selectedValues]);
			}
		} else if (!isSelected) {
			selected = key;
		}

		query = '';
		onSelect?.(option, selected);
		popover?.hidePopover();
	}

	function toggle() {
		popover?.togglePopover();
		if (popover?.matches(':popover-open')) {
			tick().then(() => {
				input?.focus();
			});
		}
	}

	const clearBtnClasses =
		'btn btn-square border-transparent size-4 text-muted-content hover:text-base-content';
</script>

<div class={twMerge(classes?.root, (readonly || disabled) && 'pointer-events-none')}>
	<div class="relative flex w-full items-center">
		<div
			{id}
			role="combobox"
			aria-haspopup="listbox"
			aria-expanded={open}
			aria-controls={`${id}-popover`}
			aria-invalid={invalid || undefined}
			data-invalid={invalid ? '' : undefined}
			class={twMerge(
				'select-form text-md flex min-h-10 w-full grow cursor-pointer resize-none items-center gap-2 rounded-lg px-2 py-2 text-left',
				disabled && 'pointer-events-none cursor-default opacity-50',
				multiple && 'flex-wrap',
				invalid && 'border border-error bg-error/20 ring-error ring-1',
				klass
			)}
			style={`anchor-name: --${id}-anchor;`}
			tabindex={readonly || disabled ? -1 : 0}
			onclick={toggle}
			onkeydown={(e) => {
				if (e.key === 'Enter' || e.key === ' ') {
					e.preventDefault();
					toggle();
				}
			}}
			aria-labelledby={ariaLabelledby}
			aria-describedby={ariaDescribedby}
			aria-label={ariaLabelledby ? undefined : placeholder}
		>
			{#if buttonReadOnly}
				{#if buttonStartContent}
					{@render buttonStartContent()}
				{/if}
				{#if buttonTitle}
					<div class="flex-1">{buttonTitle}</div>
				{:else}
					<div
						class="min-w-0 flex-1 truncate text-left"
						title={buttonReadOnlySummaryTitle || undefined}
					>
						{buttonReadOnlySummary}
					</div>
				{/if}
				{#if multiple && onClearAll}
					{@render clearAllButton()}
				{/if}
				{#if displayCount}
					<div class="badge badge-xs badge-primary">{selectedOptions.length}</div>
				{/if}
			{:else}
				{#if multiple}
					<div class="flex flex-wrap items-center justify-start gap-2 whitespace-break-spaces">
						{#each selectedOptions as selectedOption (selectedOption.id)}
							<div
								class={twMerge(
									'text-md bg-base-400/50 dark:bg-base-300 inline-flex items-center gap-1 rounded-sm px-1',
									onClear && '',
									classes?.buttonContent
								)}
								in:fade={{ duration: 100 }}
								out:fade={{ duration: 0 }}
								animate:flip={{ duration: 100 }}
							>
								{#if buttonStartContent}
									{@render buttonStartContent()}
								{/if}

								<div class="flex flex-1 break-all">
									{selectedOption?.label ?? ''}
								</div>

								<div class="flex h-[22.5px] items-center place-self-start">
									<button
										type="button"
										class={twMerge(clearBtnClasses, classes?.clear)}
										{disabled}
										onclick={(ev) => {
											ev.preventDefault();
											ev.stopImmediatePropagation();

											const filteredValues = selectedValues.filter((d) => d !== selectedOption.id);

											selected = serializeValues(filteredValues);

											onClear?.(selectedOption, selected);
										}}
									>
										<X class="size-3" />
									</button>
								</div>
							</div>
						{/each}
						{#if onClearAll}
							{@render clearAllButton()}
						{/if}
					</div>
				{/if}

				{#if multiple}
					{#if !readonly && !searchInDropdown}
						{@render searchInput()}
					{:else}
						<div class="flex grow"></div>
					{/if}
				{:else}
					{#if buttonStartContent}
						{@render buttonStartContent()}
					{/if}
					<div
						class={twMerge(
							'min-w-0 flex-1 items-center gap-2 truncate',
							!buttonStartContent && 'pl-2'
						)}
					>
						{selectedOptions[0]?.label || placeholder || ''}
					</div>
				{/if}
			{/if}

			<ChevronDown class="size-5 shrink-0 self-start translate-y-0.5" />
		</div>

		{#if onClear && !multiple}
			<button
				type="button"
				class={twMerge(
					clearBtnClasses,
					'absolute top-1/2 right-12 -translate-y-1/2',
					classes?.clear
				)}
				onclick={() => {
					onClear(undefined, '');
				}}
			>
				<X class="size-3" />
			</button>
		{/if}
	</div>

	<div
		bind:this={popover}
		popover
		id={`${id}-popover`}
		style={`position-anchor: --${id}-anchor; width: anchor-size(width); position-area: ${position}; position-try-fallbacks: flip-block;`}
		class={twMerge(
			'default-scrollbar-thin dropdown-menu max-h-[300px] overflow-y-auto',
			position === 'top' ? 'rounded-t-sm rounded-b-none' : 'rounded-t-none rounded-b-sm'
		)}
		onbeforetoggle={(e) => (open = e.newState === 'open')}
	>
		{#if searchInDropdown}
			<div
				class="border-base-400 flex h-12 items-center border-b p-2"
				role="presentation"
				onclick={() => input?.focus()}
			>
				<SearchIcon class="mr-2 size-4" />
				{@render searchInput()}
			</div>
		{/if}
		{#if !open}
			<!-- Options are rendered when the dropdown opens. -->
		{:else if availableOptions.length === 0}
			<div class="text-muted-content px-4 py-2 font-light">{m.core_no_options_available()}</div>
		{:else}
			{#each renderedOptions as option, index (option.id)}
				{@const isSelected = selectedValues.some((d) => d === option.id)}
				{@const isHighlighted = optionHighlightIndex === index}

				<button
					class={twMerge(
						'dark:hover:bg-base-400/50 hover:bg-base-300/50 text-md flex w-full items-center px-4 py-2 text-left break-all transition-colors duration-100',
						isSelected &&
							'dark:bg-base-400/90 dark:hover:bg-base-400/50 bg-base-300/90 hover:bg-base-400/50',
						isHighlighted && 'dark:bg-base-400 bg-base-400',
						option.disabled && 'pointer-events-none cursor-not-allowed opacity-50',
						classes?.option
					)}
					type="button"
					disabled={option.disabled}
					onclick={(e) => {
						e.stopPropagation();
						handleSelect(option);

						optionHighlightIndex = -1;
					}}
				>
					<div>{option.label}</div>

					{#if multiple && isSelected}
						<Check class="ml-auto size-4" />
					{/if}
				</button>
			{/each}
			{#if hiddenOptionCount > 0}
				<div class="text-muted-content px-4 py-2 text-xs font-light">
					{m.core_select_more_options({ count: hiddenOptionCount })}
				</div>
			{/if}
		{/if}
	</div>
</div>

{#snippet clearAllButton()}
	<button
		class={twMerge(
			'bg-base-400/50 dark:bg-base-300 hover:bg-base-400 dark:hover:bg-base-400 inline-flex rounded-sm px-1 text-xs transition-colors duration-300',
			classes?.buttonContent
		)}
		onclick={(ev) => {
			ev.preventDefault();
			ev.stopImmediatePropagation();
			onClearAll?.();
		}}
		type="button"
	>
		{clearAllLabel || m.core_clear_all()}
	</button>
{/snippet}

{#snippet searchInput()}
	<input
		class={twMerge(
			'min-w-0 flex-1 bg-inherit focus:ring-0 focus:outline-none',
			!multiple && 'px-2 py-4'
		)}
		placeholder={searchInDropdown ? (searchPlaceholder ?? placeholder) : placeholder}
		bind:this={input}
		bind:value={query}
		{disabled}
		{readonly}
		oninput={onInput}
		onkeydown={(e) => {
			onKeyDown?.(e, { query: query, results: availableOptions });

			if (e.defaultPrevented) {
				return;
			}

			if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && popover?.matches(':popover-open')) {
				e.preventDefault();
				e.stopPropagation();

				if (e.key === 'ArrowDown') {
					optionHighlightIndex = Math.min(optionHighlightIndex + 1, renderedOptions.length - 1);
				} else if (e.key === 'ArrowUp') {
					optionHighlightIndex = Math.max(optionHighlightIndex - 1, -1);
				}
			}

			if (
				multiple &&
				!searchInDropdown &&
				e.key === 'Backspace' &&
				selectedValues.length > 0 &&
				(query ?? '')?.length === 0
			) {
				selected = serializeValues(selectedValues.slice(0, -1));
			}

			if (e.key === 'Enter') {
				e.preventDefault();
				e.stopPropagation();
				const option = renderedOptions[optionHighlightIndex];
				if (option) {
					handleSelect(option);
				}
			}
		}}
	/>
{/snippet}
