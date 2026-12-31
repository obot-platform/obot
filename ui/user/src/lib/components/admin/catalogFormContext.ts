import type { FormValidation } from '$lib/form.svelte';
import type {
	LaunchServerType,
	MCPAllowedSecretBindingTarget,
	MCPCatalogEntry,
	MCPCatalogEntryFieldManifest,
	MCPCatalogServer,
	MCPResourceRequirements,
	MCPTunnel,
	OpenAPIRuntimeConfig,
	Runtime
} from '$lib/services';
import type {
	OpenAPIDestinationValidation,
	OpenAPIImportResult,
	OpenAPIMetadata
} from '$lib/services/openapi';
import type { SyncedTunnelAssignment } from './syncedTunnelAssignment.svelte';
import { getContext, setContext } from 'svelte';

const KEY = Symbol('catalog-server-form');

export type CatalogFormContext = {
	type: LaunchServerType;
	id?: string;
	entry?: MCPCatalogEntry | MCPCatalogServer;
	showEgressDomains: boolean;
	defaultDenyAllEgress: boolean;
	openAPIImported: boolean;
	importedBaseURL: string;
	destinationValidation?: OpenAPIDestinationValidation;
	overrideValidation?: OpenAPIDestinationValidation;
	mcpResourceDefaults?: MCPResourceRequirements;
	mcpTunnels?: MCPTunnel[];
	canConfigureTunnels: boolean;
	syncedTunnel?: SyncedTunnelAssignment;
	editableSecretBindingTargets?: MCPAllowedSecretBindingTarget[];
	secretBoundHeaders: MCPCatalogEntryFieldManifest[];
	onConfigureOAuth?: () => void;
	canConfigureOAuthCredentials: boolean;
	oauthCredentialsConfigured: boolean;
	isNewEntry: boolean;
	hasDuplicateConfigKeys: () => boolean;
	handleRuntimeChange: (runtime: Runtime) => void;
	setOpenAPIImporting: (editing: boolean) => void;
	completeOpenAPIImport: (
		config: OpenAPIRuntimeConfig,
		result: OpenAPIImportResult,
		metadata: OpenAPIMetadata
	) => void;
	clearBaseURLError: (validation: FormValidation<string>) => void;
};

export function setCatalogFormContext(context: CatalogFormContext) {
	setContext(KEY, context);
}

export function getCatalogFormContext(): CatalogFormContext {
	return getContext<CatalogFormContext>(KEY);
}
