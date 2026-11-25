import type { FormValidation } from '$lib/form.svelte';
import { m } from '$lib/i18n';
import type { Component } from 'svelte';

export type Message = () => string;

export type FieldProps<T> = {
	id: string;
	name: string;
	label?: string;
	hint?: string;
	required: boolean;
	readonly: boolean;
	disabled: boolean;
	value: unknown;
	root: T;
	invalid: boolean;
	message?: string;
	attrs: ReturnType<FormValidation<string>['attrs']>;
	onChange: (value: unknown) => void;
	validation: FormValidation<string>;
};

export type TableRow = { id: string | number; disabled?: boolean };

export type ListItemProps<Row extends object = TableRow> = {
	row: Row;
	index: number;
};

export type CellProps = {
	value: unknown;
	row: TableRow;
};

export type Column = {
	key: string;
	title: Message;
	cell?: Component<CellProps>;
	cellClass?: string;
};

export type PickerColumn = { key: string; title: Message };

export type PickerItem = { id: string | number; [key: string]: unknown };

export type PickerConfig = {
	title: Message;
	columns: PickerColumn[];
	load: (query: string, signal: AbortSignal) => Promise<PickerItem[]>;
	empty?: Message;
	confirmLabel?: Message;
};

type Callback<T, R> = { bivarianceHack(value: T): R }['bivarianceHack'];
type Flag<T> = boolean | Callback<T, boolean>;

type Base<T> = {
	label?: Message;
	hint?: Message;
	domId?: string;
	errorKey?: string;
	required?: Flag<T>;
	readonly?: Flag<T>;
	disabled?: Flag<T>;
	/** Hide the control and skip its validation. The value is not part of this form state. */
	when?: Callback<T, boolean>;
	/** Hide the control. Validation still runs. */
	visible?: Callback<T, boolean>;
	describedBy?: Callback<T, string | undefined>;
	class?: string;
	labelClass?: string;
	inputClass?: string;
	onInput?: () => void;
	component?: Component<FieldProps<T>>;
};

/** Optional live count under the string input, plus the hint and the message used when the value is too long. */
export type MaxLimit = {
	limit: number;
	hint: Message;
	tooLong: Message;
};

export type StringOptions<T> = Base<T> & {
	multiline?: boolean;
	sensitive?: boolean;
	inputType?: 'text' | 'email' | 'url' | 'password';
	inputMode?: 'text' | 'url' | 'email' | 'numeric' | 'decimal' | 'search' | 'tel';
	autocomplete?: string;
	autocapitalize?: 'none' | 'off' | 'on' | 'sentences' | 'words' | 'characters';
	autocorrect?: 'on' | 'off';
	spellcheck?: boolean;
	placeholder?: Message;
	minlength?: number;
	maxlength?: number;
	maxLimit?: MaxLimit;
	/** DOM id of the hint. Defaults to `{domId}-hint`. */
	hintId?: string;
	monospace?: boolean;
	data1pIgnore?: boolean;
	validate?: (value: string, root: T) => string | true | undefined;
};

export type NumberOptions<T> = Base<T> & {
	min?: number;
	max?: number;
	step?: number | 'any';
	placeholder?: Message;
	hintId?: string;
	validate?: (value: number | null, root: T) => string | true | undefined;
};

export type BooleanOptions<T> = Base<T> & {
	control?: 'toggle' | 'radio';
	trueLabel?: Message;
	falseLabel?: Message;
	validate?: (value: boolean, root: T) => string | true | undefined;
};

export type SelectOption = { id: string; label: string; disabled?: boolean };

export type SelectOptions<T> = Base<T> & {
	options: SelectOption[] | (() => SelectOption[]);
	placeholder?: Message;
	control?: 'select' | 'radio';
	validate?: (value: string, root: T) => string | true | undefined;
};

export type DateOptions<T> = Base<T> & {
	minDate?: Date;
	maxDate?: Date;
	placeholder?: Message;
	validate?: (value: Date | null, root: T) => string | true | undefined;
};

export type StringListOptions<T> = Base<T> & {
	addLabel: Message;
	removeLabel?: (index: number) => string;
	placeholder?: Message;
	inputType?: 'text' | 'url';
	validateItem?: (value: string, root: T, index: number) => string | true | undefined;
	validate?: (value: string[], root: T) => string | true | undefined;
};

export type RelationOptions<T> = Base<T> & {
	columns: Column[];
	resolveRows: (value: unknown[], root: T) => TableRow[];
	addLabel: Message;
	addButtonId?: string;
	emptyMessage: Message;
	removeLabel?: Message;
	itemLabel?: Message;
	selection?: 'add' | 'select';
	busy?: () => boolean;
	openPicker?: () => void;
	picker?: PickerConfig;
	mapSelection?: (selected: PickerItem[]) => unknown[];
	removeRow?: (value: unknown[], row: CellProps['row']) => unknown[];
	/** Replaces the default column rendering inside each list row. */
	item?: Component<ListItemProps>;
	/** Draw a divider between rows. Defaults to true. */
	divided?: boolean;
	itemClass?: (row: TableRow) => string | undefined;
	rowInvalid?: (row: TableRow) => boolean;
	validate?: (value: unknown[], root: T) => string | true | undefined;
};

