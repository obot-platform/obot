<script lang="ts">
	import { page } from '$app/state';
	import Confirm from '$lib/components/Confirm.svelte';
	import CopyButton from '$lib/components/CopyButton.svelte';
	import ResponsiveDialog from '$lib/components/ResponsiveDialog.svelte';
	import Toggle from '$lib/components/Toggle.svelte';
	import LocalAuthConfigure from '$lib/components/admin/LocalAuthConfigure.svelte';
	import OwnerSetupPrompt from '$lib/components/admin/OwnerSetupPrompt.svelte';
	import ProviderCard from '$lib/components/admin/ProviderCard.svelte';
	import ProviderConfigure, {
		type ParameterChoice,
		type ParameterChoiceOption,
		type ParameterNotice
	} from '$lib/components/admin/ProviderConfigure.svelte';
	import ProviderDeconfigureConfirm from '$lib/components/admin/ProviderDeconfigureConfirm.svelte';
	import LicenseProviderDialog from '$lib/components/admin/license/LicenseProviderDialog.svelte';
	import { describeGroupReference } from '$lib/components/admin/scim/groupReferences';
	import IconButton from '$lib/components/primitives/IconButton.svelte';
	import { CommonAuthProviderIds, PAGE_TRANSITION_DURATION, SCIM_VIEW_PATH } from '$lib/constants';
	import { HttpError, parseErrorContent } from '$lib/errors.js';
	import { m } from '$lib/i18n';
	import Loading from '$lib/icons/Loading.svelte';
	import { reloadPage } from '$lib/navigation';
	import { AdminService, Group, UserService } from '$lib/services';
	import type {
		AuthProvider,
		LocalAuthUser,
		ProviderParameter,
		ResidualGroupData
	} from '$lib/services/admin/types.js';
	import { notifications, license, profile, version } from '$lib/stores';
	import { adminConfigStore } from '$lib/stores/adminConfig.svelte.js';
	import { canRegisterCommunity, hasLicense } from '$lib/stores/license.svelte';
	import { clearUrlParams, resolve } from '$lib/url';
	import ResetPasswordDialog from './ResetPasswordDialog.svelte';
	import { TriangleAlert, Info, CircleAlert, ArrowLeft, Trash2, KeyRound } from '@lucide/svelte';
	import { untrack } from 'svelte';
	import { fade } from 'svelte/transition';
	import { twMerge } from 'tailwind-merge';

	let {
		authProviders: initialAuthProviders,
		authEnabled = true
	}: { authProviders: AuthProvider[]; authEnabled?: boolean } = $props();
	let authProviders = $state(untrack(() => initialAuthProviders));
	let licenseRequiredProvider = $state<AuthProvider>();

	const SWITCH_STEPS = ['configure', 'signin', 'switch'] as const;
	type SwitchStep = (typeof SWITCH_STEPS)[number];
	const SWITCH_STEP_LABELS: Record<SwitchStep, string> = {
		configure: m.identity_access_auth_providers_step_configure(),
		signin: m.identity_access_auth_providers_step_signin(),
		switch: m.identity_access_auth_providers_step_switch()
	};

	function sortAuthProviders(authProviders: AuthProvider[]) {
		return [...authProviders].sort((a, b) => {
			if (a.id === CommonAuthProviderIds.LOCAL) return 1;
			if (b.id === CommonAuthProviderIds.LOCAL) return -1;

			const preferredOrder: string[] = [
				CommonAuthProviderIds.GOOGLE,
				CommonAuthProviderIds.GITHUB,
				CommonAuthProviderIds.OKTA,
				CommonAuthProviderIds.AUTH0
			];
			const aIndex = preferredOrder.indexOf(a.id);
			const bIndex = preferredOrder.indexOf(b.id);

			// If both providers are in preferredOrder, sort by their order
			if (aIndex !== -1 && bIndex !== -1) {
				return aIndex - bIndex;
			}

			// If only a is in preferredOrder, it comes first
			if (aIndex !== -1) return -1;
			// If only b is in preferredOrder, it comes first
			if (bIndex !== -1) return 1;

			// For all other providers, sort alphabetically by name
			return a.name.localeCompare(b.name);
		});
	}
	let sortedAuthProviders = $derived(sortAuthProviders(authProviders));
	let providerConfigure = $state<ReturnType<typeof ProviderConfigure>>();
	let configuringAuthProvider = $state<AuthProvider>();
	let configuringAuthProviderValues = $state<Record<string, string>>();
	let configurationRequest = 0;
	// Whether the configuring provider has a stored configuration, active or staged.
	let configuringAuthProviderStored = $state(false);
	let atLeastOneConfigured = $derived(authProviders.some((provider) => provider.configured));
	let showInitialAuthProvider = $derived<string | null>(page.url.searchParams.get('provider'));
	let stagedProvider = $derived(authProviders.find((provider) => provider.staged));
	let activeProvider = $derived(authProviders.find((provider) => provider.configured));
	let switchError = $state<string>();
	let switching = $state(false);

	let switchVerifiedEmail = $derived(
		authProviders.find((provider) => provider.id === configuringAuthProvider?.id)?.verifiedEmail
	);
	let configurationLocked = $derived(!!switchVerifiedEmail);
	let signedInAsVerifiedAccount = $derived(
		!!switchVerifiedEmail && profile.current.currentAuthProvider === configuringAuthProvider?.id
	);
	let steppedBackTo = $state<SwitchStep>();
	// Which step of a switch the dialog shows. Every input is server state, so a refresh, a second
	// tab, and another administrator all see the same step, with nothing carried in the URL.
	let switchStep = $derived.by<SwitchStep>(() => {
		if (!configuringAuthProvider) return 'configure';
		const staged = authProviders.find((provider) => provider.id === configuringAuthProvider!.id);
		if (!staged?.staged) return 'configure';
		const reached: SwitchStep = staged.verifiedEmail ? 'switch' : 'signin';
		if (steppedBackTo === 'configure' && configurationLocked) return reached;
		if (steppedBackTo && SWITCH_STEPS.indexOf(steppedBackTo) < SWITCH_STEPS.indexOf(reached)) {
			return steppedBackTo;
		}
		return reached;
	});
	let confirmDiscardSwitch = $state(false);
	let confirmSwitch = $state(false);
	// Switching away from a provider that SCIM manages deletes its SCIM data, so a switch says so,
	// and what setting SCIM up for the incoming provider takes.
	let switchNote = $derived.by(() => {
		const incoming = configuringAuthProvider?.name;
		const notes = [
			m.identity_access_auth_providers_switch_cannot_undo({
				name: `${configuringAuthProvider?.name}`
			})
		];
		if (activeProvider?.scimState) {
			const outgoing = activeProvider.name;
			notes.push(m.identity_access_auth_providers_scim_switch_deletes({ name: outgoing }));
		}
		if (configuringAuthProvider?.scimState) {
			notes.push(m.identity_access_auth_providers_scim_switch_incoming({ name: incoming ?? '' }));
		}
		return notes.join(' ');
	});
	// Set once a switch completes to a provider that provisions through SCIM, whose setup is
	// finished on the SCIM tab. The layout's banner covers unfinished SCIM setup too.
	let scimNotice = $state<string>();
	// The provider whose configuration was refused for group data left from an earlier
	// configuration, which its auth provider cleanup removes.
	let residualProvider = $state<AuthProvider>();
	let residualData = $state<ResidualGroupData>();
	let residualCleanupStarted = $state(false);
	let residualCleanupLoading = $state(false);
	let confirmResidualCleanup = $state(false);
	// The cleanup removes admin-authored role assignments and policy subjects along with the groups, so the
	// confirmation names the groups that something still references.
	let referencedResidualGroups = $derived(
		residualData?.groups.filter((group) => group.references?.length) ?? []
	);
	let residualCleanupSummary = $derived.by(() => {
		// A referenced group ID that no group has is listed for its references, which go, but is no group.
		const groups = residualData?.groups.filter((group) => group.name).length ?? 0;
		const memberships = residualData?.membershipCount ?? 0;
		const groupLabel =
			groups === 1
				? m.identity_access_scim_count_group_one({ count: groups })
				: m.identity_access_scim_count_group_other({ count: groups });
		const membershipLabel =
			memberships === 1
				? m.identity_access_scim_count_membership_one({ count: memberships })
				: m.identity_access_scim_count_membership_other({ count: memberships });
		return m.identity_access_auth_providers_scim_residual_summary({
			groups: groupLabel,
			memberships: membershipLabel
		});
	});
	// A switch is only offered when this provider would replace a different one. Configuring the
	// first provider on a fresh install stays the plain form.
	let isOwner = $derived(!!profile.current.isOwner?.());
	let isReadonly = $derived(!!profile.current.isAdminReadonly?.());
	let recoverySession = $derived(!!profile.current.isRecoverySession?.());
	// Support never sees stored secrets.
	let canRevealCredentials = $derived(
		!recoverySession && (!isReadonly || profile.current.groups.includes(Group.AUDITOR))
	);
	let localConfigured = $derived(activeProvider?.id === CommonAuthProviderIds.LOCAL);
	let resetLocalDialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let resetPasswordDialog = $state<ReturnType<typeof ResetPasswordDialog>>();
	let localUsers = $state<LocalAuthUser[]>();
	let showSupportRecoveryToggle = $derived(isOwner && !!version.current.supportRecovery);
	let supportRecoveryEnabled = $state<boolean>();
	let supportRecoverySaving = $state(false);
	$effect(() => {
		if (!showSupportRecoveryToggle) return;
		AdminService.getRecoverySettings()
			.then((settings) => (supportRecoveryEnabled = settings.enabled))
			.catch(() => (supportRecoveryEnabled = undefined));
	});

	async function setSupportRecovery(enabled: boolean) {
		supportRecoverySaving = true;
		supportRecoveryEnabled = enabled;
		try {
			supportRecoveryEnabled = (await AdminService.updateRecoverySettings(enabled)).enabled;
		} catch {
			supportRecoveryEnabled = !enabled;
		} finally {
			supportRecoverySaving = false;
		}
	}
	// Replacing the provider everyone signs in with is an owner operation, so an administrator is
	// not offered the switch at all rather than being stopped partway through it.
	function switchNeedsOwner(provider: AuthProvider) {
		return (
			!isReadonly &&
			!isOwner &&
			!recoverySession &&
			atLeastOneConfigured &&
			!provider.configured &&
			activeProvider?.id !== provider.id
		);
	}

	let isSwitching = $derived(
		!!configuringAuthProvider &&
			atLeastOneConfigured &&
			!configuringAuthProvider.configured &&
			activeProvider?.id !== configuringAuthProvider.id
	);

	let setupLoading = $state(false);
	let setupSignInDialog = $state<ReturnType<typeof ResponsiveDialog>>();
	let setupTempLoginUrl = $state('');
	let setupLocalUserEmail = $state<string>();
	let isLocalSetup = $derived(configuringAuthProvider?.id === CommonAuthProviderIds.LOCAL);

	let loading = $state(false);
	let configureError = $state<string>();

	let deconfigureAuthProviderDialog = $state<ReturnType<typeof ProviderDeconfigureConfirm>>();
	let confirmDeconfigureAuthProvider = $state<AuthProvider>();

	let localAuthConfigure = $state<ReturnType<typeof LocalAuthConfigure>>();
	let localAuthConfigureOpen = $state(false);

	let isBootstrapUser = $derived(profile.current.isBootstrapUser?.());

	const duration = PAGE_TRANSITION_DURATION;

	const prepareOwnerSetup = async () => {
		// Don't prompt for owner login while the local auth modal is open — the admin may still be
		// configuring it or adding the first user.
		if (localAuthConfigureOpen) return;

		const configuredAuthProvider = authProviders.find(
			(provider) => provider.configured && !provider.entitlementsMissing
		);
		if (!configuredAuthProvider) return;

		const bootstrapStatus = await UserService.getBootstrapStatus();
		if (!bootstrapStatus.setupEnabled) return;

		// Local auth has nobody to log in as until at least one user exists.
		if (configuredAuthProvider.id === CommonAuthProviderIds.LOCAL) {
			const localUsers = await AdminService.listLocalAuthUsers();
			if (localUsers.length === 0) return;

			setupLocalUserEmail = localUsers.length === 1 ? localUsers[0].email : undefined;
		} else {
			setupLocalUserEmail = undefined;
		}

		if (!setupLoading && !setupTempLoginUrl) {
			configuringAuthProvider = configuredAuthProvider;
			await handleOwnerSetup();
		}
	};

	$effect(() => {
		if (!isBootstrapUser) return;

		prepareOwnerSetup();
	});

	$effect(() => {
		if (!isBootstrapUser) return;

		if (!atLeastOneConfigured) return;

		const handleVisibilityChange = async () => {
			if (document.visibilityState === 'visible') {
				prepareOwnerSetup();
			}
		};

		document.addEventListener('visibilitychange', handleVisibilityChange);

		return () => {
			document.removeEventListener('visibilitychange', handleVisibilityChange);
		};
	});

	let autoOpenedInitialAuthProvider = $state(false);
	$effect(() => {
		if (autoOpenedInitialAuthProvider || !showInitialAuthProvider) return;

		const authProvider = sortedAuthProviders.find(
			(provider) => provider.id === showInitialAuthProvider
		);
		if (!authProvider) return;

		autoOpenedInitialAuthProvider = true;
		handleClickConfigure(authProvider);
	});

	// Reopens the switch dialog for a staged provider without waiting for a click, so an owner who
	// left mid-switch or is returning from the verification sign-in lands back in it. Owners only,
	// since the switch routes are owner-only. Guarded so closing it sticks for the rest of the page's
	// life.
	let autoOpenedStagedSwitch = $state(false);
	$effect(() => {
		if (
			autoOpenedStagedSwitch ||
			!(isOwner || recoverySession) ||
			isBootstrapUser ||
			localAuthConfigureOpen
		)
			return;
		if (!stagedProvider) return;

		autoOpenedStagedSwitch = true;
		handleClickConfigure(stagedProvider);
	});

	function getDocumentationUrl(authProviderId?: string) {
		if (!authProviderId) return undefined;
		const idRef = {
			[CommonAuthProviderIds.GOOGLE]: 'google',
			[CommonAuthProviderIds.GITHUB]: 'github',
			[CommonAuthProviderIds.OKTA]: 'okta',
			[CommonAuthProviderIds.ENTRA]: 'entra',
			[CommonAuthProviderIds.AUTH0]: 'auth0',
			[CommonAuthProviderIds.JUMPCLOUD]: 'jumpcloud',
			[CommonAuthProviderIds.ONELOGIN]: 'onelogin',
			[CommonAuthProviderIds.KEYCLOAK]: 'keycloak',
			[CommonAuthProviderIds.PINGFEDERATE]: 'pingfederate'
		};
		return idRef[authProviderId as keyof typeof idRef]
			? `https://docs.obot.ai/configuration/auth-providers/#${idRef[authProviderId as keyof typeof idRef]}`
			: undefined;
	}

	async function handleOwnerSetup() {
		if (!configuringAuthProvider || setupLoading) return;

		setupLoading = true;

		try {
			await AdminService.cancelTempLogin();
		} catch (err) {
			if (err instanceof HttpError && err.statusCode === 404) {
				// ignore, no current temp login to cancel
			} else {
				notifications.add(err);
			}
		}

		try {
			setupTempLoginUrl = (
				await AdminService.initiateTempLogin(
					configuringAuthProvider.id,
					configuringAuthProvider.namespace
				)
			).redirectUrl;
			setupSignInDialog?.open();
		} catch (err) {
			notifications.add(err);
		} finally {
			setupLoading = false;
		}
	}

	// Warns when the issuer parameter of a provider with a SCIM connection changes, such as Okta's Org
	// URL or Microsoft Entra's tenant ID.
	function scimParameterNotice(
		parameter: ProviderParameter,
		form: Record<string, string>
	): ParameterNotice | undefined {
		const provider = configuringAuthProvider;
		const scim = provider?.scim;
		if (!provider || !scim) return undefined;

		if (parameter.name === scim.issuerParameter && provider.scimState && scim.connectionIssuer) {
			const value = (form[parameter.name] ?? '').trim().replace(/\/+$/, '');
			if (value && value !== scim.connectionIssuer) {
				// Microsoft Entra's issuer parameter is its tenant ID, which names the tenant rather than
				// an address that can move.
				const warning =
					provider.id === CommonAuthProviderIds.ENTRA
						? m.identity_access_auth_providers_scim_issuer_warning_entra
						: m.identity_access_auth_providers_scim_issuer_warning;
				return {
					kind: 'warning',
					text: warning({
						name: provider.name,
						issuer: scim.connectionIssuer
					})
				};
			}
		}

		return undefined;
	}

	// While a provider that supports SCIM is set up, its directory parameters choose how it gets its
	// users and groups: omitting them provisions through SCIM, and providing them fetches groups at
	// sign-in. A provider without directory parameters, such as Microsoft Entra, has a choice
	// parameter instead, which the SCIM option sets. A stored configuration never holds that
	// parameter, so one that is stored without a SCIM connection chose directory synchronization. A
	// provider with a SCIM connection, or a configured one, keeps the way it has, which only Enable
	// and Enforce change, so its choice is shown as made, with a link to the SCIM tab where those
	// happen. A provider staged in a switch gets no link: following it abandons the switch, and SCIM
	// setup continues only after it.
	const scimParameterChoice = $derived.by((): ParameterChoice | undefined => {
		const provider = configuringAuthProvider;
		const scim = provider?.scim;
		if (!provider || !scim) return undefined;

		const name = provider.name;
		const made = provider.scimState ? 'without' : provider.configured ? 'with' : undefined;
		const linked = made && !isSwitching && !recoverySession;
		return {
			title: m.identity_access_auth_providers_scim_choice_title(),
			// With a SCIM connection, directory parameters that are still stored are served as optional
			// ones that can be removed, and they are kept unless they are, so the choice leaves them to
			// the optional configuration.
			parameters: provider.scimState ? [] : scim.directoryParameters,
			choiceParameter: scim.choiceParameter,
			selected: scim.choiceParameter
				? configuringAuthProviderStored
					? 'with'
					: 'without'
				: undefined,
			made,
			link: linked ? { path: SCIM_VIEW_PATH, label: m.identity_access_scim_go_to() } : undefined,
			without: {
				label: m.identity_access_auth_providers_scim_choice_scim_label(),
				description: linked
					? m.identity_access_auth_providers_scim_choice_scim_configured_description({ name })
					: m.identity_access_auth_providers_scim_choice_scim_description({ name })
			},
			with: directoryChoiceOption(provider, !!linked)
		};
	});

	// The directory synchronization option of the SCIM choice. Microsoft Entra reads groups from
	// Microsoft Graph with the credentials it signs users in with, so its option names the Graph
	// permissions that directory synchronization needs, rather than credentials of its own.
	function directoryChoiceOption(provider: AuthProvider, linked: boolean): ParameterChoiceOption {
		const name = provider.name;
		if (provider.id === CommonAuthProviderIds.ENTRA) {
			return {
				label: m.identity_access_auth_providers_scim_choice_graph_label(),
				description: linked
					? m.identity_access_auth_providers_scim_choice_graph_configured_description({ name })
					: m.identity_access_auth_providers_scim_choice_graph_description()
			};
		}
		return {
			label: m.identity_access_auth_providers_scim_choice_api_label({ name }),
			description: linked
				? m.identity_access_auth_providers_scim_choice_api_configured_description({ name })
				: m.identity_access_auth_providers_scim_choice_api_description({ name })
		};
	}

	async function handleRemoveResidualGroupData() {
		if (!residualProvider) return;
		residualCleanupLoading = true;
		try {
			await AdminService.deconfigureAuthProvider(residualProvider.id);
			residualCleanupStarted = true;
			configureError = undefined;
		} catch (err) {
			configureError = parseErrorContent(err).message;
		} finally {
			residualCleanupLoading = false;
			confirmResidualCleanup = false;
		}
	}

	function clearResidualGroupData() {
		residualProvider = undefined;
		residualData = undefined;
		residualCleanupStarted = false;
		confirmResidualCleanup = false;
	}

	async function handleAuthProviderConfigure(form: Record<string, string>) {
		if (configuringAuthProvider) {
			loading = true;
			configureError = undefined;
			clearResidualGroupData();
			try {
				// The dialog shows a refusal itself, so it is not also raised behind the dialog.
				const staging = isSwitching;
				if (staging) {
					await AdminService.stageAuthProvider(configuringAuthProvider.id, form, {
						dontLogErrors: true
					});
				} else {
					await AdminService.configureAuthProvider(configuringAuthProvider.id, form, {
						dontLogErrors: true
					});
				}
				authProviders = await AdminService.listAuthProviders();
				adminConfigStore.updateAuthProviders(authProviders);

				if (staging) {
					// Staging alone changes nothing about who serves logins, so the dialog stays open
					// and moves to the sign-in step rather than looking finished.
					switchError = undefined;
					steppedBackTo = undefined;
					return;
				}
				providerConfigure?.close();

				if (isBootstrapUser) {
					await handleOwnerSetup();
				}
			} catch (err: unknown) {
				configureError = parseErrorContent(err).message;
				// Group data left from an earlier configuration blocks setting a provider up for SCIM
				// until its auth provider cleanup, which deconfiguring runs, removes it.
				if (
					!recoverySession &&
					err instanceof HttpError &&
					err.statusCode === 409 &&
					configuringAuthProvider.scim &&
					!configuringAuthProvider.scimState
				) {
					const provider = configuringAuthProvider;
					try {
						const residual = await AdminService.getResidualGroupData(provider.id);
						if (residual.groups.length > 0 || residual.membershipCount > 0) {
							residualProvider = provider;
							residualData = residual;
						}
					} catch {
						// The refusal itself still explains what remains.
					}
				}
			} finally {
				loading = false;
			}
		}
	}

	// Saves the local auth provider's email-domain config. Returns an error message to show inside
	// the local auth modal, or undefined on success. Users are managed on the Users page, so unlike
	// the OAuth providers this doesn't hand off to owner setup here — that happens when the modal
	// closes with at least one local user.
	async function handleLocalAuthConfigure(
		form: Record<string, string>
	): Promise<string | undefined> {
		try {
			// Local follows the same rule as every other provider: with something else already
			// serving logins, saving settings stages a replacement rather than taking over.
			if (atLeastOneConfigured && activeProvider?.id !== CommonAuthProviderIds.LOCAL) {
				await AdminService.stageAuthProvider(CommonAuthProviderIds.LOCAL, form, {
					dontLogErrors: true
				});
			} else {
				await AdminService.configureAuthProvider(CommonAuthProviderIds.LOCAL, form, {
					dontLogErrors: true
				});
			}
			authProviders = await AdminService.listAuthProviders();
			adminConfigStore.updateAuthProviders(authProviders);
			return undefined;
		} catch (err) {
			return parseErrorContent(err).message;
		}
	}

	async function refreshAuthProviders() {
		authProviders = await AdminService.listAuthProviders();
		adminConfigStore.updateAuthProviders(authProviders);
	}

	async function handleVerifyStagedProvider() {
		if (!stagedProvider) return;
		switching = true;
		switchError = undefined;
		try {
			window.location.href = await AdminService.verifyAuthProvider(stagedProvider.id);
		} catch (err) {
			switchError = parseErrorContent(err).message;
			switching = false;
		}
	}

	async function handleActivateStagedProvider() {
		if (!stagedProvider) return;
		switching = true;
		switchError = undefined;
		try {
			const incoming = stagedProvider;
			await AdminService.activateAuthProvider(stagedProvider.id);
			confirmSwitch = false;
			providerConfigure?.close();
			await refreshAuthProviders();
			if (incoming.scimState && !recoverySession) {
				scimNotice = m.identity_access_auth_providers_scim_notice({ name: incoming.name });
			}
		} catch (err) {
			confirmSwitch = false;
			switchError = parseErrorContent(err).message;
			providerConfigure?.open();
		} finally {
			switching = false;
		}
	}

	async function handleUnstageProvider() {
		if (!stagedProvider) return;
		switching = true;
		switchError = undefined;
		try {
			await AdminService.unstageAuthProvider(stagedProvider.id);
			confirmDiscardSwitch = false;
			if (signedInAsVerifiedAccount) {
				reloadPage();
				return;
			}
			providerConfigure?.close();
			await refreshAuthProviders();
		} catch (err) {
			confirmDiscardSwitch = false;
			switchError = parseErrorContent(err).message;
		} finally {
			switching = false;
		}
	}

	async function handleDeconfigureAuthProvider() {
		if (!confirmDeconfigureAuthProvider) {
			console.error('No auth provider to deconfigure');
			return;
		}
		loading = true;
		try {
			await AdminService.deconfigureAuthProvider(confirmDeconfigureAuthProvider.id);
			if (isBootstrapUser) {
				reloadPage();
			} else {
				authProviders = await AdminService.listAuthProviders();
				adminConfigStore.updateAuthProviders(authProviders);
				if (authProviders.every((provider) => !provider.configured)) {
					// no auth provider set after deconfiguring, prompt relogin
					profile.current.expired = true;
				}
			}
		} catch (err) {
			notifications.add(err);
		} finally {
			deconfigureAuthProviderDialog?.close();
			confirmDeconfigureAuthProvider = undefined;
			loading = false;
		}
	}

	function configureBlockedReason(provider: AuthProvider) {
		if (switchNeedsOwner(provider)) {
			return m.identity_access_auth_providers_only_owner_can_replace();
		}
		// Recovery can't create Local accounts to switch to.
		if (recoverySession && provider.id === CommonAuthProviderIds.LOCAL && !localConfigured) {
			return m.identity_access_auth_providers_recovery_no_local_switch();
		}
		return undefined;
	}

	async function openResetLocal() {
		localUsers = undefined;
		resetLocalDialog?.open();
		try {
			localUsers = await AdminService.listLocalAuthUsers();
		} catch (err) {
			resetLocalDialog?.close();
			notifications.add(err);
		}
	}

	async function handleCommunitySubmit() {
		if (!licenseRequiredProvider) return;

		const newVersion = await UserService.getVersion();
		version.initialize(newVersion);

		authProviders = await AdminService.listAuthProviders();
		adminConfigStore.updateAuthProviders(authProviders);

		const updatedMatch = authProviders.find(
			(provider) => provider.id === licenseRequiredProvider?.id
		);

		if (updatedMatch) {
			handleClickConfigure(updatedMatch);
		} else {
			notifications.add(m.identity_access_auth_providers_fetch_config_failed());
		}

		licenseRequiredProvider = undefined;
	}

	async function handleClickConfigure(authProvider: AuthProvider) {
		if (authProvider.entitlementsMissing) {
			licenseRequiredProvider = authProvider;
			return;
		}

		steppedBackTo = undefined;
		confirmDiscardSwitch = false;
		confirmSwitch = false;
		switchError = undefined;
		// A refusal for leftover group data, and a cleanup started for it, describe an earlier attempt.
		configureError = undefined;
		clearResidualGroupData();
		configuringAuthProvider = authProvider;
		configuringAuthProviderStored = false;
		const request = ++configurationRequest;
		try {
			const values = canRevealCredentials
				? await AdminService.revealAuthProvider(authProvider.id)
				: await AdminService.getAuthProviderConfiguration(authProvider.id);
			// A later selection can finish loading before this request returns.
			if (request !== configurationRequest) return;
			configuringAuthProviderValues = values;
			configuringAuthProviderStored = true;
		} catch (err) {
			if (request !== configurationRequest) return;
			// A 404 means no configuration is stored. Other failures leave the saved values unknown
			// and prevent the form from showing stale values or an incorrect SCIM setup choice.
			if (!(err instanceof HttpError) || err.statusCode !== 404) {
				notifications.add(err);
				configuringAuthProvider = undefined;
				return;
			}
			// No configuration is stored, so the allowed email domains start at their default.
			configuringAuthProviderValues = {
				OBOT_AUTH_PROVIDER_EMAIL_DOMAINS: '*'
			};
		}

		// A staged Local provider is past the settings this dialog edits, so resuming goes to the
		// sign-in that proves it rather than back to the domain configuration.
		if (authProvider.id === CommonAuthProviderIds.LOCAL && !authProvider.staged) {
			setupTempLoginUrl = '';
			localAuthConfigureOpen = true;
			localAuthConfigure?.open();
		} else {
			providerConfigure?.open();
		}
	}

	// Local's first step lives in its own dialog, so going back from the sign-in step has to hand
	// control there instead of rendering a parameter form Local does not have.
	function goToSwitchStep(step: SwitchStep) {
		if (step === 'configure' && configurationLocked) return;

		switchError = undefined;
		if (step === 'configure' && configuringAuthProvider?.id === CommonAuthProviderIds.LOCAL) {
			providerConfigure?.close();
			localAuthConfigureOpen = true;
			localAuthConfigure?.open();
			return;
		}
		steppedBackTo = step;
	}

	async function handleLocalAuthClose(userCount: number) {
		localAuthConfigureOpen = false;
		autoOpenedInitialAuthProvider = false;
		clearUrlParams(['provider']);
		showInitialAuthProvider = null;
		if (isBootstrapUser && userCount > 0) {
			await prepareOwnerSetup();
		}

		// Local's domain dialog is the first step of a switch. Without this handoff the settings
		// stage and the flow stops there. Users for the sign-in are created on the Users page.
		await refreshAuthProviders();
		const local = authProviders.find(
			(provider) => provider.id === CommonAuthProviderIds.LOCAL && provider.staged
		);
		if (local && userCount > 0) {
			configuringAuthProvider = local;
			steppedBackTo = undefined;
			switchError = undefined;
			providerConfigure?.open();
		}
	}
