import { AdminService } from '$lib/services';
import type { RecoveryGrant } from '$lib/services/admin/types';

const store = $state({ items: [] as RecoveryGrant[] });
let request: Promise<void> | undefined;

// Fetch once; retry after a failure.
function load(): Promise<void> {
	request ??= AdminService.listRecoveryGrants({ dontLogErrors: true })
		.then((grants) => {
			store.items = grants;
		})
		.catch(() => {
			request = undefined;
		});
	return request;
}

// For tests.
function reset() {
	store.items = [];
	request = undefined;
}

export const recoveryGrants = {
	get current() {
		return store.items;
	},
	load,
	reset
};
