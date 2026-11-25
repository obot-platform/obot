import type { Provider } from '$lib/services/llm-gateway/gateway';
import { getContext, setContext } from 'svelte';

const KEY = Symbol('routing-form');

export type RoutingFormContext = {
	providers: Provider[];
	readonly: boolean;
};

export function setRoutingFormContext(context: RoutingFormContext) {
	setContext(KEY, context);
}

export function getRoutingFormContext(): RoutingFormContext {
	return getContext<RoutingFormContext>(KEY);
}
