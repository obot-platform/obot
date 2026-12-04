import { replaceState } from '$app/navigation';
import { page as appPage } from '$app/state';
import { CommonAuthProviderIds, LOCAL_AUTH_MIN_PASSWORD_LENGTH } from '$lib/constants';
import * as navigation from '$lib/navigation';
import { AdminService, Group, Role } from '$lib/services';
import type { AuthProvider } from '$lib/services/admin/types';
import type { APIKey } from '$lib/services/api-keys/types';
import { notifications, version } from '$lib/stores';
import { adminConfigStore } from '$lib/stores/adminConfig.svelte';
import { createMockProfile, preparePageData } from '../../tests/helpers/pageData';
import {
	getProfileResponse,
	initiateTempLoginResponse,
	listAuthProvidersResponse,
	listUsersResponse
} from '../../tests/mocks/data';
import { worker } from '../../tests/mocks/worker';
import type { PageData } from './$types';
import IdentityAccessPage from './+page.svelte';
import { http, HttpResponse } from 'msw';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page, userEvent } from 'vitest/browser';

vi.mock('$app/navigation', () => {
	return {
		goto: vi.fn(),
		invalidate: vi.fn(),
		invalidateAll: vi.fn(),
		preloadCode: vi.fn(),
		preloadData: vi.fn(),
		beforeNavigate: vi.fn(),
		afterNavigate: vi.fn(),
		onNavigate: vi.fn(),
		pushState: vi.fn(),
		replaceState: vi.fn(),
		disableScrollHandling: vi.fn()
	};
});

vi.mock(import('$lib/navigation'), { spy: true });

const googleProvider = listAuthProvidersResponse.find(
	(provider) => provider.id === CommonAuthProviderIds.GOOGLE
)!;
const entraProvider = listAuthProvidersResponse.find(
	(provider) => provider.id === CommonAuthProviderIds.ENTRA
)!;

const googleConfigured: AuthProvider = {
	...googleProvider,
	configured: true,
	missingConfigurationParameters: []
};

const oktaProvider: AuthProvider = {
	id: 'okta-auth-provider',
	created: googleProvider.created,
	type: 'authprovider',
	name: 'Okta',
	icon: '/admin/assets/okta_icon_small.png',
	image: '',
	port: 0,
	configured: false,
	missingConfigurationParameters: [],
	entitlementsMissing: false,
	namespace: 'default',
	requiredConfigurationParameters: [
		{
			name: 'OBOT_OKTA_AUTH_PROVIDER_CLIENT_ID',
			friendlyName: 'Client ID'
		},
		{
			name: 'OBOT_OKTA_AUTH_PROVIDER_ISSUER_URL',
			friendlyName: 'Org URL'
		}
	],
	optionalConfigurationParameters: [
		{
			name: 'OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID',
			friendlyName: 'API Services Client ID',
			description:
				"Client ID of an Okta API Services app, which Obot uses to fetch each user's groups from the Okta Management API when they sign in."
		},
		{
			name: 'OBOT_OKTA_AUTH_PROVIDER_SERVICE_PRIVATE_KEY',
			friendlyName: 'API Services Private Key',
			sensitive: true,
			multiline: true
		}
	],
	scim: {
		directoryParameters: [
			'OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID',
			'OBOT_OKTA_AUTH_PROVIDER_SERVICE_PRIVATE_KEY'
		],
		issuerParameter: 'OBOT_OKTA_AUTH_PROVIDER_ISSUER_URL'
	}
};

const oneLoginProvider: AuthProvider = {
	id: 'onelogin-auth-provider',
	created: googleProvider.created,
	type: 'authprovider',
	name: 'OneLogin',
	icon: '/admin/assets/onelogin_icon.png',
	image: '',
	port: 0,
	configured: false,
	missingConfigurationParameters: [],
	entitlementsMissing: false,
	namespace: 'default',
	requiredConfigurationParameters: [
		{
			name: 'OBOT_ONELOGIN_AUTH_PROVIDER_CLIENT_ID',
			friendlyName: 'Client ID'
		},
		{
			name: 'OBOT_ONELOGIN_AUTH_PROVIDER_ISSUER_URL',
			friendlyName: 'Issuer URL'
		}
	],
	optionalConfigurationParameters: [
		{
			name: 'OBOT_ONELOGIN_AUTH_PROVIDER_API_BASE_URL',
			friendlyName: 'API Base URL'
		},
		{
			name: 'OBOT_ONELOGIN_AUTH_PROVIDER_API_CLIENT_ID',
			friendlyName: 'API Client ID',
			description:
				'Leave this and the client secret empty to provision users and groups through SCIM instead.'
		},
		{
			name: 'OBOT_ONELOGIN_AUTH_PROVIDER_API_CLIENT_SECRET',
			friendlyName: 'API Client Secret',
			sensitive: true
		}
	],
	scim: {
		directoryParameters: [
			'OBOT_ONELOGIN_AUTH_PROVIDER_API_CLIENT_ID',
			'OBOT_ONELOGIN_AUTH_PROVIDER_API_CLIENT_SECRET'
		],
		issuerParameter: 'OBOT_ONELOGIN_AUTH_PROVIDER_ISSUER_URL'
	}
};

// Microsoft Entra, set up for SCIM: it has no directory parameters, and a hidden choice parameter
// that chooses SCIM-first setup, which the server lists only while the provider is not configured.
const entraSCIMProvider: AuthProvider = {
	...entraProvider,
	configured: false,
	missingConfigurationParameters: [],
	entitlementsMissing: false,
	optionalConfigurationParameters: [
		...(entraProvider.optionalConfigurationParameters ?? []),
		{
			name: 'OBOT_ENTRA_AUTH_PROVIDER_SCIM',
			description: 'Set to true to provision users and groups through SCIM.',
			hidden: true
		}
	],
	scim: {
		directoryParameters: [],
		choiceParameter: 'OBOT_ENTRA_AUTH_PROVIDER_SCIM',
		issuerParameter: 'OBOT_ENTRA_AUTH_PROVIDER_TENANT_ID'
	}
};

function providerCard(name: string) {
	return page.getByRole('heading', { name, exact: true }).locator('..');
}

async function renderIdentityAccessPage({
	authProviders = [googleProvider, entraProvider],
	authEnabled = true,
	bootstrap = false,
	view = 'auth-providers',
	provider,
	groups,
	apiKeys = [],
	users = [],
	currentAuthProvider,
	groupRoleAssignments = [],
	orgGroups = [],
	recovery = false
}: {
	authProviders?: AuthProvider[];
	authEnabled?: boolean;
	bootstrap?: boolean;
	view?: string;
	provider?: string;
	groups?: string[];
	apiKeys?: APIKey[];
	users?: PageData['users'];
	currentAuthProvider?: string;
	groupRoleAssignments?: PageData['groupRoleAssignments'];
	orgGroups?: PageData['groups'];
	recovery?: boolean;
} = {}) {
	const profile = createMockProfile(groups);
	profile.currentAuthProvider = currentAuthProvider;
	if (recovery) {
		profile.currentAuthProvider = 'obot-recovery';
		profile.isRecoverySession = () => true;
	}
	if (bootstrap) {
		profile.currentAuthProvider = 'bootstrap';
		profile.isBootstrapUser = () => true;
	}

	(appPage.url as URL).searchParams.set('view', view);
	if (provider) {
		(appPage.url as URL).searchParams.set('provider', provider);
	}
	// Layout's bootstrap splash would otherwise sit on top of the Auth Providers tab.
	localStorage.setItem('seenSplashDialog', new Date().toISOString());

	const data = await preparePageData<PageData>({
		users,
		groups: orgGroups,
		groupRoleAssignments,
		defaultUsersRole: undefined,
		authProviders,
		authEnabled,
		apiKeys,
		profile
	});

	adminConfigStore.updateAuthProviders(authProviders);
	return render(IdentityAccessPage, { data });
}

function mockConfigureFlow(configuredProviders: AuthProvider[]) {
	const configureAuthProvider = vi.fn(async ({ request }) => {
		const body = await request.json();
		expect(body).toMatchObject({
			OBOT_GOOGLE_AUTH_PROVIDER_CLIENT_ID: 'test-client-id',
			OBOT_GOOGLE_AUTH_PROVIDER_CLIENT_SECRET: 'test-client-secret',
			OBOT_AUTH_PROVIDER_EMAIL_DOMAINS: '*'
		});
		return new HttpResponse(null, { status: 204 });
	});

	worker.use(
		http.post(`/api/auth-providers/${googleProvider.id}/reveal`, () =>
			HttpResponse.json(null, { status: 404 })
		),
		http.post(`/api/auth-providers/${googleProvider.id}/configure`, configureAuthProvider),
		http.get('/api/auth-providers', () => HttpResponse.json({ items: configuredProviders })),
		http.post('/api/setup/cancel-temp-login', () => new HttpResponse(null, { status: 404 })),
		http.post('/api/setup/initiate-temp-login', () => HttpResponse.json(initiateTempLoginResponse))
	);

	return { configureAuthProvider };
}

const localProvider: AuthProvider = {
	id: CommonAuthProviderIds.LOCAL,
	created: googleProvider.created,
	type: 'authprovider',
	name: 'Local',
	icon: '/admin/assets/local_icon_small.png',
	image: '',
	port: 0,
	configured: false,
	missingConfigurationParameters: [],
	entitlementsMissing: false,
	namespace: 'default'
};

const localConfigured: AuthProvider = {
	...localProvider,
	configured: true
};

function mockLocalOnboarding({ redirectUrl = initiateTempLoginResponse.redirectUrl } = {}) {
	const initiateTempLogin = vi.fn(() =>
		HttpResponse.json({ ...initiateTempLoginResponse, redirectUrl })
	);
	let users: { id: string; email: string; created: string; requirePasswordChange: boolean }[] = [];

	worker.use(
		http.post(`/api/auth-providers/${localProvider.id}/reveal`, () =>
			HttpResponse.json(null, { status: 404 })
		),
		http.post(
			`/api/auth-providers/${localProvider.id}/configure`,
			() => new HttpResponse(null, { status: 204 })
		),
		http.get('/api/auth-providers', () => HttpResponse.json({ items: [localConfigured] })),
		http.get('/api/local-auth/users', () => HttpResponse.json({ items: users })),
		http.post('/api/local-auth/users', async ({ request }) => {
			const body = (await request.json()) as { email: string };
			const user = {
				id: 'user-1',
				email: body.email,
				created: '2026-01-01T00:00:00.000Z',
				requirePasswordChange: false
			};
			users = [...users, user];
			return HttpResponse.json(user);
		}),
		http.post('/api/setup/cancel-temp-login', () => new HttpResponse(null, { status: 404 })),
		http.post('/api/setup/initiate-temp-login', initiateTempLogin)
	);

	return { initiateTempLogin };
}