type Validator = (value: unknown, root: unknown) => string | true | undefined;

export type FieldNode<T = unknown> = {
	kind: 'string' | 'number' | 'boolean' | 'select' | 'date' | 'stringList' | 'relation';
	key: string;
	validate?: Validator;
	validateItem?: (value: unknown, root: unknown, index: number) => string | true | undefined;
	options?: SelectOption[] | (() => SelectOption[]);
	columns?: Column[];
	resolveRows?: (value: unknown[], root: unknown) => TableRow[];
	addLabel?: Message;
	addButtonId?: string;
	emptyMessage?: Message;
	removeLabel?: Message | ((index: number) => string);
	itemLabel?: Message;
	selection?: 'add' | 'select';
	busy?: () => boolean;
	openPicker?: () => void;
	picker?: PickerConfig;
	mapSelection?: (selected: PickerItem[]) => unknown[];
	removeRow?: (value: unknown[], row: CellProps['row']) => unknown[];
	item?: Component<ListItemProps>;
	divided?: boolean;
	itemClass?: (row: TableRow) => string | undefined;
	rowInvalid?: (row: TableRow) => boolean;
	control?: 'toggle' | 'radio' | 'select';
	trueLabel?: Message;
	falseLabel?: Message;
	multiline?: boolean;
	sensitive?: boolean;
	inputType?: 'text' | 'email' | 'url' | 'password';
	inputMode?: StringOptions<unknown>['inputMode'];
	autocomplete?: string;
	autocapitalize?: StringOptions<unknown>['autocapitalize'];
	autocorrect?: 'on' | 'off';
	spellcheck?: boolean;
	placeholder?: Message;
	minlength?: number;
	maxlength?: number;
	maxLimit?: MaxLimit;
	hintId?: string;
	min?: number;
	max?: number;
	step?: number | 'any';
	minDate?: Date;
	maxDate?: Date;
	monospace?: boolean;
	data1pIgnore?: boolean;
} & Base<T>;

export type FieldView = Omit<FieldNode, 'component'>;

/** A field renderer. `field` carries presentation that the shared props do not. */
export type CustomField = Component<FieldProps<unknown> & { field: FieldView }>;

/** Lets a concrete renderer stand in for the form's data type. */
export function fieldComponent<T>(component: CustomField): Component<FieldProps<T>> {
	return component as Component<FieldProps<T>>;
}

export type GroupNode<T> = {
	kind: 'group';
	title?: Message;
	description?: Message;
	columns?: 1 | 2 | 3;
	when?: (root: T) => boolean;
	class?: string;
	id?: string;
	children: LayoutNode<T>[];
};

export type SlotNode<T> = {
	kind: 'slot';
	id: string;
	when?: (root: T) => boolean;
};

/** The form's title row: the saved name, optional content beside or below it, and delete. */
export type HeaderNode<T> = {
	kind: 'header';
	title: (root: T) => string;
	when?: (root: T) => boolean;
	onDelete?: () => void;
	deleteLabel?: Message;
	deleteDisabled?: Flag<T>;
	/** Slot id rendered beside the title. */
	beside?: string;
	/** Slot id rendered under the title row. */
	below?: string;
};

export type LayoutNode<T> = FieldNode<T> | GroupNode<T> | SlotNode<T> | HeaderNode<T>;

type KeyOf<T, V> = {
	[K in keyof T]-?: NonNullable<T[K]> extends V ? K & string : never;
}[keyof T];

export function defineForm<T>(layout: LayoutNode<T>[]): LayoutNode<T>[] {
	return layout;
}

export function group<T>(config: Omit<GroupNode<T>, 'kind'>): GroupNode<T> {
	return { kind: 'group', ...config };
}

export function slot<T>(config: Omit<SlotNode<T>, 'kind'>): SlotNode<T> {
	return { kind: 'slot', ...config };
}

export function header<T>(config: Omit<HeaderNode<T>, 'kind'>): HeaderNode<T> {
	return { kind: 'header', ...config };
}

/** A block that is not one property. It reads the draft and the shared validation. */
export function sectionField<T>(key: string, component: Component<FieldProps<T>>): FieldNode<T> {
	return { kind: 'string', key, component };
}

function flag<T>(value: Flag<T> | undefined, root: T): boolean {
	return typeof value === 'function' ? value(root) : !!value;
}

