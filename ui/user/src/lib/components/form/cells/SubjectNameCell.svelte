<script lang="ts">
	import SubjectName from '$lib/components/admin/SubjectName.svelte';
	import type { SubjectTableRow } from '$lib/subjectResolver';
	import type { CellProps } from '../defineForm';

	let { value, row }: CellProps = $props();

	// Subject relation fields resolve their rows with convertSubjectsToTableData.
	let subject = $derived(row as Partial<SubjectTableRow>);
</script>

<SubjectName name={String(value ?? '')} disabled={!!subject.disabled} agent={!!subject.agent} />
