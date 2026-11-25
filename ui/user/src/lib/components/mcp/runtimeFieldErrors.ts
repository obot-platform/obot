export function runtimeInvalidAttrs(invalid: boolean | undefined, id: string) {
	return {
		'aria-invalid': invalid ? ('true' as const) : undefined,
		'aria-describedby': invalid ? `${id}-error` : undefined,
		'data-invalid': invalid ? ('' as const) : undefined
	};
}