async function createInitialLocalUser() {
	const dialog = page.getByRole('dialog');
	await expect.element(dialog.getByLabelText('Email', { exact: true })).toBeVisible();
	await dialog.getByLabelText('Email', { exact: true }).fill('ada@example.com');
	await page.getByCSS('#initial-user-password').fill('a'.repeat(LOCAL_AUTH_MIN_PASSWORD_LENGTH));
	await page
		.getByCSS('#initial-user-password-confirm')
		.fill('a'.repeat(LOCAL_AUTH_MIN_PASSWORD_LENGTH));
	await dialog.getByRole('button', { name: 'Continue', exact: true }).click();
}

async function configureGoogleProvider() {
	await providerCard('Google').getByRole('button', { name: 'Configure', exact: true }).click();

	const dialog = page.getByRole('dialog');
	await expect.element(dialog.getByText('Set Up Google', { exact: true })).toBeVisible();

	await dialog.getByLabelText('Client ID', { exact: true }).fill('test-client-id');
	await dialog.getByLabelText('Client Secret', { exact: true }).fill('test-client-secret');
	await dialog.getByRole('button', { name: 'Confirm', exact: true }).click();
}

beforeEach(() => {
	vi.mocked(navigation.reloadPage).mockImplementation(() => {});
});

afterEach(() => {
	(appPage.url as URL).searchParams.delete('view');
	(appPage.url as URL).searchParams.delete('subview');
	(appPage.url as URL).searchParams.delete('provider');
	if (window.location.hash) {
		window.history.replaceState(null, '', window.location.pathname + window.location.search);
	}
	vi.mocked(navigation.reloadPage).mockRestore();
});

