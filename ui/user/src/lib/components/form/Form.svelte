<script lang="ts" generics="T extends object">
	import { PAGE_TRANSITION_DURATION } from '$lib/constants';
	import { FormValidation } from '$lib/form.svelte';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import FormHeader from './FormHeader.svelte';
	import {
		collectFieldErrors,
		type FieldNode,
		type FieldProps,
		type CustomField,
		type LayoutNode
	} from './defineForm';
	import BooleanField from './fields/BooleanField.svelte';
	import DateField from './fields/DateField.svelte';
	import NumberField from './fields/NumberField.svelte';
	import RelationListField from './fields/RelationListField.svelte';
	import SelectField from './fields/SelectField.svelte';
	import StringField from './fields/StringField.svelte';
	import StringListField from './fields/StringListField.svelte';
	import type { Snippet } from 'svelte';
	import { fly } from 'svelte/transition';
	import { twMerge } from 'tailwind-merge';

	interface Props {
		data: T;
		layout: LayoutNode<T>[];
		readonly?: boolean;
		saving?: boolean | undefined;
		class?: string;
		label?: string;
		/** When false, Save still runs `onSave` without blocking on `validation.check()`. */
		checkOnSubmit?: boolean | (() => boolean);
		submitAction?: string;
		validate?: (data: T) => Record<string, string | true>;
		onSave?: (validation: FormValidation<string>) => void | Promise<void>;
		body?: Snippet<[Snippet]>;
		/** Replaces the shared cancel/save bar when a form needs its own. */
		footer?: Snippet<[FormValidation<string>]>;
		/** Controls on the left of the shared bar. They do not submit the form. */
		actions?: Snippet<[FormValidation<string>]>;
		/** Shown above the shared bar, for example an error from a side action. */
		footerNotice?: Snippet;
		onCancel?: () => void;
		saveLabel?: string;
		saveId?: string;
		saveDisabled?: boolean;
		cancelDisabled?: boolean;
		busy?: boolean;
		describedBy?: (validation: FormValidation<string>) => string | undefined;
		/** Rich hint for one field, when a string hint is not enough. */
		fieldHint?: Snippet<[string]>;
		/** Content for a `slot` node, keyed by its id. */
		slot?: Snippet<[string]>;
		animate?: boolean;
		classes?: {
			footer?: string;
			saveBtn?: string;
		};
	}

	let {
		data,
		layout,
		readonly = false,
		saving = false,
		class: klass,
		label,
		checkOnSubmit = true,
		submitAction,
		validate,
		onSave,
		body,
		footer,
		actions,
		footerNotice,
		onCancel,
		saveLabel,
		saveId,
		saveDisabled = false,
		cancelDisabled = false,
		busy,
		describedBy,
		fieldHint,
		slot,
		animate,
		classes
	}: Props = $props();

	const noTransition = { duration: 0 };
	const pending = $derived(busy ?? !!saving);
	const validation = new FormValidation<string>(() => ({
		...validate?.(data),
		...collectFieldErrors(layout, data)
	}));

	function enabled(flag: FieldNode<T>['required']) {
		return typeof flag === 'function' ? flag(data) : !!flag;
	}

	function shown(node: LayoutNode<T>) {
		return !node.when || node.when(data);
	}

	function footerBarClass() {
		return twMerge(
			'bg-base-200 text-muted-content dark:bg-base-100 sticky bottom-0 left-0 z-50 flex w-full flex-wrap items-center justify-between gap-2 py-4',
			classes?.footer
		);
	}

	function propsFor(field: FieldNode<T>): FieldProps<T> {
		const key = field.errorKey ?? field.key;
		const id = field.domId ?? field.key;
		const required = enabled(field.required);
		const hint = field.hint?.() ?? field.maxLimit?.hint();
		const hintId = hint ? (field.hintId ?? `${id}-hint`) : undefined;
		const attrs = validation.attrs(key, id, hintId, { required });
		const extra = field.describedBy?.(data);
		if (extra) {
			attrs['aria-describedby'] = [attrs['aria-describedby'], extra].filter(Boolean).join(' ');
		}
		return {
			id,
			name: field.key,
			label: field.label?.(),
			hint,
			required,
			readonly: readonly || enabled(field.readonly),
			disabled: saving || enabled(field.disabled),
			value: data[field.key as keyof T],
			root: data,
			invalid: validation.has(key),
			message: validation.message(key),
			attrs,
			onChange: (value) => {
				(data as Record<string, unknown>)[field.key] = value;
			},
			validation
		};
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (
			submitAction &&
			event.submitter instanceof HTMLElement &&
			event.submitter.getAttribute('data-form-action') !== submitAction
		) {
			return;
		}

		validation.clearExternal();
		const check = typeof checkOnSubmit === 'function' ? checkOnSubmit() : checkOnSubmit;
		if (check && !(await validation.check())) return;
		await onSave?.(validation);
		validation.settle();
	}