function requiredMessage<T>(config: Base<T>, root: T, item = false, selection?: 'add' | 'select') {
	if (item) {
		const type = (config as RelationOptions<T>).itemLabel?.();
		if (type) {
			return selection === 'select'
				? m.core_select_at_least_one({ type })
				: m.core_at_least_one({ type });
		}
	}
	return m.core_value_required({ field: config.label?.() ?? '' });
}

function compose<T>(
	config: Base<T> & { validate?: (value: never, root: T) => string | true | undefined },
	empty: (value: unknown) => boolean,
	item = false,
	selection?: 'add' | 'select'
): Validator {
	return (value, root) => {
		const custom = config.validate?.(value as never, root as T);
		if (custom) return custom;
		if (!flag(config.required, root as T) || !empty(value)) return;
		return requiredMessage(config, root as T, item, selection);
	};
}

function textEmpty(value: unknown) {
	return typeof value !== 'string' || !value.trim();
}

export function stringField<T, K extends KeyOf<T, string>>(
	key: K,
	config: StringOptions<T> = {}
): FieldNode<T> {
	return {
		kind: 'string',
		key,
		...config,
		validate: (value, root) => {
			const custom = config.validate?.(value as never, root as T);
			if (custom) return custom;
			if (
				typeof value === 'string' &&
				config.maxLimit &&
				Array.from(value).length > config.maxLimit.limit
			) {
				return config.maxLimit.tooLong();
			}
			if (!flag(config.required, root as T) || !textEmpty(value)) return;
			return requiredMessage(config, root as T);
		}
	};
}

export function numberField<T, K extends KeyOf<T, number>>(
	key: K,
	config: NumberOptions<T> = {}
): FieldNode<T> {
	return {
		kind: 'number',
		key,
		...config,
		validate: compose(config, (value) => value === null || value === undefined || value === '')
	};
}

export function booleanField<T, K extends KeyOf<T, boolean>>(
	key: K,
	config: BooleanOptions<T> = {}
): FieldNode<T> {
	return {
		kind: 'boolean',
		key,
		control: config.control ?? 'toggle',
		...config,
		validate: compose(config, () => false)
	};
}

export function selectField<T, K extends KeyOf<T, string>>(
	key: K,
	config: SelectOptions<T>
): FieldNode<T> {
	return {
		kind: 'select',
		key,
		control: config.control ?? 'select',
		...config,
		validate: compose(config, textEmpty)
	};
}

export function dateField<T, K extends KeyOf<T, Date>>(
	key: K,
	config: DateOptions<T> = {}
): FieldNode<T> {
	return {
		kind: 'date',
		key,
		...config,
		validate: compose(config, (value) => value == null)
	};
}

export function stringListField<T, K extends KeyOf<T, readonly (string | number)[]>>(
	key: K,
	config: StringListOptions<T>
): FieldNode<T> {
	return {
		kind: 'stringList',
		key,
		...config,
		validate: compose(config, (value) => !Array.isArray(value) || value.length === 0, true, 'add'),
		validateItem: config.validateItem as FieldNode['validateItem']
	};
}

export function relationField<T, K extends KeyOf<T, readonly object[]>>(
	key: K,
	config: RelationOptions<T>
): FieldNode<T> {
	return {
		kind: 'relation',
		key,
		...config,
		validate: compose(
			config,
			(value) => !Array.isArray(value) || value.length === 0,
			true,
			config.selection ?? 'add'
		),
		resolveRows: config.resolveRows as FieldNode['resolveRows'],
		removeRow: config.removeRow as FieldNode['removeRow']
	};
}

function applicable<T>(node: LayoutNode<T>, root: T): boolean {
	return !node.when || node.when(root);
}

export function collectFieldErrors<T>(
	layout: LayoutNode<T>[],
	root: T
): Record<string, string | true> {
	const errors: Record<string, string | true> = {};
	const visit = (nodes: LayoutNode<T>[]) => {
		for (const node of nodes) {
			if (!applicable(node, root)) continue;
			if (node.kind === 'group') {
				visit(node.children);
				continue;
			}
			if (node.kind === 'slot' || node.kind === 'header') continue;
			if (node.kind === 'stringList') {
				const values = Array.isArray(root[node.key as keyof T])
					? (root[node.key as keyof T] as unknown[])
					: [];
				values.forEach((item, index) => {
					const message = node.validateItem?.(item, root, index);
					if (message !== undefined && message !== '') {
						errors[`${node.errorKey ?? node.key}.${index}`] = message;
					}
				});
			}
			const message = node.validate?.(
				node.kind === 'stringList' || node.kind === 'relation'
					? ((root[node.key as keyof T] as unknown[]) ?? [])
					: root[node.key as keyof T],
				root
			);
			if (message !== undefined && message !== '') {
				errors[node.errorKey ?? node.key] = message;
			}
		}
	};
	visit(layout);
	return errors;
}
