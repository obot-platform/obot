import type {
	MCPFilterInput,
	MCPFilterResource,
	MCPFilterWebhookSelector,
	RuntimeFormData
} from '$lib/services';
import { getContext, setContext } from 'svelte';

const KEY = Symbol('filter-form');

export type FilterDraft = {
	name: string;
	resources: MCPFilterResource[];
	url: string;
	secret: string;
	selectors: MCPFilterWebhookSelector[];
	toolName?: string;
	allowedToMutate?: boolean;
	disabled?: boolean;
};

export type FilterRuntimeFormData = Omit<RuntimeFormData, 'serverUserType'>;

export type FilterFormContext = {
	runtime?: FilterRuntimeFormData;
	isPrebuiltEntry: boolean;
	isCredentialFilter: boolean;
	credentialLoadError: string;
	credentialConfigurationLoaded: boolean;
	initialFilter?: MCPFilterInput;
	removingSecret: boolean;
	saving?: boolean;
	handleRemoveSecret: () => void;
};

export function setFilterFormContext(context: FilterFormContext) {
	setContext(KEY, context);
}

export function getFilterFormContext(): FilterFormContext {
	return getContext<FilterFormContext>(KEY);
}
