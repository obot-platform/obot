<script lang="ts" generics="Row extends object">
	import Skeleton from '$lib/components/Skeleton.svelte';
	import IconButton from '$lib/components/primitives/IconButton.svelte';
	import { m } from '$lib/i18n';
	import FieldError from '../FieldError.svelte';
	import RequiredMark from '../RequiredMark.svelte';
	import type { FieldView, FieldProps, PickerItem, TableRow } from '../defineForm';
	import PickerDialog from './PickerDialog.svelte';
	import { Plus, X } from '@lucide/svelte';
	import type { Snippet } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	type Props = Partial<FieldProps<unknown>> & {
		field?: FieldView;
		rows?: Row[];
		label?: string;
		description?: string;
		addLabel?: string;
		emptyMessage?: string;
		removeLabel?: string;
		loading?: boolean;
		addDisabled?: boolean;
		onAdd?: () => void;
		itemClass?: (row: Row) => string | undefined;
		rowInvalid?: (row: Row) => boolean;
		rowKey?: (row: Row) => string | number;
		onRemove?: (row: Row) => void;
		item?: Snippet<[Row]>;
		notice?: Snippet;
	};

	let {
		field,
		rows: suppliedRows,
		label,
		description,
		addLabel,
		emptyMessage,
		removeLabel,
		loading,
		addDisabled,
		onAdd,
		itemClass,
		rowInvalid,
		rowKey,
		onRemove,
		item,
		notice,
		id,
		required,
		invalid,
		message,
		hint,
		...control
	}: Props = $props();

	let values = $derived(Array.isArray(control.value) ? (control.value as unknown[]) : []);
	let rows = $derived<Row[]>(
		suppliedRows ?? ((field?.resolveRows?.(values, control.root) ?? []) as Row[])
	);
	let title = $derived(label);
	let detail = $derived(description ?? hint);
	let addText = $derived(addLabel ?? field?.addLabel?.() ?? '');
	let emptyText = $derived(emptyMessage ?? field?.emptyMessage?.() ?? '');
	let pending = $derived(loading ?? field?.busy?.() ?? false);
	let fieldId = $derived(id ?? '');
	let isInvalid = $derived(!!invalid);
	let isRequired = $derived(!!required && !control.readonly);
	let addLocked = $derived(addDisabled ?? (!!control.disabled || pending));
	let classesFor = $derived(
		itemClass ?? (field?.itemClass as ((row: Row) => string | undefined) | undefined)
	);
	let invalidFor = $derived(
		rowInvalid ?? (field?.rowInvalid as ((row: Row) => boolean) | undefined)
	);
	let Item = $derived(field?.item);
	let removeText = $derived(
		removeLabel ??
			(field?.kind === 'relation' && field.removeLabel
				? (field.removeLabel as () => string)()
				: m.core_delete())
	);
	let pickerDialog = $state<ReturnType<typeof PickerDialog>>();

	function open() {
		if (onAdd) onAdd();
		else if (field?.openPicker) field.openPicker();
		else pickerDialog?.open();
	}

	function add(selected: PickerItem[]) {
		const mapped = field?.mapSelection?.(selected) ?? selected;
		const existing = new Set(values.map((entry) => (entry as { id?: string | number }).id));
		const next = mapped.filter((entry) => !existing.has((entry as { id?: string | number }).id));
		control.onChange?.([...values, ...next]);
	}

	function read(row: Row, property: string) {
		return (row as unknown as Record<string, unknown>)[property];
	}

	function keyOf(row: Row, index: number) {
		const id = (row as { id?: string | number }).id;
		return rowKey?.(row) ?? id ?? index;
	}

	function remove(row: Row) {
		if (onRemove) {
			onRemove(row);
			return;
		}
		const listed = row as TableRow;
		if (field?.removeRow) control.onChange?.(field.removeRow(values, listed));
		else
			control.onChange?.(
				values.filter((entry) => (entry as { id?: string | number }).id !== listed.id)
			);
	}
</script>

{#snippet rowBody(row: Row, index: number)}
	{#if item}
		{@render item(row)}
	{:else if Item}
		<Item row={row as TableRow} {index} />
	{:else}
		<div class="flex min-w-0 flex-col">
			{#each field?.columns ?? [] as column, columnIndex (column.key)}
				{#if columnIndex === 0}
					<div class="truncate text-sm font-light">
						{#if column.cell}
							{@const Cell = column.cell}
							<Cell value={read(row, column.key)} row={row as TableRow} />
						{:else}
							{read(row, column.key) ?? ''}
						{/if}
					</div>
				{:else}
					<span class={twMerge('text-muted-content truncate text-xs', column.cellClass)}>
						{read(row, column.key) ?? ''}
					</span>
				{/if}
			{/each}
		</div>
	{/if}
{/snippet}

{#snippet items()}
	<ul role="list" class="flex flex-col gap-2">
		{#each rows as row, index (keyOf(row, index))}
			<li
				class={twMerge(
					'flex flex-row items-center justify-between gap-2 p-3 border rounded-md border-base-300 dark:border-base-400 shadow-xs',
					classesFor?.(row)
				)}
				class:ring-1={invalidFor?.(row)}
				class:ring-error={invalidFor?.(row)}
				data-invalid={invalidFor?.(row) ? '' : undefined}
			>
				{@render rowBody(row, index)}
				{#if !control.readonly}
					<IconButton
						class="size-8"
						variant="danger"
						disabled={control.disabled}
						tooltip={{ text: removeText }}
						onclick={() => remove(row)}
					>
						<X class="size-4" />
					</IconButton>
				{/if}
			</li>
		{/each}
	</ul>
{/snippet}

<div
	id={fieldId || undefined}
	class={twMerge('paper p-4 gap-0', field?.class ?? 'flex flex-col')}
	data-invalid={isInvalid ? '' : undefined}
>
	<div class="mb-3 flex items-start justify-between gap-4">
		<div>
			{#if title}
				<h2 class="text-base font-semibold" class:text-error={isInvalid}>
					{title}
					{#if isRequired}
						<RequiredMark invalid={isInvalid} textMessage={m.core_required_sr()} />
					{/if}
				</h2>
			{/if}
			{#if message}
				<FieldError id={fieldId} {message} />
			{:else if detail}
				<p class="text-muted-content hidden max-w-2xl text-xs @lg:block">{detail}</p>
			{/if}
		</div>
		{#if !control.readonly && addText}
			<button
				id={field?.addButtonId}
				type="button"
				class="btn btn-primary btn-sm text-xs"
				disabled={addLocked}
				onclick={open}
			>
				<Plus class="size-4" />
				{addText}
			</button>
		{/if}
	</div>
	{#if detail}
		<p class="text-muted-content mb-4 block text-xs @lg:hidden">{detail}</p>
	{/if}
	{@render notice?.()}

	<div class="divider mt-0 mb-2.5"></div>

	{#if pending}
		<Skeleton type="items" count={3} class="h-13" />
	{:else if rows.length === 0}
		<p class="text-muted-content pt-1 pb-3 text-center text-xs font-light italic">{emptyText}</p>
	{:else}
		{@render items()}
	{/if}
</div>

{#if field?.picker}
	<PickerDialog
		bind:this={pickerDialog}
		picker={field.picker}
		exclude={values
			.map((entry) => (entry as { id?: string | number }).id)
			.filter((entryId) => entryId != null)}
		onConfirm={add}
	/>
{/if}
