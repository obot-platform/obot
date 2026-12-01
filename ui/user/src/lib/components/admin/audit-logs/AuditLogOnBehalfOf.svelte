<script lang="ts">
	import { resolve } from '$lib/url';

	interface Props {
		// The name of the user an agent acted on behalf of, or undefined when the agent acted for itself.
		userName?: string;
	}

	let { userName }: Props = $props();
</script>

<!-- The On Behalf Of cell of an audit row: the user an agent acted on behalf of, linked to the users list. A click on the
link must not open the row. -->
{#if userName}
	<a
		class="link truncate"
		href={resolve(`/identity-access?view=users&query=${encodeURIComponent(userName)}`)}
		onclick={(e) => e.stopPropagation()}>{userName}</a
	>
{:else}
	—
{/if}
