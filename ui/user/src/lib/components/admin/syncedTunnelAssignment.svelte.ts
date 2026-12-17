import { getHttpStatusCode, httpErrorReason } from '$lib/errors';
import {
	AdminService,
	type CatalogEntryTunnelAssignment,
	type MCPCatalogEntry,
	type MCPCatalogServer,
	type RemoteCatalogConfigAdmin
} from '$lib/services';

// isSyncedTunnelEligible reports whether an entry's tunnel is managed through the by-key API: a Git-synced, attached
// remote entry. Git can change the URL after a tunnel is assigned, so the saved assignment stays readable and removable
// whatever the URL; settable says whether a new one can be saved.
export function isSyncedTunnelEligible(
	entry: MCPCatalogEntry | MCPCatalogServer | undefined
): entry is MCPCatalogEntry {
	if (!entry || !('isCatalogEntry' in entry) || !entry.sourceURL || entry.detached) return false;
	return !!entry.manifest.entryKey && entry.manifest.runtime === 'remote';
}

// canTunnelURL matches the backend's rule: only a literal fixed URL, without hostname, template or ${VAR}
// references (its envVarRefRegex), can be routed through a tunnel.
function canTunnelURL(remote: RemoteCatalogConfigAdmin | undefined): boolean {
	return (
		!!remote?.fixedURL &&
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
	// loadError says why the last read failed. The assignment is then unknown, not absent, so it is kept as it was.
	loadError = $state<string>();
	// revealPending asks the tunnel picker to open, scroll into view, and take focus the next time it renders. The
	// picker clears it, so a later visit to the form doesn't move focus again.
	revealPending = $state(false);
	readonly fixedURL: string;
	readonly required: boolean;
	readonly settable: boolean;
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
		this.settable = canTunnelURL(remote);
	}

	reveal() {
		this.revealPending = true;
	}

	// urlChanged means Git moved the literal fixed URL, which can be approved. A URL that can no longer be tunneled
	// is reported through the assignment's reason instead.
	get urlChanged(): boolean {
		return (
			this.settable &&
			!!this.assignment &&
			this.assignment.currentURL !== this.assignment.expectedURL
		);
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
			this.loadError = undefined;
		} catch (err) {
			this.forbidden = getHttpStatusCode(err) === 403;
			if (this.forbidden) this.assignment = undefined;
			else this.loadError = httpErrorReason(err) ?? String(err);
		} finally {
			this.loading = false;
		}
	}

	async set(tunnelName: string, expectedURL = this.fixedURL): Promise<boolean> {
		return this.#mutate(async () => {
			this.assignment = await AdminService.putCatalogEntryTunnelAssignment(
				this.#catalogID,
				this.#sourceURL,
				this.#entryKey,
				{
					tunnelName,
					expectedURL
				}
			);
		});
	}

	async clear(): Promise<boolean> {
		return this.#mutate(async () => {
			await AdminService.deleteCatalogEntryTunnelAssignment(
				this.#catalogID,
				this.#sourceURL,
				this.#entryKey
			);
			this.assignment = undefined;
		});
	}

	// #mutate saves a change, records what the server answered, then reloads the status so validity is current.
	async #mutate(request: () => Promise<void>): Promise<boolean> {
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
