import type { GuardrailField, GuardrailProvider } from '$lib/services/llm-gateway/guardrails';
import { getContext, setContext } from 'svelte';

const KEY = Symbol('guardrail-form');

export type GuardrailFormContext = {
	provider: GuardrailProvider;
	values: Record<string, unknown>;
	listText: Record<string, string>;
	secrets: Record<string, string>;
	configuredSecrets: string[];
	serviceOptions: Record<string, string[]>;
	loadingOptions?: string;
	optionsError: Record<string, string>;
	readonly?: boolean;
	loadOptions: (field: GuardrailField) => void;
};

export function setGuardrailFormContext(context: GuardrailFormContext) {
	setContext(KEY, context);
}

export function getGuardrailFormContext(): GuardrailFormContext {
	return getContext<GuardrailFormContext>(KEY);
}
