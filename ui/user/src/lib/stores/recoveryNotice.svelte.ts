import { AdminService } from '$lib/services';
import type { RecoveryNotice } from '$lib/services/admin/types';

const store = $state<{
	current?: RecoveryNotice;
	initialize: () => Promise<void>;
}>({
	current: undefined,
	initialize
});

let initialized = false;

// initialize fetches the notice once per page load, however often Layout's role effect reruns. Only
// Owners, Admins and Auditors may read it. A failed fetch shows no notice.
async function initialize() {
	if (initialized) return;
	initialized = true;
	store.current = await AdminService.getRecoveryNotice().catch(() => undefined);
}

export default store;
