<script lang="ts">
	import { m } from '$lib/i18n';
	import FieldError from '../FieldError.svelte';
	import type { FieldView, FieldProps } from '../defineForm';
	import { Plus, Trash2 } from '@lucide/svelte';
	import type { Snippet } from 'svelte';
	import { twMerge } from 'tailwind-merge';

	type Props = FieldProps<unknown> & {
		field: FieldView;
		richHint?: Snippet;
	};

	let { field, richHint, ...control }: Props = $props();

	let values = $derived(Array.isArray(control.value) ? (control.value as string[]) : []);
	let prefix = $derived(field.errorKey ?? control.name);

	function rowInvalid(index: number) {
		return control.validation.has(`${prefix}.${index}`);
	}

	function anyInvalid() {
		return values.some((_, index) => rowInvalid(index));
	}
</script>

<div
	id={control.id}
	class={twMerge('flex flex-col gap-3', field.class)}
	data-invalid={control.invalid ? '' : undefined}
>
	<div class="flex flex-col gap-1">
		{#if control.label}
			<span class="text-sm font-light" class:text-error={anyInvalid() || control.invalid}>
				{control.label}
			</span>
		{/if}
		{#if control.hint}
			<p class="text-muted-content text-xs font-light">{control.hint}</p>
		{/if}
		{@render richHint?.()}
		<FieldError id={control.id} message={control.message} />
	</div>

	{#each values as row, index (index)}
		<div class="flex items-start gap-2">
			<div class="flex grow flex-col gap-1">
				<input
					{...control.validation.attrs(`${prefix}.${index}`, `${control.id}-${index}`, undefined, {
						required: true
					})}
					name={`${control.name}.${index}`}
					type={field.inputType ?? 'text'}
					class={twMerge('text-input-filled', field.inputClass)}
					class:error={rowInvalid(index)}
					aria-required="true"
					required
					disabled={control.disabled || control.readonly}
					placeholder={field.placeholder?.()}
					value={row}
					oninput={(event) => {
						const next = values.slice();
						next[index] = event.currentTarget.value;
						control.onChange(next);
						field.onInput?.();
					}}
				/>
				<FieldError
					id={`${control.id}-${index}`}
					message={control.validation.message(`${prefix}.${index}`)}
				/>
			</div>
			{#if !control.readonly}
				<button
					type="button"
					class="btn btn-square btn-secondary"
					disabled={control.disabled}
					aria-label={typeof field.removeLabel === 'function'
						? field.removeLabel(index)
						: m.core_delete()}
					onclick={() => {
						control.onChange(values.filter((_, item) => item !== index));
						control.validation.removeIndexed(prefix, index);
					}}
				>
					<Trash2 class="size-4" />
				</button>
			{/if}
		</div>
	{/each}

	{#if !control.readonly}
		<button
			type="button"
			class="btn btn-secondary btn-sm flex w-fit items-center gap-1"
			disabled={control.disabled}
			onclick={() => control.onChange([...values, ''])}
		>
			<Plus class="size-4" />
			{field.addLabel?.()}
		</button>
	{/if}
</div>
