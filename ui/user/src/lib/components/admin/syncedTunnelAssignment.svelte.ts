import { getHttpStatusCode, httpErrorReason } from '$lib/errors';
import {
	AdminService,
	type CatalogEntryTunnelAssignment,
	type MCPCatalogEntry,
	type MCPCatalogServer,
	type RemoteCatalogConfigAdmin
} from '$lib/services';

// isSyncedTunnelEligible reports whether an entry's tunnel is managed through the by-key API: a Git-synced, attached
// remote entry with a literal fixed URL, which is the only shape the backend accepts an assignment for.
export function isSyncedTunnelEligible(
	entry: MCPCatalogEntry | MCPCatalogServer | undefined
): entry is MCPCatalogEntry {
	if (!entry || !('isCatalogEntry' in entry) || !entry.sourceURL || entry.detached) return false;
	const manifest = entry.manifest;
	const remote = manifest.remoteConfig as RemoteCatalogConfigAdmin | undefined;
	return (
		!!manifest.entryKey &&
		manifest.runtime === 'remote' &&
		!!remote?.fixedURL &&
		// Matches the backend's envVarRefRegex: a URL with ${VAR} references cannot be tunneled.
		!/\$\{[^}]+\}/.test(remote.fixedURL) &&
		!remote.hostname &&
		!remote.urlTemplate
	);
}

// SyncedTunnelAssignment holds one synced entry's tunnel assignment as the API reports it. The manifest's tunnelName
// only changes after catalog sync, so status is always read from here.
export class SyncedTunnelAssignment {
	assignment = $state<CatalogEntryTunnelAssignment>();
	loading = $state(true);
	forbidden = $state(false);
	error = $state<string>();
	// revealCount changes each time something asks the tunnel picker to be shown.
	revealCount = $state(0);
	readonly fixedURL: string;
	readonly required: boolean;
	readonly #catalogID: string;
	readonly #sourceURL: string;
	readonly #entryKey: string;

	constructor(catalogID: string, entry: MCPCatalogEntry) {
		const remote = entry.manifest.remoteConfig as RemoteCatalogConfigAdmin | undefined;
		this.#catalogID = catalogID;
		this.#sourceURL = entry.sourceURL ?? '';
		this.#entryKey = entry.manifest.entryKey ?? '';
		this.fixedURL = remote?.fixedURL ?? '';
		this.required = !!remote?.tunnelRequired;
	}

	reveal() {
		this.revealCount++;
	}

	get urlChanged(): boolean {
		return !!this.assignment && this.assignment.currentURL !== this.assignment.expectedURL;
	}

	async load(): Promise<void> {
		this.loading = true;
		try {
			this.assignment = await AdminService.getCatalogEntryTunnelAssignment(
				this.#catalogID,
				this.#sourceURL,
				this.#entryKey
			);
			this.forbidden = false;
		} catch (err) {
			this.assignment = undefined;
			this.forbidden = getHttpStatusCode(err) === 403;
			if (!this.forbidden) this.error = httpErrorReason(err) ?? String(err);
		} finally {
			this.loading = false;
		}
	}

	async set(tunnelName: string, expectedURL = this.fixedURL): Promise<boolean> {
		return this.#mutate(() =>
			AdminService.putCatalogEntryTunnelAssignment(
				this.#catalogID,
				this.#sourceURL,
				this.#entryKey,
				{
					tunnelName,
					expectedURL
				}
			)
		);
	}

	async clear(): Promise<boolean> {
		return this.#mutate(() =>
			AdminService.deleteCatalogEntryTunnelAssignment(
				this.#catalogID,
				this.#sourceURL,
				this.#entryKey
			)
		);
	}

	async #mutate(request: () => Promise<unknown>): Promise<boolean> {
		this.error = undefined;
		try {
			await request();
		} catch (err) {
			this.error = httpErrorReason(err) ?? String(err);
			return false;
		}
		await this.load();
		return true;
	}
}