describe('Identity & Access Page', () => {
	it.each([
		{ configured: true, staged: false, available: true },
		{ configured: false, staged: false, available: false }
	])(
		'allows Local account management when configured=$configured and staged=$staged',
		async ({ configured, staged, available }) => {
			const email = 'pending-local@example.com';
			const authProviders: AuthProvider[] = [
				{ ...googleConfigured, configured: !configured },
				{ ...localProvider, configured, staged }
			];
			worker.use(
				http.get('*/api/auth-providers', () => HttpResponse.json({ items: authProviders })),
				http.get('*/api/local-auth/users', () =>
					HttpResponse.json({
						items: [
							{
								id: 'pending-local',
								email,
								created: '2026-01-01T00:00:00Z',
								requirePasswordChange: true
							}
						]
					})
				)
			);
			await renderIdentityAccessPage({
				view: 'users',
				groups: [Group.OWNER, Group.ADMIN],
				authProviders
			});
			const createButton = page.getByRole('button', { name: 'Create New User', exact: true });
			if (available) {
				await expect.element(createButton).toBeVisible();
				await expect.element(page.getByRole('row').filter({ hasText: email })).toBeVisible();
				await createButton.click();
				await expect.element(page.getByRole('dialog')).toBeVisible();
			} else {
				await expect.element(createButton).not.toBeInTheDocument();
				await expect
					.element(page.getByRole('row').filter({ hasText: email }))
					.not.toBeInTheDocument();
			}
		}
	);

	it('adds Read-Only Admin to an existing IdP group role', async () => {
		const group = { id: 'idp/reviewers', name: 'Security reviewers' };
		const role = Role.POWERUSER_PLUS | Role.AUDITOR;
		const updateRole = vi
			.spyOn(AdminService, 'updateGroupRoleAssignment')
			.mockImplementation(async (_groupName, assignment) => assignment);
		await renderIdentityAccessPage({
			view: 'groups',
			groups: [Group.ADMIN],
			orgGroups: [group],
			groupRoleAssignments: [{ groupName: group.id, role }]
		});

		await page.getByRole('row').filter({ hasText: group.name }).getByRole('button').click();
		await page.getByRole('button', { name: 'Update Role', exact: true }).click();
		const dialog = page.getByRole('dialog');
		await dialog.getByRole('checkbox', { name: /^Read-Only Admin/ }).click();
		await dialog.getByRole('button', { name: 'Update', exact: true }).click();

		await vi.waitFor(() =>
			expect(updateRole).toHaveBeenCalledWith(
				group.id,
				expect.objectContaining({ role: role | Role.ADMIN_READONLY })
			)
		);
	});

	it('drops Read-Only Admin when a group mapping is changed to Admin', async () => {
		const group = { id: 'idp/reviewers', name: 'Security reviewers' };
		const updateRole = vi
			.spyOn(AdminService, 'updateGroupRoleAssignment')
			.mockImplementation(async (_groupName, assignment) => assignment);
		await renderIdentityAccessPage({
			view: 'groups',
			groups: [Group.ADMIN, Group.ADMIN_READONLY],
			orgGroups: [group],
			groupRoleAssignments: [{ groupName: group.id, role: Role.ADMIN_READONLY }]
		});

		await page.getByRole('row').filter({ hasText: group.name }).getByRole('button').click();
		await page.getByRole('button', { name: 'Update Role', exact: true }).click();
		const dialog = page.getByRole('dialog');
		await dialog.getByRole('radio', { name: /^Admin / }).click();
		await expect
			.element(dialog.getByRole('checkbox', { name: /^Read-Only Admin/ }))
			.not.toBeInTheDocument();
		await dialog.getByRole('button', { name: 'Update', exact: true }).click();

		await vi.waitFor(() =>
			expect(updateRole).toHaveBeenCalledWith(
				group.id,
				expect.objectContaining({ role: Role.ADMIN })
			)
		);
	});

	describe('local bootstrap setup', () => {
		const localConfigured: AuthProvider = {
			...googleProvider,
			id: CommonAuthProviderIds.LOCAL,
			name: 'Local',
			configured: true,
			missingConfigurationParameters: []
		};

		function mockLocalSetup(emails: string[]) {
			let users = emails.map((email, i) => ({
				id: String(i + 1),
				email,
				created: '2026-09-15T00:00:00Z',
				requirePasswordChange: false
			}));
			const initiate = vi.fn(() => HttpResponse.json(initiateTempLoginResponse));
			const setPassword = vi.fn(() => new HttpResponse(null, { status: 204 }));
			vi.mocked(replaceState).mockImplementation(() => Promise.resolve());

			worker.use(
				http.get('/api/auth-providers', () => HttpResponse.json({ items: [localConfigured] })),
				http.post(`/api/auth-providers/${CommonAuthProviderIds.LOCAL}/reveal`, () =>
					HttpResponse.json({ OBOT_AUTH_PROVIDER_EMAIL_DOMAINS: '*' })
				),
				http.get('/api/local-auth/users', () => HttpResponse.json({ items: users })),
				http.post('/api/local-auth/users', async ({ request }) => {
					const body = (await request.json()) as { email: string };
					const user = {
						id: '1',
						email: body.email,
						created: '2026-09-15T00:00:00Z',
						requirePasswordChange: false
					};
					users = [...users, user];
					return HttpResponse.json(user);
				}),
				http.post('/api/local-auth/users/:id/password', setPassword),
				http.post('/api/setup/initiate-temp-login', initiate),
				http.post('/api/setup/cancel-temp-login', () => new HttpResponse(null, { status: 404 }))
			);

			return { initiate, setPassword };
		}

		function ownerLoginPrompt() {
			return page.getByText('Next Step: Owner Setup');
		}

		it('offers the owner login as a button rather than redirecting to it', async () => {
			mockLocalSetup(['owner@example.com']);
			await renderIdentityAccessPage({ authProviders: [localConfigured], bootstrap: true });

			await expect.element(ownerLoginPrompt()).toBeVisible();
			const signIn = page.getByRole('link', { name: /Sign in as owner@example.com/ });
			await expect.element(signIn).toHaveAttribute('href', initiateTempLoginResponse.redirectUrl);
		});

		it('opens domain settings for a configured local provider', async () => {
			mockLocalSetup([]);
			await renderIdentityAccessPage({ authProviders: [localConfigured], bootstrap: true });

			await providerCard('Local').getByRole('button', { name: 'Modify', exact: true }).click();
			const dialog = page.getByRole('dialog').filter({ hasText: 'Set Up Local' });
			await expect
				.element(dialog.getByText('Allowed Email Domains', { exact: true }))
				.toBeVisible();
			await expect
				.element(dialog.getByRole('button', { name: 'Continue', exact: true }))
				.not.toBeInTheDocument();
			await expect.element(dialog.getByLabelText('Email', { exact: true })).not.toBeInTheDocument();
		});

		it('keeps explicit handoff for a legacy setup with multiple local accounts', async () => {
			mockLocalSetup(['owner@example.com', 'legacy@example.com']);
			await renderIdentityAccessPage({ authProviders: [localConfigured], bootstrap: true });

			await expect.element(ownerLoginPrompt()).toBeVisible();
			await expect.element(page.getByRole('link', { name: /Continue with Local/ })).toBeVisible();
		});
	});

	describe('agents tab', () => {
		const apiKey: APIKey = {
			id: 42,
			userId: Number(listUsersResponse[0].id),
			name: 'Test Agent Scope',
			canAccessAPI: false,
			canAccessLLMProxy: true,
			canAccessSkills: false,
			canAccessDeviceScans: false,
			createdAt: '2026-01-01T00:00:00.000Z'
		};

		it('non-admin users only see the Agents tab and can create a scope', async () => {
			await renderIdentityAccessPage({
				view: 'agents',
				groups: [Group.USER],
				apiKeys: [apiKey]
			});

			await expect
				.element(page.getByRole('button', { name: 'Users', exact: true }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Groups', exact: true }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Roles', exact: true }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Auth Providers', exact: true }))
				.not.toBeInTheDocument();
			await expect
				.element(page.getByRole('button', { name: 'Create Agent Identity', exact: true }))
				.toBeVisible();
			await expect.element(page.getByText(apiKey.name, { exact: true })).toBeVisible();
		});

		it('allows readonly admins to create personal agent identities', async () => {
			await renderIdentityAccessPage({
				view: 'agents',
				groups: [Group.ADMIN_READONLY],
				apiKeys: [apiKey]
			});

			await expect
				.element(page.getByRole('button', { name: 'Create Agent Identity', exact: true }))
				.toBeVisible();
		});
	});

	describe('auth provider credentials', () => {
		it.each([
			{ name: 'an admin', groups: [Group.ADMIN_READONLY, Group.ADMIN], reveals: true },
			{
				name: 'a read-only admin with auditor',
				groups: [Group.ADMIN_READONLY, Group.AUDITOR],
				reveals: true
			},
			{ name: 'an auditor', groups: [Group.USER, Group.AUDITOR], reveals: true },
			{ name: 'a read-only admin', groups: [Group.ADMIN_READONLY], reveals: false }
		])(
			'loads the appropriate saved configuration when $name opens a provider',
			async ({ name, groups, reveals }) => {
				// Give each case its own provider so its requests can be counted independently.
				const provider: AuthProvider = {
					...googleConfigured,
					id: `${googleConfigured.id}-${name.replaceAll(' ', '-')}`
				};
				let revealed = 0;
				let configurationReads = 0;
				worker.use(
					http.post(`/api/auth-providers/${provider.id}/reveal`, () => {
						revealed++;
						return HttpResponse.json({});
					}),
					http.get(`/api/auth-providers/${provider.id}/configuration`, () => {
						configurationReads++;
						return HttpResponse.json({
							OBOT_GOOGLE_AUTH_PROVIDER_CLIENT_ID: 'saved-client-id',
							OBOT_AUTH_PROVIDER_EMAIL_DOMAINS: 'example.test'
						});
					})
				);
				await renderIdentityAccessPage({ authProviders: [provider], groups });

				await providerCard('Google')
					.getByRole('button', { name: /^(View|Modify)$/ })
					.click();
				const dialog = page.getByRole('dialog');
				await expect.element(dialog).toBeVisible();
				if (reveals) {
					expect(revealed).toBe(1);
					expect(configurationReads).toBe(0);
				} else {
					expect(configurationReads).toBe(1);
					expect(revealed).toBe(0);
					const clientID = dialog.getByLabelText('Client ID', { exact: true });
					await expect.element(clientID).toHaveValue('saved-client-id');
					await expect.element(clientID).toBeDisabled();
					await expect.element(dialog.getByText('example.test', { exact: true })).toBeVisible();
					await expect
						.element(dialog.getByLabelText('Client Secret', { exact: true }))
						.toHaveValue('');
				}
			}
		);
	});

	describe('auth providers tab', () => {
		describe('sub-tabs', () => {
			function subTabs() {
				return page.getByRole('navigation', { name: 'Auth Providers' });
			}

			it('shows the providers, and links to SCIM, which has no tab of its own', async () => {
				await renderIdentityAccessPage({ groups: [Group.OWNER, Group.ADMIN] });

				await expect.element(providerCard('Google')).toBeVisible();
				await expect
					.element(subTabs().getByRole('link', { name: 'Providers', exact: true }))
					.toHaveAttribute('aria-current', 'page');
				await expect
					.element(subTabs().getByRole('link', { name: 'SCIM', exact: true }))
					.toHaveAttribute('href', '/identity-access?view=auth-providers&subview=scim');
				await expect
					.element(page.getByRole('button', { name: 'SCIM', exact: true }))
					.not.toBeInTheDocument();
			});

			it('shows SCIM on its sub-tab', async () => {
				(appPage.url as URL).searchParams.set('subview', 'scim');
				await renderIdentityAccessPage({ groups: [Group.OWNER, Group.ADMIN] });

				await expect
					.element(page.getByRole('heading', { name: 'SCIM provisioning is not set up' }))
					.toBeVisible();
				await expect
					.element(subTabs().getByRole('link', { name: 'SCIM', exact: true }))
					.toHaveAttribute('aria-current', 'page');
				await expect
					.element(subTabs().getByRole('link', { name: 'Providers', exact: true }))
					.toHaveAttribute('href', '/identity-access?view=auth-providers');
				await expect.element(providerCard('Google')).not.toBeInTheDocument();
			});
		});

		describe('Keycloak realm configuration', () => {
			const issuerParameter = 'OBOT_KEYCLOAK_AUTH_PROVIDER_ISSUER_URL';
			const keycloakProvider: AuthProvider = {
				...googleProvider,
				id: CommonAuthProviderIds.KEYCLOAK,
				name: 'Keycloak',
				configured: false,
				missingConfigurationParameters: [],
				entitlementsMissing: false,
				requiredConfigurationParameters: [
					{ name: issuerParameter, friendlyName: 'Realm Issuer URL' },
					{ name: 'OBOT_KEYCLOAK_AUTH_PROVIDER_CLIENT_ID', friendlyName: 'Client ID' },
					{
						name: 'OBOT_KEYCLOAK_AUTH_PROVIDER_CLIENT_SECRET',
						friendlyName: 'Client Secret',
						sensitive: true
					},
					{
						name: 'OBOT_KEYCLOAK_AUTH_PROVIDER_SERVICE_CLIENT_ID',
						friendlyName: 'Directory Service Client ID'
					},
					{
						name: 'OBOT_KEYCLOAK_AUTH_PROVIDER_SERVICE_CLIENT_SECRET',
						friendlyName: 'Directory Service Client Secret',
						sensitive: true
					}
				],
				optionalConfigurationParameters: []
			};

			async function openKeycloakForm(provider: AuthProvider, values?: Record<string, string>) {
				worker.use(
					http.post(`/api/auth-providers/${provider.id}/reveal`, () =>
						values ? HttpResponse.json(values) : HttpResponse.json(null, { status: 404 })
					)
				);
				await renderIdentityAccessPage({
					authProviders: [provider],
					groups: [Group.OWNER, Group.ADMIN]
				});
				await providerCard('Keycloak')
					.getByRole('button', { name: provider.configured ? 'Modify' : 'Configure', exact: true })
					.click();
				const dialog = page.getByRole('dialog').filter({ hasText: 'Set Up Keycloak' });
				await expect
					.element(dialog.getByLabelText('Realm Issuer URL', { exact: true }))
					.toBeVisible();
				return dialog;
			}

			it('submits a changed issuer for a configured Keycloak provider', async () => {
				const configure = vi.fn<(body: Record<string, string>) => void>();
				worker.use(
					http.post(`/api/auth-providers/${keycloakProvider.id}/configure`, async ({ request }) => {
						configure((await request.json()) as Record<string, string>);
						return HttpResponse.json({ ...keycloakProvider, configured: true });
					})
				);
				const values = {
					[issuerParameter]: 'https://old.example.com/realms/employees',
					OBOT_KEYCLOAK_AUTH_PROVIDER_CLIENT_ID: 'login-client',
					OBOT_KEYCLOAK_AUTH_PROVIDER_CLIENT_SECRET: 'login-secret',
					OBOT_KEYCLOAK_AUTH_PROVIDER_SERVICE_CLIENT_ID: 'directory-client',
					OBOT_KEYCLOAK_AUTH_PROVIDER_SERVICE_CLIENT_SECRET: 'directory-secret'
				};
				const dialog = await openKeycloakForm({ ...keycloakProvider, configured: true }, values);
				const issuer = dialog.getByLabelText('Realm Issuer URL', { exact: true });
				await expect.element(issuer).not.toBeDisabled();
				await issuer.fill('https://new.example.com/realms/employees');
				await dialog.getByRole('button', { name: 'Confirm', exact: true }).click();
				await vi.waitFor(() => {
					expect(configure).toHaveBeenCalledExactlyOnceWith({
						...values,
						[issuerParameter]: 'https://new.example.com/realms/employees'
					});
				});
			});

			it('links the Keycloak setup documentation', async () => {
				const dialog = await openKeycloakForm(keycloakProvider);

				await expect
					.element(dialog.getByRole('link', { name: 'the documentation', exact: true }))
					.toHaveAttribute('href', 'https://docs.obot.ai/configuration/auth-providers/#keycloak');
			});
		});

		describe('SCIM setup of the Okta provider', () => {
			async function openOktaForm(provider: AuthProvider, values?: Record<string, string>) {
				worker.use(
					http.post(`/api/auth-providers/${provider.id}/reveal`, () =>
						values ? HttpResponse.json(values) : HttpResponse.json(null, { status: 404 })
					)
				);
				await renderIdentityAccessPage({
					authProviders: [provider],
					groups: [Group.OWNER, Group.ADMIN]
				});
				const buttonName = provider.configured ? 'Modify' : 'Configure';
				await providerCard('Okta').getByRole('button', { name: buttonName, exact: true }).click();
				await expect.element(page.getByLabelText('Org URL', { exact: true })).toBeVisible();
			}

			describe('choice between SCIM and the Okta API', () => {
				let configure = vi.fn<(body: Record<string, string>) => void>();

				beforeEach(() => {
					configure = vi.fn<(body: Record<string, string>) => void>();
					worker.use(
						http.post(`/api/auth-providers/${oktaProvider.id}/configure`, async ({ request }) => {
							configure((await request.json()) as Record<string, string>);
							return HttpResponse.json(oktaProvider);
						})
					);
				});

				function choiceButton(name: 'SCIM' | 'Okta API') {
					return page.getByRole('radio', { name, exact: true });
				}

				async function fillOIDCFields() {
					await page.getByLabelText('Client ID', { exact: true }).fill('oidc-client');
					await page.getByLabelText('Org URL', { exact: true }).fill('https://example.okta.com');
				}

				async function confirm() {
					await page.getByRole('button', { name: 'Confirm', exact: true }).click();
				}

				it('provisions through SCIM by default, without the API Services credentials', async () => {
					await openOktaForm(oktaProvider);

					await expect.element(choiceButton('SCIM')).toBeChecked();
					await expect.element(choiceButton('Okta API')).not.toBeChecked();
					await expect
						.element(page.getByText(/Okta provisions users and groups through SCIM/))
						.toBeVisible();
					await expect
						.element(page.getByLabelText('API Services Client ID', { exact: true }))
						.not.toBeInTheDocument();
					await expect
						.element(page.getByLabelText('API Services Private Key', { exact: true }))
						.not.toBeInTheDocument();

					await fillOIDCFields();
					await confirm();

					await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
					const body = configure.mock.calls[0][0];
					expect(body).toMatchObject({
						OBOT_OKTA_AUTH_PROVIDER_CLIENT_ID: 'oidc-client',
						OBOT_OKTA_AUTH_PROVIDER_ISSUER_URL: 'https://example.okta.com'
					});
					expect(body).not.toHaveProperty('OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID');
					expect(body).not.toHaveProperty('OBOT_OKTA_AUTH_PROVIDER_SERVICE_PRIVATE_KEY');
				});

				it('requires the API Services credentials for the Okta API', async () => {
					await openOktaForm(oktaProvider);

					await choiceButton('Okta API').click();
					await expect.element(choiceButton('Okta API')).toBeChecked();
					await expect
						.element(page.getByText(/Obot fetches each user's groups from Okta/))
						.toBeVisible();

					await fillOIDCFields();
					await confirm();
					await expect
						.element(page.getByLabelText('API Services Private Key', { exact: true }))
						.toHaveAttribute('aria-invalid', 'true');
					expect(configure).not.toHaveBeenCalled();

					await page
						.getByLabelText('API Services Client ID', { exact: true })
						.fill('service-client');
					await page
						.getByLabelText('API Services Private Key', { exact: true })
						.fill('private-key');
					await confirm();

					await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
					expect(configure.mock.calls[0][0]).toMatchObject({
						OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID: 'service-client',
						OBOT_OKTA_AUTH_PROVIDER_SERVICE_PRIVATE_KEY: 'private-key'
					});
				});

				// Blank credentials are not submitted, which the server takes as choosing SCIM.
				it('does not take blank API Services credentials for the Okta API', async () => {
					await openOktaForm(oktaProvider);

					await choiceButton('Okta API').click();
					await fillOIDCFields();
					await page.getByLabelText('API Services Client ID', { exact: true }).fill('   ');
					await page.getByLabelText('API Services Private Key', { exact: true }).fill('   ');
					await confirm();

					await expect
						.element(page.getByLabelText('API Services Private Key', { exact: true }))
						.toHaveAttribute('aria-invalid', 'true');
					expect(configure).not.toHaveBeenCalled();
				});

				it('leaves out what was entered for the Okta API once SCIM is chosen again', async () => {
					await openOktaForm(oktaProvider);

					const serviceClientID = page.getByLabelText('API Services Client ID', { exact: true });
					await choiceButton('Okta API').click();
					await serviceClientID.fill('service-client');
					await choiceButton('SCIM').click();
					await expect.element(serviceClientID).not.toBeInTheDocument();

					// Choosing the Okta API again brings back what was entered for it.
					await choiceButton('Okta API').click();
					await expect.element(serviceClientID).toHaveValue('service-client');
					await choiceButton('SCIM').click();

					await fillOIDCFields();
					await confirm();

					await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
					expect(configure.mock.calls[0][0]).not.toHaveProperty(
						'OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID'
					);
				});

				it('switches between SCIM and the Okta API with the arrow keys', async () => {
					await openOktaForm(oktaProvider);

					// Clicking the selected option focuses it without changing the choice.
					await choiceButton('SCIM').click();
					await userEvent.keyboard('{ArrowRight}');
					await expect.element(choiceButton('Okta API')).toBeChecked();
					await expect
						.element(page.getByLabelText('API Services Client ID', { exact: true }))
						.toBeVisible();

					await userEvent.keyboard('{ArrowLeft}');
					await expect.element(choiceButton('SCIM')).toBeChecked();
					await expect
						.element(page.getByLabelText('API Services Client ID', { exact: true }))
						.not.toBeInTheDocument();
				});

				it('selects the Okta API when its credentials are stored', async () => {
					await openOktaForm(oktaProvider, {
						OBOT_OKTA_AUTH_PROVIDER_CLIENT_ID: 'oidc-client',
						OBOT_OKTA_AUTH_PROVIDER_ISSUER_URL: 'https://example.okta.com',
						OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID: 'service-client',
						OBOT_OKTA_AUTH_PROVIDER_SERVICE_PRIVATE_KEY: 'private-key'
					});

					await expect.element(choiceButton('Okta API')).toBeChecked();
					await expect
						.element(page.getByLabelText('API Services Client ID', { exact: true }))
						.toHaveValue('service-client');
				});

				// The server serves the directory parameters of a provider that synchronizes its directory
				// as required ones.
				const oktaSynchronizing: AuthProvider = {
					...oktaProvider,
					configured: true,
					requiredConfigurationParameters: [
						...oktaProvider.requiredConfigurationParameters!,
						...oktaProvider.optionalConfigurationParameters!
					],
					optionalConfigurationParameters: []
				};
				const oktaSynchronizingValues = {
					OBOT_OKTA_AUTH_PROVIDER_CLIENT_ID: 'oidc-client',
					OBOT_OKTA_AUTH_PROVIDER_ISSUER_URL: 'https://example.okta.com',
					OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID: 'service-client',
					OBOT_OKTA_AUTH_PROVIDER_SERVICE_PRIVATE_KEY: 'private-key'
				};
				const oktaSCIMConnected: AuthProvider = {
					...oktaProvider,
					configured: true,
					scimState: 'connected',
					optionalConfigurationParameters: []
				};
				const oktaSCIMConnectedValues = {
					OBOT_OKTA_AUTH_PROVIDER_CLIENT_ID: 'oidc-client',
					OBOT_OKTA_AUTH_PROVIDER_ISSUER_URL: 'https://example.okta.com'
				};

				function directoryIntegration() {
					return page.getByRole('dialog').getByText('Directory integration:').locator('..');
				}

				it('shows the Okta API as made once Okta synchronizes its directory', async () => {
					await openOktaForm(oktaSynchronizing, oktaSynchronizingValues);

					await expect.element(choiceButton('SCIM')).not.toBeInTheDocument();
					await expect.element(choiceButton('Okta API')).not.toBeInTheDocument();
					await expect
						.element(directoryIntegration().getByText('Okta API', { exact: true }))
						.toBeVisible();
					await expect.element(page.getByText(/An Owner can move Okta to SCIM/)).toBeVisible();
					await expect
						.element(page.getByRole('link', { name: 'Go to SCIM', exact: true }))
						.toHaveAttribute('href', expect.stringContaining('subview=scim'));
					await expect
						.element(page.getByLabelText('API Services Client ID', { exact: true }))
						.toHaveValue('service-client');
				});

				it('still requires and submits the API Services credentials once Okta synchronizes its directory', async () => {
					await openOktaForm(oktaSynchronizing, oktaSynchronizingValues);

					await confirm();
					await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
					expect(configure.mock.calls[0][0]).toMatchObject({
						OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID: 'service-client',
						OBOT_OKTA_AUTH_PROVIDER_SERVICE_PRIVATE_KEY: 'private-key'
					});
				});

				it('shows SCIM as made once Okta has a SCIM connection', async () => {
					await openOktaForm(oktaSCIMConnected, oktaSCIMConnectedValues);

					await expect.element(choiceButton('SCIM')).not.toBeInTheDocument();
					await expect.element(choiceButton('Okta API')).not.toBeInTheDocument();
					await expect
						.element(directoryIntegration().getByText('SCIM', { exact: true }))
						.toBeVisible();
					await expect
						.element(page.getByText(/Its SCIM token, provisioning status, and enforcement/))
						.toBeVisible();
					await expect
						.element(page.getByRole('link', { name: 'Go to SCIM', exact: true }))
						.toHaveAttribute('href', expect.stringContaining('subview=scim'));
					await expect
						.element(page.getByLabelText('API Services Client ID', { exact: true }))
						.not.toBeInTheDocument();
				});

				// The server serves API Services credentials that are still stored as optional ones, and
				// removes them unless they are submitted again.
				it('keeps the API Services credentials still stored once Okta has a SCIM connection', async () => {
					await openOktaForm(
						{
							...oktaSCIMConnected,
							optionalConfigurationParameters: oktaProvider.optionalConfigurationParameters
						},
						{
							...oktaSCIMConnectedValues,
							OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID: 'service-client',
							OBOT_OKTA_AUTH_PROVIDER_SERVICE_PRIVATE_KEY: 'private-key'
						}
					);

					await expect
						.element(directoryIntegration().getByText('SCIM', { exact: true }))
						.toBeVisible();
					await expect
						.element(page.getByLabelText('API Services Client ID', { exact: true }))
						.toHaveValue('service-client');

					await confirm();
					await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
					expect(configure.mock.calls[0][0]).toMatchObject({
						OBOT_OKTA_AUTH_PROVIDER_SERVICE_CLIENT_ID: 'service-client',
						OBOT_OKTA_AUTH_PROVIDER_SERVICE_PRIVATE_KEY: 'private-key'
					});
				});
			});

			it('warns when the Org URL of a provider with a SCIM connection changes', async () => {
				await openOktaForm(
					{
						...oktaProvider,
						configured: true,
						scimState: 'connected',
						optionalConfigurationParameters: [],
						scim: {
							...oktaProvider.scim!,
							connectionIssuer: 'https://example.okta.com'
						}
					},
					{
						OBOT_OKTA_AUTH_PROVIDER_CLIENT_ID: 'oidc-client',
						OBOT_OKTA_AUTH_PROVIDER_ISSUER_URL: 'https://example.okta.com/'
					}
				);

				await expect
					.element(page.getByText(/belong to the Okta organization they were provisioned from/))
					.not.toBeInTheDocument();
				await page.getByLabelText('Org URL', { exact: true }).fill('https://login.example.com');
				await expect
					.element(page.getByText(/belong to the Okta organization they were provisioned from/))
					.toBeVisible();
			});

			describe('group data left from an earlier configuration', () => {
				let deconfigure = vi.fn<() => void>();

				beforeEach(async () => {
					deconfigure = vi.fn<() => void>();
					worker.use(
						http.post(`/api/auth-providers/${oktaProvider.id}/configure`, () =>
							HttpResponse.json(
								{ error: 'Okta still has group data from an earlier configuration' },
								{ status: 409 }
							)
						),
						http.get(`/api/auth-providers/${oktaProvider.id}/residual-group-data`, () =>
							HttpResponse.json({
								groups: [
									{
										id: 'okta/00g00000000000legacy',
										name: 'Legacy',
										references: [
											{
												kind: 'groupRoleAssignment',
												id: 'okta/00g00000000000legacy',
												detail: 'Admin'
											}
										]
									},
									{ id: 'okta/00g000000000000other', name: 'Other' },
									// A referenced group ID that no group has.
									{
										id: 'okta/00g0000000000missing',
										name: '',
										references: [
											{
												kind: 'groupRoleAssignment',
												id: 'okta/00g0000000000missing',
												detail: 'Basic'
											}
										]
									}
								],
								membershipCount: 2
							})
						),
						http.post(`/api/auth-providers/${oktaProvider.id}/deconfigure`, () => {
							deconfigure();
							return new HttpResponse(null, { status: 204 });
						})
					);
					await openOktaForm(oktaProvider);

					await page.getByLabelText('Client ID', { exact: true }).fill('oidc-client');
					await page.getByLabelText('Org URL', { exact: true }).fill('https://example.okta.com');
					await page.getByRole('button', { name: 'Confirm', exact: true }).click();
					await page.getByRole('button', { name: 'Remove leftover group data' }).click();
				});

				it('is removed once the admin confirms what the cleanup deletes', async () => {
					const confirm = page
						.getByRole('dialog')
						.filter({ hasText: "Remove Okta's leftover group data?" });
					await expect
						.element(confirm.getByText(/deletes 2 groups and 2 group memberships/))
						.toBeVisible();
					await expect
						.element(confirm.getByText('group role assignment (Admin)', { exact: false }))
						.toBeVisible();
					await expect
						.element(confirm.getByText('group role assignment (Basic)', { exact: false }))
						.toBeVisible();
					await expect.element(confirm.getByText('Other', { exact: true })).not.toBeInTheDocument();
					expect(deconfigure).not.toHaveBeenCalled();

					await confirm.getByRole('button', { name: 'Remove group data' }).click();
					await vi.waitFor(() => expect(deconfigure).toHaveBeenCalledOnce());
					await expect
						.element(page.getByText(/cleanup of Okta's leftover group data has started/))
						.toBeVisible();
				});

				it('is kept when the admin cancels', async () => {
					const confirm = page
						.getByRole('dialog')
						.filter({ hasText: "Remove Okta's leftover group data?" });
					await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();

					await expect
						.element(page.getByText("Remove Okta's leftover group data?"))
						.not.toBeVisible();
					expect(deconfigure).not.toHaveBeenCalled();
					await expect
						.element(page.getByRole('button', { name: 'Remove leftover group data' }))
						.toBeVisible();
				});
			});

			// Following a link out of the switch would abandon it, and SCIM setup continues only after it.
			it('shows SCIM as made without a link for a staged provider with a SCIM connection', async () => {
				const localActive: AuthProvider = {
					...googleProvider,
					id: CommonAuthProviderIds.LOCAL,
					name: 'Local',
					configured: true,
					entitlementsMissing: false
				};
				worker.use(
					http.post(`/api/auth-providers/${oktaProvider.id}/reveal`, () =>
						HttpResponse.json({
							OBOT_OKTA_AUTH_PROVIDER_CLIENT_ID: 'oidc-client',
							OBOT_OKTA_AUTH_PROVIDER_ISSUER_URL: 'https://example.okta.com'
						})
					)
				);
				await renderIdentityAccessPage({
					authProviders: [
						localActive,
						{
							...oktaProvider,
							staged: true,
							scimState: 'connected',
							optionalConfigurationParameters: []
						}
					],
					groups: [Group.ADMIN, Group.OWNER]
				});
				// The switch dialog reopens by itself at the sign-in step of a staged provider.
				await page.getByRole('button', { name: 'Configuration', exact: true }).click();

				const dialog = page.getByRole('dialog').filter({ hasText: 'Switch to Okta' });
				await expect
					.element(
						dialog
							.getByText('Directory integration:')
							.locator('..')
							.getByText('SCIM', { exact: true })
					)
					.toBeVisible();
				await expect
					.element(dialog.getByRole('radio', { name: 'SCIM', exact: true }))
					.not.toBeInTheDocument();
				await expect
					.element(dialog.getByRole('link', { name: 'Go to SCIM', exact: true }))
					.not.toBeInTheDocument();
			});

			it('shows a refused switch in the dialog and keeps what was entered', async () => {
				const refusal =
					'missing required configuration parameters: OBOT_OKTA_AUTH_PROVIDER_CLIENT_SECRET, OBOT_AUTH_PROVIDER_EMAIL_DOMAINS, OBOT_AUTH_PROVIDER_COOKIE_SECRET';
				const localActive: AuthProvider = {
					...googleProvider,
					id: CommonAuthProviderIds.LOCAL,
					name: 'Local',
					configured: true,
					entitlementsMissing: false
				};
				notifications.items = [];
				worker.use(
					http.post(`/api/auth-providers/${oktaProvider.id}/reveal`, () =>
						HttpResponse.json(null, { status: 404 })
					),
					http.post(`/api/auth-providers/${oktaProvider.id}/stage`, () =>
						HttpResponse.json({ error: refusal }, { status: 400 })
					)
				);
				await renderIdentityAccessPage({
					authProviders: [localActive, oktaProvider],
					groups: [Group.ADMIN, Group.OWNER]
				});
				// A short window makes the form scroll, so the error at its top starts out of sight of
				// the fields at its bottom.
				await page.viewport(1280, 400);
				try {
					await providerCard('Okta')
						.getByRole('button', { name: 'Configure', exact: true })
						.click();
					const dialog = page.getByRole('dialog').filter({ hasText: 'Switch to Okta' });
					await dialog.getByLabelText('Client ID', { exact: true }).fill('oidc-client');
					await dialog.getByLabelText('Org URL', { exact: true }).fill('https://example.okta.com');
					await dialog.getByRole('radio', { name: 'Okta API', exact: true }).click();
					await dialog
						.getByLabelText('API Services Client ID', { exact: true })
						.fill('service-client');
					await dialog
						.getByLabelText('API Services Private Key', { exact: true })
						.fill('private-key');
					await dialog.getByRole('button', { name: 'Continue', exact: true }).click();

					const error = dialog.getByRole('alert').filter({ hasText: refusal });
					await expect.element(error).toBeInViewport();
					// The form overflows here, which must not squeeze the error out of its own box.
					const box = error.element();
					expect(box.clientHeight).toBeGreaterThanOrEqual(box.scrollHeight);
					// The dialog shows the refusal, so it is not also raised behind the dialog.
					expect(notifications.items).toHaveLength(0);
					await expect
						.element(dialog.getByLabelText('API Services Client ID', { exact: true }))
						.toHaveValue('service-client');
					await expect
						.element(dialog.getByLabelText('Org URL', { exact: true }))
						.toHaveValue('https://example.okta.com');
				} finally {
					await page.viewport(1280, 720);
				}
			});

			it('asks to discard the staged switch before removing the group data of a staged provider', async () => {
				const localActive: AuthProvider = {
					...googleProvider,
					id: CommonAuthProviderIds.LOCAL,
					name: 'Local',
					configured: true,
					entitlementsMissing: false
				};
				worker.use(
					http.post(`/api/auth-providers/${oktaProvider.id}/reveal`, () =>
						HttpResponse.json(null, { status: 404 })
					),
					http.post(`/api/auth-providers/${oktaProvider.id}/stage`, () =>
						HttpResponse.json(
							{ error: 'Okta still has group data from an earlier configuration' },
							{ status: 409 }
						)
					),
					http.get(`/api/auth-providers/${oktaProvider.id}/residual-group-data`, () =>
						HttpResponse.json({
							groups: [{ id: 'okta/00g000000000000other', name: 'Other' }],
							membershipCount: 1
						})
					)
				);
				await renderIdentityAccessPage({
					authProviders: [localActive, { ...oktaProvider, staged: true }],
					groups: [Group.ADMIN, Group.OWNER]
				});
				await page.getByRole('button', { name: 'Configuration', exact: true }).click();
				await page.getByLabelText('Client ID', { exact: true }).fill('oidc-client');
				await page.getByLabelText('Org URL', { exact: true }).fill('https://example.okta.com');
				await page.getByRole('button', { name: 'Continue', exact: true }).click();

				await expect
					.element(
						page.getByText(/Okta is staged as a replacement\. Discard the staged switch first/)
					)
					.toBeVisible();
				await expect
					.element(page.getByRole('button', { name: 'Remove leftover group data' }))
					.not.toBeInTheDocument();
			});
		});

		describe('SCIM setup of the OneLogin provider', () => {
			it('explains the choice the API credential makes', async () => {
				await renderIdentityAccessPage({
					authProviders: [oneLoginProvider],
					groups: [Group.OWNER, Group.ADMIN]
				});
				await providerCard('OneLogin')
					.getByRole('button', { name: 'Configure', exact: true })
					.click();
				await expect.element(page.getByLabelText('Issuer URL', { exact: true })).toBeVisible();

				const choiceButton = (name: 'SCIM' | 'OneLogin API') =>
					page.getByRole('radio', { name, exact: true });

				await expect.element(choiceButton('SCIM')).toBeChecked();
				await expect
					.element(page.getByText(/OneLogin provisions users and groups through SCIM/))
					.toBeVisible();
				await expect
					.element(page.getByLabelText('API Client ID', { exact: true }))
					.not.toBeInTheDocument();
				await expect
					.element(page.getByLabelText('API Client Secret', { exact: true }))
					.not.toBeInTheDocument();

				// The API base URL is used only for directory synchronization, but it has a default, so it
				// is not one of the credentials that choose it.
				await page
					.getByLabelText('API Base URL', { exact: true })
					.fill('https://api.us.onelogin.com');
				await expect.element(choiceButton('SCIM')).toBeChecked();

				await choiceButton('OneLogin API').click();
				await expect.element(choiceButton('OneLogin API')).toBeChecked();
				await expect
					.element(page.getByText(/Obot fetches each user's groups from OneLogin/))
					.toBeVisible();
				await expect.element(page.getByLabelText('API Client ID', { exact: true })).toBeVisible();
				await expect
					.element(page.getByLabelText('API Client Secret', { exact: true }))
					.toBeVisible();
			});
		});

		describe('SCIM setup of the Microsoft Entra provider', () => {
			let configure = vi.fn<(body: Record<string, string>) => void>();

			beforeEach(() => {
				configure = vi.fn<(body: Record<string, string>) => void>();
				worker.use(
					http.post(
						`/api/auth-providers/${entraSCIMProvider.id}/configure`,
						async ({ request }) => {
							configure((await request.json()) as Record<string, string>);
							return HttpResponse.json(entraSCIMProvider);
						}
					)
				);
			});

			async function openEntraForm(provider: AuthProvider, values?: Record<string, string>) {
				worker.use(
					http.post(`/api/auth-providers/${provider.id}/reveal`, () =>
						values ? HttpResponse.json(values) : HttpResponse.json(null, { status: 404 })
					)
				);
				await renderIdentityAccessPage({
					authProviders: [provider],
					groups: [Group.OWNER, Group.ADMIN]
				});
				const buttonName = provider.configured ? 'Modify' : 'Configure';
				await providerCard('Microsoft Entra')
					.getByRole('button', { name: buttonName, exact: true })
					.click();
				await expect.element(page.getByLabelText('Tenant ID', { exact: true })).toBeVisible();
			}

			function choiceButton(name: 'SCIM' | 'Microsoft Graph') {
				return page.getByRole('radio', { name, exact: true });
			}

			function directoryIntegration() {
				return page.getByRole('dialog').getByText('Directory integration:').locator('..');
			}

			async function fillRequiredFields() {
				const dialog = page.getByRole('dialog');
				await dialog.getByLabelText('Client ID', { exact: true }).fill('entra-client');
				await dialog.getByLabelText('Client Secret', { exact: true }).fill('entra-secret');
				await dialog.getByLabelText('Tenant ID', { exact: true }).fill('tenant');
			}

			async function confirm() {
				await page.getByRole('button', { name: 'Confirm', exact: true }).click();
			}

			it('chooses SCIM by default, which it submits as its choice parameter', async () => {
				await openEntraForm(entraSCIMProvider);

				await expect.element(choiceButton('SCIM')).toBeChecked();
				await expect.element(choiceButton('Microsoft Graph')).not.toBeChecked();
				await expect
					.element(page.getByText(/Microsoft Entra provisions users and groups through SCIM/))
					.toBeVisible();

				await fillRequiredFields();
				await confirm();

				await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
				expect(configure.mock.calls[0][0]).toMatchObject({
					OBOT_ENTRA_AUTH_PROVIDER_CLIENT_ID: 'entra-client',
					OBOT_ENTRA_AUTH_PROVIDER_TENANT_ID: 'tenant',
					OBOT_ENTRA_AUTH_PROVIDER_SCIM: 'true'
				});
			});

			it('omits the choice parameter for Microsoft Graph, whose permissions it names', async () => {
				await openEntraForm(entraSCIMProvider);

				await choiceButton('Microsoft Graph').click();
				await expect.element(choiceButton('Microsoft Graph')).toBeChecked();
				await expect
					.element(page.getByText(/GroupMember\.Read\.All and User\.Read\.All/))
					.toBeVisible();

				await fillRequiredFields();
				await confirm();

				await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
				const body = configure.mock.calls[0][0];
				expect(body).toMatchObject({
					OBOT_ENTRA_AUTH_PROVIDER_CLIENT_ID: 'entra-client'
				});
				expect(body).not.toHaveProperty('OBOT_ENTRA_AUTH_PROVIDER_SCIM');
			});

			it('submits the choice parameter again once SCIM is chosen after Microsoft Graph', async () => {
				await openEntraForm(entraSCIMProvider);

				await choiceButton('Microsoft Graph').click();
				await choiceButton('SCIM').click();
				await expect.element(choiceButton('SCIM')).toBeChecked();

				await fillRequiredFields();
				await confirm();

				await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
				expect(configure.mock.calls[0][0]).toMatchObject({
					OBOT_ENTRA_AUTH_PROVIDER_SCIM: 'true'
				});
			});

			// The stored configuration never holds the choice, so it chose Microsoft Graph.
			it('chooses Microsoft Graph for a stored configuration that is not active', async () => {
				await openEntraForm(entraSCIMProvider, {
					OBOT_ENTRA_AUTH_PROVIDER_CLIENT_ID: 'entra-client',
					OBOT_ENTRA_AUTH_PROVIDER_TENANT_ID: 'tenant',
					OBOT_AUTH_PROVIDER_EMAIL_DOMAINS: '*'
				});

				await expect.element(choiceButton('Microsoft Graph')).toBeChecked();
				await expect.element(choiceButton('SCIM')).not.toBeChecked();
				await expect
					.element(page.getByText(/GroupMember\.Read\.All and User\.Read\.All/))
					.toBeVisible();

				await page
					.getByRole('dialog')
					.getByLabelText('Client Secret', { exact: true })
					.fill('entra-secret');
				await confirm();

				await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
				expect(configure.mock.calls[0][0]).not.toHaveProperty('OBOT_ENTRA_AUTH_PROVIDER_SCIM');
			});

			// Without the stored configuration, the form would offer SCIM to a provider that chose
			// Microsoft Graph, and the server would take a confirmation as choosing SCIM.
			it('does not open the form when its stored configuration cannot be read', async () => {
				notifications.items = [];
				worker.use(
					http.post(`/api/auth-providers/${entraSCIMProvider.id}/reveal`, () =>
						HttpResponse.json({ error: 'unavailable' }, { status: 500 })
					)
				);
				await renderIdentityAccessPage({
					authProviders: [entraSCIMProvider],
					groups: [Group.OWNER, Group.ADMIN]
				});
				await providerCard('Microsoft Entra')
					.getByRole('button', { name: 'Configure', exact: true })
					.click();

				await vi.waitFor(() => expect(notifications.items).toHaveLength(1));
				await expect
					.element(page.getByLabelText('Tenant ID', { exact: true }))
					.not.toBeInTheDocument();
				await expect.element(choiceButton('SCIM')).not.toBeInTheDocument();
				// The error is not for any other test.
				notifications.items = [];
			});

			it('shows Microsoft Graph as made once Microsoft Entra is configured', async () => {
				const configured: AuthProvider = {
					...entraSCIMProvider,
					configured: true,
					// The server lists the choice parameter only for a provider being set up.
					optionalConfigurationParameters: entraProvider.optionalConfigurationParameters
				};
				await openEntraForm(configured, {
					OBOT_ENTRA_AUTH_PROVIDER_CLIENT_ID: 'entra-client',
					OBOT_ENTRA_AUTH_PROVIDER_CLIENT_SECRET: 'entra-secret',
					OBOT_ENTRA_AUTH_PROVIDER_TENANT_ID: 'tenant',
					OBOT_AUTH_PROVIDER_EMAIL_DOMAINS: '*'
				});

				await expect.element(choiceButton('SCIM')).not.toBeInTheDocument();
				await expect.element(choiceButton('Microsoft Graph')).not.toBeInTheDocument();
				await expect
					.element(directoryIntegration().getByText('Microsoft Graph', { exact: true }))
					.toBeVisible();
				await expect
					.element(page.getByText(/An Owner can move Microsoft Entra to SCIM/))
					.toBeVisible();

				await confirm();
				await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
				expect(configure.mock.calls[0][0]).not.toHaveProperty('OBOT_ENTRA_AUTH_PROVIDER_SCIM');
			});

			// SCIM is chosen, so the form never sends the choice parameter, which the server would drop.
			it('shows SCIM as made once Microsoft Entra has a SCIM connection', async () => {
				const connected: AuthProvider = {
					...entraSCIMProvider,
					configured: true,
					scimState: 'connected',
					optionalConfigurationParameters: entraProvider.optionalConfigurationParameters,
					scim: {
						...entraSCIMProvider.scim!,
						connectionIssuer: 'tenant'
					}
				};
				await openEntraForm(connected, {
					OBOT_ENTRA_AUTH_PROVIDER_CLIENT_ID: 'entra-client',
					OBOT_ENTRA_AUTH_PROVIDER_CLIENT_SECRET: 'entra-secret',
					OBOT_ENTRA_AUTH_PROVIDER_TENANT_ID: 'tenant',
					OBOT_AUTH_PROVIDER_EMAIL_DOMAINS: '*'
				});

				await expect.element(choiceButton('SCIM')).not.toBeInTheDocument();
				await expect
					.element(directoryIntegration().getByText('SCIM', { exact: true }))
					.toBeVisible();
				await expect
					.element(page.getByText(/Its SCIM token, provisioning status, and enforcement/))
					.toBeVisible();

				await confirm();
				await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
				expect(configure.mock.calls[0][0]).not.toHaveProperty('OBOT_ENTRA_AUTH_PROVIDER_SCIM');
			});

			it('warns about another tenant when the tenant ID of a SCIM connection changes', async () => {
				await openEntraForm(
					{
						...entraSCIMProvider,
						configured: true,
						scimState: 'connected',
						optionalConfigurationParameters: entraProvider.optionalConfigurationParameters,
						scim: {
							...entraSCIMProvider.scim!,
							connectionIssuer: 'tenant'
						}
					},
					{
						OBOT_ENTRA_AUTH_PROVIDER_CLIENT_ID: 'entra-client',
						OBOT_ENTRA_AUTH_PROVIDER_TENANT_ID: 'tenant'
					}
				);

				await expect
					.element(page.getByText(/belong to the Microsoft Entra tenant/))
					.not.toBeInTheDocument();
				await page.getByLabelText('Tenant ID', { exact: true }).fill('other-tenant');
				await expect
					.element(
						page.getByText(/belong to the Microsoft Entra tenant they were provisioned from/)
					)
					.toBeVisible();
				await expect.element(page.getByText(/Don't change the tenant ID/)).toBeVisible();
				await expect.element(page.getByText(/custom domain/)).not.toBeInTheDocument();
			});
		});

		describe('configure auth provider', () => {
			it('bootstrap user sees owner handoff dialog after configuring', async () => {
				const { configureAuthProvider } = mockConfigureFlow([googleConfigured]);
				await renderIdentityAccessPage({ authProviders: [googleProvider], bootstrap: true });

				await expect
					.element(page.getByRole('button', { name: 'Auth Providers', exact: true }))
					.toBeVisible();
				await configureGoogleProvider();

				await vi.waitFor(() => {
					expect(configureAuthProvider).toHaveBeenCalledOnce();
				});

				await expect
					.element(page.getByRole('dialog').getByText('Next Step: Owner Setup', { exact: true }))
					.toBeVisible();
				await expect
					.element(page.getByRole('dialog').getByRole('link', { name: /Continue with Google/ }))
					.toBeVisible();
				await expect
					.element(page.getByRole('dialog').getByRole('link', { name: /Continue with Google/ }))
					.toHaveAttribute('href', initiateTempLoginResponse.redirectUrl);
			});

			it('non-bootstrap user does not see handoff and provider shows as configured', async () => {
				const { configureAuthProvider } = mockConfigureFlow([googleConfigured]);
				await renderIdentityAccessPage({ authProviders: [googleProvider], bootstrap: false });

				await configureGoogleProvider();

				await vi.waitFor(() => {
					expect(configureAuthProvider).toHaveBeenCalledOnce();
				});

				await expect
					.element(page.getByRole('dialog').filter({ hasText: 'Next Step: Owner Setup' }))
					.not.toBeInTheDocument();

				await expect
					.element(providerCard('Google').getByText('Configured', { exact: true }))
					.toBeVisible();
				await expect
					.element(providerCard('Google').getByRole('button', { name: 'Modify', exact: true }))
					.toBeVisible();
			});

			it('bootstrap local setup shows owner setup dialog', async () => {
				const { initiateTempLogin } = mockLocalOnboarding();
				await renderIdentityAccessPage({
					authProviders: [localProvider],
					bootstrap: true,
					provider: CommonAuthProviderIds.LOCAL
				});

				await createInitialLocalUser();

				await vi.waitFor(() => {
					expect(initiateTempLogin).toHaveBeenCalledOnce();
				});
				await expect
					.element(page.getByRole('dialog').getByText('Next Step: Owner Setup', { exact: true }))
					.toBeVisible();
				await expect
					.element(
						page.getByRole('dialog').getByRole('link', { name: /Sign in as ada@example.com/ })
					)
					.toHaveAttribute('href', initiateTempLoginResponse.redirectUrl);
			});
		});

		describe('license required auth provider', () => {
			it('offers Obot Community signup in the license dialog on Configure', async () => {
				await renderIdentityAccessPage({ authProviders: [entraProvider] });

				await expect
					.element(
						providerCard('Microsoft Entra').getByText('Registration Required', { exact: true })
					)
					.toBeVisible();

				await providerCard('Microsoft Entra')
					.getByRole('button', { name: 'Configure', exact: true })
					.click();

				const signup = page.getByRole('dialog').filter({ hasText: 'Get Access Now!' });
				await expect
					.element(signup.getByRole('heading', { name: 'Microsoft Entra', exact: true }))
					.toBeVisible();
				await expect
					.element(signup.getByRole('heading', { name: 'Get Access Now!', exact: true }))
					.toBeVisible();
				await expect
					.element(
						signup.getByText(
							/Register to get free access to all additional providers supported by Obot/,
							{
								exact: false
							}
						)
					)
					.toBeVisible();
				await expect.element(signup.getByLabelText('Name', { exact: true })).toBeVisible();
				await expect.element(signup.getByLabelText('Email', { exact: true })).toBeVisible();
				await expect.element(signup.getByLabelText('Company', { exact: false })).toBeVisible();
				await expect
					.element(signup.getByRole('button', { name: 'Register', exact: true }))
					.toBeVisible();
				await expect
					.element(page.getByText('Set Up Microsoft Entra', { exact: true }))
					.not.toBeInTheDocument();
			});
		});

		describe('staged provider switch', () => {
			// Entra requires a license, and that state takes over the card, so the provider being switched
			// to has to be one that does not.
			const localConfigured: AuthProvider = {
				...googleProvider,
				id: CommonAuthProviderIds.LOCAL,
				name: 'Local',
				configured: true,
				entitlementsMissing: false
			};
			const stagedGoogle: AuthProvider = {
				...googleProvider,
				staged: true,
				entitlementsMissing: false
			};
			const verifiedGoogle: AuthProvider = { ...stagedGoogle, verifiedEmail: 'owner@example.com' };

			// Switching is an owner operation, so every case below renders as one.
			const renderAsOwner = (authProviders: AuthProvider[], currentAuthProvider?: string) =>
				renderIdentityAccessPage({
					authProviders,
					groups: [Group.ADMIN, Group.OWNER],
					currentAuthProvider
				});

			// Deconfiguring the provider serving logins is refused by the server, since it would leave
			// nobody able to sign in, so the card must not offer it either.
			it('does not offer to deconfigure the provider that is serving logins', async () => {
				await renderAsOwner([localConfigured, stagedGoogle]);

				await expect
					.element(providerCard('Local').getByRole('button', { name: 'Modify', exact: true }))
					.toBeVisible();
				await expect.element(providerCard('Local').getByRole('button')).toHaveLength(1);
			});

			it('marks which provider is staged on its card and offers to resume the switch', async () => {
				await renderAsOwner([localConfigured, stagedGoogle]);

				await expect
					.element(providerCard('Google').getByText('Staged', { exact: true }))
					.toBeVisible();
				await expect
					.element(
						providerCard('Google').getByRole('button', { name: 'Resume switch', exact: true })
					)
					.toBeVisible();
			});

			it('asks for a sign-in before offering to complete the switch', async () => {
				await renderAsOwner([localConfigured, stagedGoogle]);

				await expect.element(page.getByText(/becomes the owner of Obot/)).toBeVisible();
				await expect
					.element(page.getByRole('button', { name: /^Sign in with/, exact: false }))
					.toBeVisible();
				await expect
					.element(page.getByRole('button', { name: 'Discard staged switch', exact: true }))
					.toBeVisible();
				// Completing the switch is not reachable until a sign-in has been recorded.
				await expect
					.element(page.getByRole('button', { name: /^Switch to/, exact: false }))
					.not.toBeInTheDocument();
			});

			it('returns to the configuration form from the sign-in step', async () => {
				await renderAsOwner([localConfigured, stagedGoogle]);

				await page.getByRole('button', { name: 'Configuration', exact: true }).click();

				await expect.element(page.getByText('Required Configuration')).toBeVisible();
			});

			it('opens on the switch step once the server reports a verified identity', async () => {
				// Verification is read back from the provider's status rather than from the URL, so the
				// dialog resumes on this step after the redirect, a refresh, or in another tab -- and opens
				// on its own, because the redirect lands here with the switch one click from done.
				await renderAsOwner([localConfigured, verifiedGoogle]);

				await expect.element(page.getByText('owner@example.com', { exact: true })).toBeVisible();
				await expect
					.element(page.getByRole('button', { name: /^Switch to/, exact: false }))
					.toBeVisible();
			});

			it('locks the configuration once an account is verified', async () => {
				await renderAsOwner([localConfigured, verifiedGoogle]);

				await expect
					.element(page.getByRole('button', { name: 'Configuration', exact: true }))
					.not.toBeInTheDocument();

				await page.getByRole('button', { name: 'Sign in', exact: true }).click();
				await expect.element(page.getByText(/becomes the owner of Obot/)).toBeVisible();
				await expect
					.element(page.getByRole('button', { name: 'Configuration', exact: true }))
					.not.toBeInTheDocument();
			});

			it('reloads after discarding from the verified account, which ends its session', async () => {
				worker.use(
					http.delete(`/api/auth-providers/${googleProvider.id}/stage`, () => HttpResponse.json({}))
				);
				await renderAsOwner([localConfigured, verifiedGoogle], verifiedGoogle.id);

				await page.getByRole('button', { name: 'Discard staged switch', exact: true }).click();
				await page.getByRole('button', { name: 'Discard switch', exact: true }).click();

				await vi.waitFor(() => expect(navigation.reloadPage).toHaveBeenCalledOnce());
			});

			it('does not reload after discarding from the outgoing provider', async () => {
				worker.use(
					http.delete(`/api/auth-providers/${googleProvider.id}/stage`, () =>
						HttpResponse.json({})
					),
					http.get('/api/auth-providers', () => HttpResponse.json({ items: [localConfigured] }))
				);
				const sharedEmail: AuthProvider = {
					...stagedGoogle,
					verifiedEmail: getProfileResponse.email
				};
				await renderAsOwner([localConfigured, sharedEmail], localConfigured.id);

				await page.getByRole('button', { name: 'Discard staged switch', exact: true }).click();
				await page.getByRole('button', { name: 'Discard switch', exact: true }).click();

				await expect
					.element(page.getByRole('button', { name: 'Discard staged switch', exact: true }))
					.not.toBeInTheDocument();
				expect(navigation.reloadPage).not.toHaveBeenCalled();
			});

			it('asks for confirmation before completing the switch', async () => {
				await renderAsOwner([localConfigured, verifiedGoogle]);

				await page.getByRole('button', { name: /^Switch to/, exact: false }).click();

				await expect.element(page.getByText(/Switch to Google\?/)).toBeVisible();
			});

			// Local manages its users in its own dialog, which stands in for the first step of a switch.
			// Resuming a staged Local has to reach the sign-in that proves it rather than reopening that
			// dialog, or switching back to Local stages settings and then stops with nowhere to go.
			it('resumes a staged Local provider at the sign-in step', async () => {
				const googleActive: AuthProvider = {
					...googleProvider,
					configured: true,
					entitlementsMissing: false
				};
				const stagedLocal: AuthProvider = {
					...googleProvider,
					id: CommonAuthProviderIds.LOCAL,
					name: 'Local',
					configured: false,
					staged: true,
					entitlementsMissing: false
				};

				await renderAsOwner([googleActive, stagedLocal]);

				await expect.element(page.getByText(/becomes the owner of Obot/)).toBeVisible();
				await expect
					.element(page.getByRole('button', { name: /^Sign in with/, exact: false }))
					.toBeVisible();
			});

			it('reopens a staged switch', async () => {
				await renderAsOwner([localConfigured, stagedGoogle]);

				await expect
					.element(providerCard('Google').getByText('Staged', { exact: true }))
					.toBeVisible();
				await expect.element(page.getByText(/becomes the owner of Obot/)).toBeVisible();
			});

			it('does not offer an administrator the switch', async () => {
				await renderIdentityAccessPage({ authProviders: [localConfigured, stagedGoogle] });

				await expect
					.element(
						providerCard('Google').getByRole('button', { name: 'Resume switch', exact: true })
					)
					.toBeDisabled();
				await expect.element(page.getByText(/becomes the owner of Obot/)).not.toBeInTheDocument();
			});

			it('warns that users will not transfer before completing the switch', async () => {
				await renderAsOwner([localConfigured, verifiedGoogle]);

				// The switch confirmation has to spell out both consequences, not just the sign-out.
				const warning = page.getByText(
					'Google becomes the only way to sign in, and Local sessions end. Its users and their work will not transfer.',
					{ exact: true }
				);
				await expect.element(warning).toBeVisible();
			});

			it("says that switching deletes the outgoing provider's SCIM data, and how SCIM starts for the incoming one", async () => {
				await renderAsOwner([
					{ ...localConfigured, scimState: 'enforced' },
					{ ...verifiedGoogle, scimState: 'connected' }
				]);

				await page.getByRole('button', { name: /^Switch to/, exact: false }).click();

				await expect
					.element(page.getByText(/Switching deletes Local's SCIM connection/))
					.toBeVisible();
				await expect
					.element(
						page.getByText(
							/Users that SCIM disabled stay disabled until an administrator enables them/
						)
					)
					.toBeVisible();
				await expect
					.element(page.getByText(/Using SCIM with Local again starts over/))
					.toBeVisible();
				await expect
					.element(
						page.getByText(/After the switch, generate its SCIM token and enter it in Google/)
					)
					.toBeVisible();
			});

			it('says nothing about SCIM when neither provider provisions through it', async () => {
				await renderAsOwner([localConfigured, verifiedGoogle]);

				await page.getByRole('button', { name: /^Switch to/, exact: false }).click();

				await expect.element(page.getByText(/Switch to Google\?/)).toBeVisible();
				await expect
					.element(page.getByText(/SCIM connection|provisions users and groups through SCIM/))
					.not.toBeInTheDocument();
			});

			it('links to the SCIM tab once a switch to a provider that provisions through SCIM completes', async () => {
				const activate = vi.fn();
				worker.use(
					http.post(`/api/auth-providers/${googleProvider.id}/activate`, () => {
						activate();
						return new HttpResponse(null, { status: 204 });
					}),
					http.get('/api/auth-providers', () =>
						HttpResponse.json({
							items: [
								{ ...localConfigured, configured: false },
								{ ...googleConfigured, scimState: 'connected' }
							]
						})
					)
				);
				await renderAsOwner([localConfigured, { ...verifiedGoogle, scimState: 'connected' }]);

				await page.getByRole('button', { name: /^Switch to/, exact: false }).click();
				await page.getByRole('button', { name: 'Switch to Google', exact: true }).last().click();

				await vi.waitFor(() => expect(activate).toHaveBeenCalledOnce());
				await expect
					.element(
						page.getByText(
							/Google now serves sign-ins, and provisions users and groups through SCIM\. Finish setting it up on Auth Providers → SCIM: generate the token and enter it in Google\./
						)
					)
					.toBeVisible();
				const link = page.getByRole('link', { name: 'Go to SCIM', exact: true });
				await expect.element(link).toBeVisible();
				await expect
					.element(link)
					.toHaveAttribute('href', '/identity-access?view=auth-providers&subview=scim');
			});
		});
	});
});

describe('Identity & Access during a support recovery session', () => {
	it('shows only the auth providers, without the SCIM sub-tab', async () => {
		await renderIdentityAccessPage({ groups: [Group.USER], recovery: true });

		await expect.element(page.getByRole('heading', { name: 'Google' })).toBeVisible();
		await expect
			.element(page.getByRole('button', { name: 'Users', exact: true }))
			.not.toBeInTheDocument();
		await expect
			.element(page.getByRole('button', { name: 'Agents', exact: true }))
			.not.toBeInTheDocument();
		await expect
			.element(page.getByRole('navigation', { name: 'Auth Providers' }))
			.not.toBeInTheDocument();
	});
});

describe('auth providers during a support recovery session', () => {
	const googleActive: AuthProvider = {
		...googleProvider,
		configured: true,
		entitlementsMissing: false,
		missingConfigurationParameters: []
	};
	const localActive: AuthProvider = {
		...googleProvider,
		id: CommonAuthProviderIds.LOCAL,
		name: 'Local',
		configured: true,
		entitlementsMissing: false,
		requiredConfigurationParameters: [],
		optionalConfigurationParameters: []
	};
	const localUnconfigured: AuthProvider = { ...localActive, configured: false };
	const stagedGoogle: AuthProvider = {
		...googleProvider,
		staged: true,
		entitlementsMissing: false
	};

	beforeEach(() => {
		worker.use(
			http.get(
				'/api/auth-providers/:id/configuration',
				() => new HttpResponse(null, { status: 404 })
			)
		);
	});

	const renderRecovery = (authProviders: AuthProvider[]) =>
		renderIdentityAccessPage({ authProviders, groups: [Group.USER], recovery: true });

	it('edits the serving provider from its stored settings, never revealing secrets', async () => {
		let revealed = 0;
		const configure = vi.fn(() => new HttpResponse(null, { status: 204 }));
		worker.use(
			http.post(`/api/auth-providers/${googleActive.id}/reveal`, () => {
				revealed++;
				return HttpResponse.json({});
			}),
			http.get(`/api/auth-providers/${googleActive.id}/configuration`, () =>
				HttpResponse.json({
					OBOT_GOOGLE_AUTH_PROVIDER_CLIENT_ID: 'saved-client-id',
					OBOT_AUTH_PROVIDER_EMAIL_DOMAINS: '*'
				})
			),
			http.post(`/api/auth-providers/${googleActive.id}/configure`, configure),
			http.get('/api/auth-providers', () => HttpResponse.json({ items: [googleActive] }))
		);
		await renderRecovery([googleActive]);

		await providerCard('Google').getByRole('button', { name: 'Modify', exact: true }).click();
		const dialog = page.getByRole('dialog');
		await expect.element(dialog.getByText(/can't show stored secrets/)).toBeVisible();
		const clientID = dialog.getByLabelText('Client ID', { exact: true });
		await expect.element(clientID).toHaveValue('saved-client-id');
		await expect.element(clientID).not.toBeDisabled();
		await expect.element(dialog.getByLabelText('Client Secret', { exact: true })).toHaveValue('');
		expect(revealed).toBe(0);

		await dialog.getByLabelText('Client Secret', { exact: true }).fill('new-secret');
		await dialog.getByRole('button', { name: /^(Save|Confirm)$/ }).click();
		await vi.waitFor(() => expect(configure).toHaveBeenCalledOnce());
		expect(revealed).toBe(0);
		await expect.element(page.getByText(/Deconfigure/)).not.toBeInTheDocument();
	});

	it('resumes a staged switch as an owner would', async () => {
		await renderRecovery([localActive, stagedGoogle]);

		await expect.element(page.getByText(/becomes the owner of Obot/)).toBeVisible();
		await expect
			.element(page.getByRole('button', { name: /^Sign in with/, exact: false }))
			.toBeVisible();
		await expect
			.element(page.getByRole('button', { name: 'Discard staged switch', exact: true }))
			.toBeVisible();
	});

	it('completes a staged switch', async () => {
		const activate = vi.fn(() => new HttpResponse(null, { status: 204 }));
		worker.use(
			http.post(`/api/auth-providers/${stagedGoogle.id}/activate`, activate),
			http.get('/api/auth-providers', () =>
				HttpResponse.json({ items: [{ ...stagedGoogle, staged: false, configured: true }] })
			)
		);
		await renderRecovery([localActive, { ...stagedGoogle, verifiedEmail: 'verifier@example.com' }]);

		await page.getByRole('button', { name: 'Switch to Google', exact: true }).click();
		await expect.element(page.getByText(/Switch to Google\?/)).toBeVisible();
		await page.getByRole('button', { name: 'Switch to Google', exact: true }).click();

		await vi.waitFor(() => expect(activate).toHaveBeenCalledOnce());
	});

	it('discards a staged switch', async () => {
		const unstage = vi.fn(() => new HttpResponse(null, { status: 204 }));
		worker.use(
			http.delete(`/api/auth-providers/${stagedGoogle.id}/stage`, unstage),
			http.get('/api/auth-providers', () =>
				HttpResponse.json({ items: [localActive, googleProvider] })
			)
		);
		await renderRecovery([localActive, stagedGoogle]);

		await page.getByRole('button', { name: 'Discard staged switch', exact: true }).click();
		await page.getByRole('button', { name: 'Discard switch', exact: true }).click();

		await vi.waitFor(() => expect(unstage).toHaveBeenCalledOnce());
	});

	it('leaves out the SCIM controls of a provider that SCIM manages', async () => {
		const oktaActive: AuthProvider = {
			...oktaProvider,
			configured: true,
			scimState: 'connected',
			optionalConfigurationParameters: []
		};
		worker.use(
			http.get(`/api/auth-providers/${oktaActive.id}/configuration`, () =>
				HttpResponse.json({
					OBOT_OKTA_AUTH_PROVIDER_CLIENT_ID: 'oidc-client',
					OBOT_OKTA_AUTH_PROVIDER_ISSUER_URL: 'https://example.okta.com'
				})
			)
		);
		await renderRecovery([oktaActive]);

		await providerCard('Okta').getByRole('button', { name: 'Modify', exact: true }).click();
		await expect.element(page.getByLabelText('Org URL', { exact: true })).toBeVisible();
		await expect
			.element(page.getByRole('link', { name: 'Go to SCIM', exact: true }))
			.not.toBeInTheDocument();
		await expect
			.element(page.getByRole('button', { name: 'Deconfigure', exact: true }))
			.not.toBeInTheDocument();
	});

	it('does not offer Local as a switch target', async () => {
		await renderRecovery([googleActive, localUnconfigured]);

		await expect
			.element(providerCard('Local').getByRole('button', { name: /Configure/ }))
			.toBeDisabled();
		await expect
			.element(page.getByRole('button', { name: "Reset a Local account's password" }))
			.not.toBeInTheDocument();
	});

	it('edits Local in place without its user management', async () => {
		worker.use(
			http.get(`/api/auth-providers/${localActive.id}/configuration`, () =>
				HttpResponse.json({ OBOT_AUTH_PROVIDER_EMAIL_DOMAINS: '*' })
			)
		);
		await renderRecovery([localActive]);

		await providerCard('Local').getByRole('button', { name: 'Modify', exact: true }).click();
		const dialog = page.getByRole('dialog').filter({ hasText: 'Set Up Local' });
		await expect.element(dialog.getByText('Allowed Email Domains', { exact: true })).toBeVisible();
		await expect.element(dialog.getByText(/Need to add another user/)).not.toBeInTheDocument();
	});

	it("resets a Local account's password, always forcing a change", async () => {
		let body: unknown;
		worker.use(
			http.get('/api/local-auth/users', () =>
				HttpResponse.json({
					items: [{ id: '3', email: 'owner@example.com', requirePasswordChange: false }]
				})
			),
			http.post('/api/local-auth/users/3/password', async ({ request }) => {
				body = await request.json();
				return new HttpResponse(null, { status: 204 });
			})
		);
		await renderRecovery([localActive]);

		await page.getByRole('button', { name: "Reset a Local account's password" }).click();
		await page.getByRole('button', { name: 'Reset password', exact: true }).click();
		// SensitiveInput has no accessible name of its own.
		await page.getByCSS('#users-reset-password').fill('a-new-local-password');
		await expect
			.element(page.getByText('Require the user to change this password at next sign-in'))
			.not.toBeInTheDocument();
		await page.getByRole('button', { name: 'Save', exact: true }).click();

		await vi.waitFor(() =>
			expect(body).toMatchObject({
				password: 'a-new-local-password',
				requirePasswordChange: true
			})
		);
	});
});

describe('support recovery opt-out', () => {
	const googleActive: AuthProvider = {
		...googleProvider,
		configured: true,
		entitlementsMissing: false
	};

	it('lets an Owner turn support recovery off', async () => {
		let body: unknown;
		worker.use(
			http.get('/api/recovery/settings', () => HttpResponse.json({ enabled: true })),
			http.put('/api/recovery/settings', async ({ request }) => {
				body = await request.json();
				return HttpResponse.json({ enabled: false });
			})
		);
		await renderIdentityAccessPage({
			authProviders: [googleActive],
			groups: [Group.OWNER, Group.ADMIN]
		});
		version.initialize({ ...version.current, supportRecovery: true });

		const toggle = page.getByRole('switch', { name: 'Allow Obot support to recover access' });
		await expect.element(toggle).toBeChecked();
		await toggle.click();
		await vi.waitFor(() => expect(body).toEqual({ enabled: false }));
		await expect.element(toggle).not.toBeChecked();
	});

	it('reports a failed change and shows the setting unchanged', async () => {
		worker.use(
			http.get('/api/recovery/settings', () => HttpResponse.json({ enabled: true })),
			http.put('/api/recovery/settings', () => new HttpResponse('boom', { status: 500 }))
		);
		await renderIdentityAccessPage({
			authProviders: [googleActive],
			groups: [Group.OWNER, Group.ADMIN]
		});
		version.initialize({ ...version.current, supportRecovery: true });

		const toggle = page.getByRole('switch', { name: 'Allow Obot support to recover access' });
		await toggle.click();

		await vi.waitFor(() =>
			expect(notifications.items.some((item) => item.kind === 'error')).toBe(true)
		);
		await expect.element(toggle).toBeChecked();
		notifications.items.splice(0);
	});

	it('does not show an Admin the toggle', async () => {
		const settings = vi.fn(() => HttpResponse.json({ enabled: true }));
		worker.use(http.get('/api/recovery/settings', settings));
		await renderIdentityAccessPage({ authProviders: [googleActive], groups: [Group.ADMIN] });
		version.initialize({ ...version.current, supportRecovery: true });

		await expect.element(page.getByRole('heading', { name: 'Google' })).toBeVisible();
		await expect
			.element(page.getByRole('switch', { name: 'Allow Obot support to recover access' }))
			.not.toBeInTheDocument();
		expect(settings).not.toHaveBeenCalled();
	});
});
