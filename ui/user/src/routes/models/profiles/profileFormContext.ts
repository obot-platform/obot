import type { Budget } from '$lib/services/llm-gateway/gateway';
import type { GuardrailPolicy } from '$lib/services/llm-gateway/guardrails';
import type { convertSubjectsToTableData } from '$lib/subjectResolver';
import { getContext, setContext } from 'svelte';

const KEY = Symbol('profile-form');

export type ProfileItem<T> = { key: string; value: T; dirty: boolean };

export type ProfileModelRow = {
	id: string;
	name: string;
	detail?: string;
	effective?: string;
	isAlias?: boolean;
	isConfigured?: boolean;
	isPattern?: boolean;
	matchCount?: number;
	warning?: string;
};

export type ProfileFormContext = {
	readonly: boolean;
	saving: boolean;
	loadingUsersAndGroups: boolean;
	loadingModels: boolean;
	loadingItems: boolean;
	subjectRows: ReturnType<typeof convertSubjectsToTableData>;
	modelRows: ProfileModelRow[];
	invalidModelCount: number;
	budgets: ProfileItem<Budget>[];
	policies: ProfileItem<GuardrailPolicy>[];
	budgetsWithoutModels: Set<string>;
	openUsers: () => void;
	openModels: () => void;
	openBudget: (key: string) => void;
	openPolicy: (key: string) => void;
	removeBudget: (item: ProfileItem<Budget>) => void;
	removePolicy: (item: ProfileItem<GuardrailPolicy>) => void;
	budgetSummary: (item: ProfileItem<Budget>) => string;
	policySummary: (policy: GuardrailPolicy) => string;
};

export function setProfileFormContext(context: ProfileFormContext) {
	setContext(KEY, context);
}

export function getProfileFormContext(): ProfileFormContext {
	return getContext<ProfileFormContext>(KEY);
}