</script>

<div class="mb-4 w-full" in:fade={{ duration }}>
	{#if authEnabled}
		<div class="flex flex-col gap-8">
			{#if showSupportRecoveryToggle && supportRecoveryEnabled !== undefined}
				<div class="bg-base-100 dark:bg-base-200 flex flex-col gap-1 rounded-lg p-4 shadow-sm">
					<Toggle
						label={m.identity_access_auth_providers_support_recovery_toggle()}
						labelInline
						checked={supportRecoveryEnabled}
						disabled={supportRecoverySaving}
						onChange={setSupportRecovery}
						classes={{ label: 'text-base-content text-sm' }}
					/>
					<p class="text-muted-content text-xs font-light">
						{m.identity_access_auth_providers_support_recovery_toggle_description()}
					</p>
				</div>
			{/if}
			{#if recoverySession && localConfigured}
				<div class="notification-info flex flex-wrap items-center gap-3" role="status">
					<KeyRound class="size-5 shrink-0" />
					<p class="grow text-sm font-light">
						{m.identity_access_auth_providers_recovery_reset_local_description()}
					</p>
					<button class="btn btn-sm btn-primary" onclick={openResetLocal}>
						{m.identity_access_auth_providers_recovery_reset_local()}
					</button>
				</div>
			{/if}
			{#if scimNotice}
				<div class="notification-info mb-4 flex items-start gap-2" role="status">
					<Info class="mt-0.5 size-5 shrink-0" />
					<p class="text-sm font-light">
						{scimNotice}
						<a class="text-link" href={resolve(SCIM_VIEW_PATH)}>{m.identity_access_scim_go_to()}</a>
					</p>
				</div>
			{/if}
			{#if !atLeastOneConfigured}
				<div class="notification-alert mb-4 flex flex-col gap-2">
					<div class="flex items-center gap-2">
						<TriangleAlert class="size-6 shrink-0 self-start text-warning" />
						<p class="my-0.5 flex flex-col text-sm font-semibold">
							{m.identity_access_auth_providers_none_configured()}
						</p>
					</div>
					<span class="text-sm font-light break-all">
						{m.identity_access_auth_providers_none_configured_description()}
					</span>
				</div>
			{/if}
		</div>
		<div class="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
			{#each sortedAuthProviders as authProvider (authProvider.id)}
				{@const blockedReason = configureBlockedReason(authProvider)}
				<ProviderCard
					disableConfigure={!!blockedReason ||
						(atLeastOneConfigured &&
							!authProvider.configured &&
							!!stagedProvider &&
							!authProvider.staged)}
					disableConfigureReason={blockedReason}
					provider={authProvider}
					staged={authProvider.staged}
					onConfigure={() => handleClickConfigure(authProvider)}
					onDeconfigure={activeProvider?.id === authProvider.id || recoverySession
						? undefined
						: () => {
								confirmDeconfigureAuthProvider = authProvider;
								deconfigureAuthProviderDialog?.open();
							}}
					readonly={isReadonly}
					hasLicense={hasLicense(license.current)}
				/>
			{/each}
		</div>
	{:else}
		<p class="text-muted-content text-sm font-light">
			{m.identity_access_auth_providers_auth_not_enabled()}
		</p>
	{/if}
</div>

{#snippet switchSteps()}
	{@const done = SWITCH_STEPS.indexOf(switchStep)}
	<ol class="flex items-center gap-2 px-4 pb-4 mt-4 md:mt-0">
		{#each SWITCH_STEPS as step, index (step)}
			{@const label = SWITCH_STEP_LABELS[step]}
			{#if index > 0}
				<li class="bg-base-400 h-px min-w-3 grow" aria-hidden="true"></li>
			{/if}
			<li class="flex flex-none items-center gap-1.5">
				<span
					class={twMerge(
						'flex size-5 items-center justify-center rounded-full border text-[11px]',
						index < done && 'border-success bg-success text-white',
						index === done && 'border-primary bg-primary text-white',
						index > done && 'border-base-400 text-muted-content'
					)}
					aria-current={index === done ? 'step' : undefined}
				>
					{#if index < done}✓{:else}{index + 1}{/if}
				</span>
				<span
					class={twMerge(
						'text-sm',
						index === done ? 'font-medium' : 'text-muted-content font-light'
					)}
				>
					{label}
				</span>
			</li>
		{/each}
	</ol>
{/snippet}

{#snippet switchBody()}
	{#if switchError}
		<div class="notification-error flex items-start gap-2" role="alert">
			<CircleAlert class="mt-0.5 size-5 shrink-0 text-error" />
			<p class="text-sm font-light">{switchError}</p>
		</div>
	{/if}
	{#if switchStep === 'signin'}
		<p class="text-sm font-light">
			{m.identity_access_auth_providers_signin_prefix()}<b>{configuringAuthProvider?.name}</b
			>{m.identity_access_auth_providers_signin_mid()}<b
				>{m.identity_access_auth_providers_signin_bold()}</b
			>{m.identity_access_auth_providers_signin_suffix()}
		</p>
		<div class="notification-info p-3 text-sm font-light">
			{m.identity_access_auth_providers_keeps_serving({
				provider:
					activeProvider?.name ?? m.identity_access_auth_providers_current_provider_capitalized()
			})}
		</div>
	{:else}
		<div class="bg-base-200 flex items-center gap-3 rounded-lg p-3">
			<div class="flex min-w-0 flex-col">
				<span class="truncate text-sm font-medium">{switchVerifiedEmail}</span>
				<span class="text-muted-content text-xs font-light">
					{m.identity_access_auth_providers_will_own()}
				</span>
			</div>
			<span class="text-success ml-auto flex-none text-xs"
				>{m.identity_access_auth_providers_verified()}</span
			>
		</div>
		<p class="text-muted-content text-xs font-light">
			{m.identity_access_auth_providers_not_right_account()}
			<button class="text-link underline" disabled={switching} onclick={handleVerifyStagedProvider}>
				{m.identity_access_auth_providers_sign_in_again()}
			</button>
		</p>
		<div class="notification-alert flex items-start gap-2 text-sm font-light">
			<TriangleAlert class="mt-0.5 size-5 shrink-0 text-warning" />
			<span>
				{m.identity_access_auth_providers_switch_warning({
					name: `${configuringAuthProvider?.name}`,
					current: activeProvider?.name ?? m.identity_access_auth_providers_current_provider()
				})}
			</span>
		</div>
	{/if}
{/snippet}

{#snippet switchFooter(submit: () => void)}
	{#if switchStep !== 'configure'}
		<IconButton
			variant="danger"
			disabled={switching}
			tooltip={{
				text: m.identity_access_auth_providers_discard_staged_switch(),
				disablePortal: true
			}}
			onclick={() => (confirmDiscardSwitch = true)}
		>
			<Trash2 class="size-5" />
		</IconButton>
	{/if}
	<div class="grow"></div>
	{#if switchStep === 'configure'}
		<button class="btn btn-ghost" disabled={loading} onclick={() => providerConfigure?.close()}>
			{m.common_cancel()}
		</button>
		<button class="btn btn-primary" disabled={loading} onclick={submit}>{m.core_continue()}</button>
	{:else if switchStep === 'signin'}
		{#if !configurationLocked}
			<button class="btn" disabled={switching} onclick={() => goToSwitchStep('configure')}>
				<ArrowLeft class="size-4" />
				{m.identity_access_auth_providers_configuration()}
			</button>
		{/if}
		<button class="btn btn-primary" disabled={switching} onclick={handleVerifyStagedProvider}>
			{m.identity_access_auth_providers_sign_in_with({ name: `${configuringAuthProvider?.name}` })}
		</button>
	{:else}
		<button class="btn" disabled={switching} onclick={() => goToSwitchStep('signin')}>
			<ArrowLeft class="size-4" />
			{m.identity_access_auth_providers_step_signin()}
		</button>
		<button
			class="btn btn-primary"
			disabled={switching}
			onclick={() => {
				providerConfigure?.close();
				confirmSwitch = true;
			}}
		>
			{m.identity_access_auth_providers_switch_to({ name: `${configuringAuthProvider?.name}` })}
		</button>
	{/if}
{/snippet}

<ProviderConfigure
	bind:this={providerConfigure}
	provider={configuringAuthProvider}
	values={configuringAuthProviderValues}
	onConfigure={handleAuthProviderConfigure}
	{loading}
	error={configureError}
	readonly={profile.current.isAdminReadonly?.()}
	parameterNotice={scimParameterNotice}
	parameterChoice={scimParameterChoice}
	title={isSwitching
		? m.identity_access_auth_providers_switch_to({ name: `${configuringAuthProvider?.name}` })
		: undefined}
	steps={isSwitching ? switchSteps : undefined}
	body={isSwitching && switchStep !== 'configure' ? switchBody : undefined}
	footer={isSwitching ? switchFooter : undefined}
>
	{#snippet note()}
		{@const documentationUrl = getDocumentationUrl(configuringAuthProvider?.id)}
		{#if recoverySession}
			<div class="notification-alert p-3 text-sm font-light" role="note">
				{m.identity_access_auth_providers_recovery_secrets_note()}
			</div>
		{/if}
		{#if residualProvider && residualProvider.id === configuringAuthProvider?.id}
			<div class="notification-alert flex flex-col gap-2 p-3 text-sm font-light" role="alert">
				{#if residualCleanupStarted}
					<p>
						{m.identity_access_auth_providers_scim_cleanup_started({
							name: residualProvider.name
						})}
					</p>
				{:else}
					<p>
						{m.identity_access_auth_providers_scim_still_has_groups({
							name: residualProvider.name
						})}
					</p>
					{#if residualProvider.staged}
						<p>
							{m.identity_access_auth_providers_scim_residual_staged({
								name: residualProvider.name
							})}
						</p>
					{:else}
						<div>
							<button
								class="btn btn-secondary btn-sm"
								type="button"
								disabled={residualCleanupLoading || isReadonly}
								onclick={() => (confirmResidualCleanup = true)}
							>
								{m.identity_access_auth_providers_scim_residual_title()}
							</button>
						</div>
					{/if}
				{/if}
			</div>
		{/if}
		{@const callbackUrl = window.location.protocol + '//' + window.location.host + '/'}
		<div class="notification-info p-3 text-sm font-light">
			<div class="flex items-center gap-3">
				<Info class="size-6" />
				<p class="flex flex-wrap items-center gap-2">
					{m.identity_access_auth_providers_callback_note()}
					<CopyButton
						showTextLeft
						buttonText={callbackUrl}
						text={callbackUrl}
						classes={{
							button: 'group'
						}}
						class="group-hover:text-white"
					/>
				</p>
			</div>
		</div>
		{#if documentationUrl}
			<div class="notification-info p-3 text-xs font-light">
				{m.identity_access_auth_providers_docs_prefix()}<a
					class="text-link"
					href={documentationUrl}
					rel="external noopener noreferrer"
					target="_blank">{m.identity_access_auth_providers_docs_link()}</a
				>{m.identity_access_auth_providers_docs_suffix()}
			</div>
		{/if}
	{/snippet}
</ProviderConfigure>

<LocalAuthConfigure
	required={!!showInitialAuthProvider}
	switchingProvider={!!activeProvider && activeProvider.id !== CommonAuthProviderIds.LOCAL}
	animate={showInitialAuthProvider ? 'slide' : undefined}
	bind:this={localAuthConfigure}
	provider={configuringAuthProvider}
	values={configuringAuthProviderValues}
	readonly={profile.current.isAdminReadonly?.()}
	manageUsers={!recoverySession}
	onConfigure={handleLocalAuthConfigure}
	onClose={handleLocalAuthClose}
/>

<ResponsiveDialog
	bind:this={resetLocalDialog}
	class="w-full p-4 md:max-w-xl"
	title={m.identity_access_auth_providers_recovery_reset_local()}
>
	<div class="m-4 flex flex-col gap-2 text-sm font-light md:m-0">
		<p class="text-muted-content">
			{m.identity_access_auth_providers_recovery_reset_local_description()}
		</p>
		{#if !localUsers}
			<div class="flex justify-center py-4"><Loading class="size-5" /></div>
		{:else if localUsers.length === 0}
			<p class="text-muted-content py-2 text-center text-xs">
				{m.identity_access_auth_providers_recovery_no_local_users()}
			</p>
		{:else}
			<ul class="flex flex-col gap-1">
				{#each localUsers as user (user.id)}
					<li
						class="border-base-300 dark:border-base-400 flex items-center justify-between gap-2 rounded-md border p-3"
					>
						<span class="truncate">{user.email}</span>
						<button
							class="btn btn-sm"
							onclick={() => {
								resetLocalDialog?.close();
								resetPasswordDialog?.open(user);
							}}
						>
							{m.identity_access_auth_providers_local_auth_reset_password()}
						</button>
					</li>
				{/each}
			</ul>
		{/if}
	</div>
</ResponsiveDialog>

<ResetPasswordDialog bind:this={resetPasswordDialog} forcePasswordChange />

<Confirm
	show={confirmSwitch}
	title={m.identity_access_auth_providers_complete_switch()}
	msg={m.identity_access_auth_providers_switch_to_question({
		name: `${configuringAuthProvider?.name}`
	})}
	submitText={m.identity_access_auth_providers_switch_to({
		name: `${configuringAuthProvider?.name}`
	})}
	note={switchNote}
	cancelText={m.common_cancel()}
	loading={switching}
	onsuccess={handleActivateStagedProvider}
	oncancel={() => {
		confirmSwitch = false;
		providerConfigure?.open();
	}}
/>

<Confirm
	show={confirmDiscardSwitch}
	title={m.identity_access_auth_providers_discard_switch()}
	msg={m.identity_access_auth_providers_discard_switch_question({
		name: `${configuringAuthProvider?.name}`
	})}
	note={signedInAsVerifiedAccount
		? m.identity_access_auth_providers_discard_note_signed_in({
				name: `${configuringAuthProvider?.name}`,
				email: `${switchVerifiedEmail}`,
				current: activeProvider?.name ?? m.identity_access_auth_providers_current_provider()
			})
		: m.identity_access_auth_providers_discard_note({
				name: `${configuringAuthProvider?.name}`,
				current:
					activeProvider?.name ?? m.identity_access_auth_providers_current_provider_capitalized()
			})}
	submitText={m.identity_access_auth_providers_discard_switch()}
	cancelText={m.identity_access_auth_providers_keep_editing()}
	loading={switching}
	onsuccess={handleUnstageProvider}
	oncancel={() => (confirmDiscardSwitch = false)}
/>

<Confirm
	show={confirmResidualCleanup}
	title={m.identity_access_auth_providers_scim_residual_title()}
	msg={m.identity_access_auth_providers_scim_residual_msg({
		name: residualProvider?.name ?? ''
	})}
	note={residualCleanupNote}
	classes={{ note: 'text-left' }}
	submitText={m.identity_access_auth_providers_scim_residual_submit()}
	cancelText={m.common_cancel()}
	loading={residualCleanupLoading}
	onsuccess={handleRemoveResidualGroupData}
	oncancel={() => (confirmResidualCleanup = false)}
/>

{#snippet residualCleanupNote()}
	<div class="flex flex-col gap-2 text-sm">
		<p>{residualCleanupSummary}</p>
		{#if referencedResidualGroups.length > 0}
			<p>
				{m.identity_access_auth_providers_scim_residual_also({
					name: residualProvider?.name ?? ''
				})}
			</p>
			<ul class="flex max-h-48 list-disc flex-col gap-1 overflow-y-auto pl-5">
				{#each referencedResidualGroups as group (group.id)}
					<li>
						<span class="font-medium">{group.name || group.id}</span>:
						{group.references?.map(describeGroupReference).join('; ')}
					</li>
				{/each}
			</ul>
		{/if}
	</div>
{/snippet}

<ProviderDeconfigureConfirm
	bind:this={deconfigureAuthProviderDialog}
	providers={confirmDeconfigureAuthProvider ? [confirmDeconfigureAuthProvider] : undefined}
	onConfirm={handleDeconfigureAuthProvider}
	onCancel={() => {
		deconfigureAuthProviderDialog?.close();
		confirmDeconfigureAuthProvider = undefined;
	}}
	{loading}
/>

<ResponsiveDialog bind:this={setupSignInDialog} class="w-md">
	{#snippet titleContent()}
		<h3 class="text-lg font-semibold">
			{m.identity_access_auth_providers_next_step_owner_setup()}
		</h3>
	{/snippet}

	<OwnerSetupPrompt
		{isLocalSetup}
		localUserEmail={setupLocalUserEmail}
		provider={configuringAuthProvider}
		tempLoginUrl={setupTempLoginUrl}
		showTitle={false}
	/>
</ResponsiveDialog>

<LicenseProviderDialog
	bind:provider={licenseRequiredProvider}
	allowSignup={!licenseRequiredProvider?.configured && canRegisterCommunity(license.current)}
	hasLicense={hasLicense(license.current)}
	endpoint={AdminService.createCommunityLicense}
	onSubmit={handleCommunitySubmit}
	signUpMessage={m.identity_access_auth_providers_signup_message()}
/>
