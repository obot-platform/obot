<script lang="ts">
	import { page } from '$app/state';
	import type { OAuthFailure } from '$lib/services/mcp/oauth-completion';
	import Complete from './Complete.svelte';

	// The callback of a vMCP component's preconfigured OAuth sends a failure here, for the page that
	// started the authorization (pkg/api/handlers/mcpgateway/oauth, oauthFailureRedirect). error is
	// only a code, which the waiting page maps to its own words.
	function failureOf(params: Pick<URLSearchParams, 'get'>): OAuthFailure | undefined {
		const code = params.get('error');
		const vmcpID = params.get('vmcp');
		const componentID = params.get('component');
		if (!code || !vmcpID || !componentID) return undefined;
		return { vmcpID, componentID, code };
	}
</script>

<Complete redirectURL="" failure={failureOf(page.url.searchParams)} />