</script>

<form
	{@attach validation.attach}
	class={twMerge('h-full w-full', klass)}
	novalidate
	aria-label={label}
	aria-describedby={describedBy?.(validation)}
	onsubmit={submit}
	in:fly|global={animate ? { x: 100, duration: PAGE_TRANSITION_DURATION } : noTransition}
>
	<div class="flex flex-col gap-6 @container">
		{#if body}
			{@render body(fields)}
		{:else}
			{@render fields()}
		{/if}
	</div>
	{#if footer}
		{@render footer(validation)}
	{:else if saveLabel && !readonly}
		{@render footerNotice?.()}
		<div class={footerBarClass()}>
			{@render standardFooter()}
		</div>
	{/if}
</form>

{#snippet standardFooter()}
	<div class="flex flex-wrap gap-2">
		{@render actions?.(validation)}
	</div>
	<div class="flex gap-2">
		{#if onCancel}
			<button
				type="button"
				class="btn btn-secondary text-sm"
				disabled={cancelDisabled}
				onclick={onCancel}
			>
				{m.common_cancel()}
			</button>
		{/if}
		<button
			type="submit"
			id={saveId}
			data-form-action={submitAction}
			class={twMerge('btn btn-primary text-sm min-w-19', classes?.saveBtn)}
			disabled={pending || saveDisabled}
		>
			{#if pending}
				<Loading class="size-4" />
			{/if}
			{#if !pending}
				{saveLabel}
			{/if}
		</button>
	</div>
{/snippet}

{#snippet fields()}
	{#each layout as node, index (`${index}`)}
		{#if shown(node)}
			{@render nodeView(node, false)}
		{/if}
	{/each}
{/snippet}

{#snippet nodeView(node: LayoutNode<T>, nested: boolean)}
	{#if node.kind === 'group'}
		{@const columns =
			node.columns === 2
				? 'grid grid-cols-1 gap-4 md:grid-cols-2'
				: node.columns === 3
					? 'grid grid-cols-1 gap-4 md:grid-cols-3'
					: 'flex flex-col gap-4'}
		{@const surface = twMerge(columns, nested ? '' : 'paper gap-6 p-4', node.class)}
		{#if node.title}
			<fieldset id={node.id} class={surface}>
				<legend class="text-lg font-semibold">{node.title()}</legend>
				{#if node.description}
					<p class="text-muted-content text-sm">{node.description()}</p>
				{/if}
				{#each node.children as child, index (`${index}`)}
					{#if shown(child)}
						{@render nodeView(child, true)}
					{/if}
				{/each}
			</fieldset>
		{:else}
			<div id={node.id} class={surface}>
				{#each node.children as child, index (`${index}`)}
					{#if shown(child)}
						{@render nodeView(child, true)}
					{/if}
				{/each}
			</div>
		{/if}
	{:else if node.kind === 'slot'}
		{@render slot?.(node.id)}
	{:else if node.kind === 'header'}
		<FormHeader
			title={node.title(data)}
			{readonly}
			onDelete={node.onDelete}
			deleteLabel={node.deleteLabel?.()}
			deleteDisabled={enabled(node.deleteDisabled)}
		>
			{#snippet beside()}
				{#if node.beside}
					{@render slot?.(node.beside)}
				{/if}
			{/snippet}
			{#snippet below()}
				{#if node.below}
					{@render slot?.(node.below)}
				{/if}
			{/snippet}
		</FormHeader>
	{:else if node.visible && !node.visible(data)}
		<!-- Validated, but edited somewhere else (for example the page title). -->
	{:else if node.component}
		{@const Custom = node.component as CustomField}
		<Custom {...propsFor(node)} field={node} />
	{:else if node.kind === 'string'}
		<StringField {...propsFor(node)} field={node} />
	{:else if node.kind === 'number'}
		<NumberField {...propsFor(node)} field={node} />
	{:else if node.kind === 'boolean'}
		<BooleanField {...propsFor(node)} field={node} />
	{:else if node.kind === 'select'}
		<SelectField {...propsFor(node)} field={node} />
	{:else if node.kind === 'date'}
		<DateField {...propsFor(node)} field={node} />
	{:else if node.kind === 'stringList'}
		<StringListField {...propsFor(node)} field={node}>
			{#snippet richHint()}
				{#if fieldHint}
					{@render fieldHint(node.key)}
				{/if}
			{/snippet}
		</StringListField>
	{:else if node.kind === 'relation'}
		<RelationListField {...propsFor(node)} field={node} />
	{/if}
{/snippet}
