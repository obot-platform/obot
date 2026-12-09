import { page as appPage } from '$app/state';
import { COMMUNITY_SIGNUP_BANNER_COPY, RECOVERY_AUTH_PROVIDER } from '$lib/constants';
import * as navigation from '$lib/navigation';
import { Group } from '$lib/services';
import type { AuthProvider, License, RecoveryNotice } from '$lib/services/admin/types';
import type { Profile, Version } from '$lib/services/user/types';
import {
	defaultModelAliases,
	license as licenseStore,
	profile,
	responsive,
	userDeviceSettings,
	version
} from '$lib/stores';
import { adminConfigStore } from '$lib/stores/adminConfig.svelte';
import recoveryNotice from '$lib/stores/recoveryNotice.svelte';
import { getLicenseResponse, getProfileResponse, getVersionResponse } from '../../tests/mocks/data';
import { worker } from '../../tests/mocks/worker';
import Layout from './Layout.svelte';
import { http, HttpResponse } from 'msw';
import { createRawSnippet, tick } from 'svelte';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

vi.mock(import('$lib/navigation'), { spy: true });

const children = createRawSnippet(() => ({ render: () => '<div></div>' }));

const sharedLinks = ['/vmcps', '/skills', '/models', '/audit-logs', '/usage', '/identity-access'];

const adminOnlyLinks = ['/inventory', '/admin/platform'];

function createProfile(groups: string[]): Profile {
	return {
		...getProfileResponse,
		groups,
		iconURL: '',
		loaded: true,
		hasAdminAccess: () => groups.includes(Group.ADMIN) || groups.includes(Group.AUDITOR),
		isAdmin: () => groups.includes(Group.ADMIN),
		isAdminReadonly: () => !groups.includes(Group.ADMIN) && groups.includes(Group.AUDITOR),
		isBootstrapUser: () => false
	};
}

async function renderLayout(
	groups: string[] = [],
	versionOverrides: Partial<Version> = {},
	licenseOverrides: Partial<License> = {},
	profileOverrides: Partial<Profile> = {}
) {
	userDeviceSettings.setShowAllGuides(false);
	profile.initialize({
		...createProfile(groups),
		...profileOverrides
	});
	version.initialize({
		...getVersionResponse,
		engine: 'docker',
		...versionOverrides
	});
	licenseStore.initialize({
		...getLicenseResponse,
		...licenseOverrides
	});
	await defaultModelAliases.initialize([]);

	return render(Layout, { children });
}

async function clickButton(id: string) {
	const locator = page.getByCSS(`#${id}`);
	await expect.element(locator).toBeInTheDocument();
	// Native DOM click: Playwright actionability fails on driver.js overlays / off-viewport sidebar.
	const el = await locator.element();
	if (!(el instanceof HTMLElement)) {
		throw new Error(`Expected #${id} to be an HTMLElement`);
	}
	el.click();
	await tick();
}

async function expandSection(id: string, expectedHref: string) {
	const link = page.getByCSS(`a.sidebar-link[href="${expectedHref}"]`);
	if ((await link.elements()).length === 0) {
		await clickButton(`sidebar-collapse-${id}`);
	}
}

async function expectLink(href: string) {
	await expect.element(page.getByCSS(`a.sidebar-link[href="${href}"]`)).toBeInTheDocument();
}

async function expectNoLink(href: string) {
	await expect.element(page.getByCSS(`a.sidebar-link[href="${href}"]`)).not.toBeInTheDocument();
}

async function expectSharedNavigation() {
	await expandSection('ai-resources', '/vmcps');
	await expandSection('operations', '/audit-logs');

	for (const href of sharedLinks) {
		await expectLink(href);
	}
}

async function expectAdminOnlyNavigation() {
	await expandSection('operations', '/inventory');

	for (const href of adminOnlyLinks) {
		await expectLink(href);
	}
}

async function expectNoAdminOnlyNavigation() {
	for (const href of adminOnlyLinks) {
		await expectNoLink(href);
	}
}

describe('Layout.svelte', () => {
	it('gives all users access to shared sidebar navigation', async () => {
		await renderLayout();
		await expectSharedNavigation();
		await expectNoLink('/dashboard');
		await expectNoLink('/hosted-agents');
		await expectNoAdminOnlyNavigation();
	});

	describe('LLM gateway navigation', () => {
		it('names the models page LLM Gateway without a beta badge', async () => {
			await renderLayout([Group.ADMIN]);
			await expandSection('ai-resources', '/models');
			const link = page.getByCSS('a.sidebar-link[href="/models"]');
			await expect.element(link).toHaveTextContent('LLM Gateway');
			await expect.element(link).not.toHaveTextContent('Beta');
		});
	});

	describe('message policy navigation', () => {
		it('is replaced by guardrails', async () => {
			await renderLayout([Group.ADMIN]);

			await expandSection('ai-resources', '/models');
			await expandSection('operations', '/audit-logs');
			await expectNoLink('/admin/message-policies');
			await expectNoLink('/admin/policy-violations');
		});
	});

	describe('guardrails navigation', () => {
		it('has no Guardrails entry; guardrails are on the LLM Gateway and MCP Servers tabs', async () => {
			await renderLayout([Group.ADMIN]);
			await expandSection('ai-resources', '/models');
			await expectNoLink('/guardrails');
		});

		it('no longer has a separate LLM Gateway section', async () => {
			await renderLayout([Group.ADMIN]);
			await expect.element(page.getByCSS('#sidebar-collapse-llm-gateway')).not.toBeInTheDocument();
			for (const href of [
				'/llm-gateway/overview',
				'/llm-gateway/providers',
				'/llm-gateway/budgets',
				'/llm-gateway/guardrails',
				'/llm-gateway/routing',
				'/llm-gateway/logs',
				'/llm-gateway/settings'
			]) {
				await expectNoLink(href);
			}
		});
	});

	describe('based on user role', () => {
		describe('when the user is an administrator', () => {
			it('shows administrator-only navigation', async () => {
				await renderLayout([Group.ADMIN]);
				await expectSharedNavigation();
				await expectLink('/dashboard');
				await expectAdminOnlyNavigation();
				await expectNoLink('/admin/product-analytics');
			});
		});

		describe('when the user is a power user', () => {
			it('does not show administrator-only navigation', async () => {
				await renderLayout([Group.POWERUSER]);
				await expectSharedNavigation();
				await expectLink('/dashboard');
				await expectLink('/mcp-servers');
				await expectNoAdminOnlyNavigation();
			});
		});

		describe('when the user is a power user plus', () => {
			it('does not show administrator-only navigation', async () => {
				await renderLayout([Group.POWERUSER, Group.POWERUSER_PLUS]);
				await expectSharedNavigation();
				await expectLink('/dashboard');
				await expectLink('/mcp-servers');
				await expectNoAdminOnlyNavigation();
			});
		});

		describe('when the user is a basic user', () => {
			it('hides MCP Servers and does not show administrator-only navigation', async () => {
				await renderLayout([Group.USER]);
				await expectSharedNavigation();
				await expectNoLink('/dashboard');
				await expectNoLink('/mcp-servers');
				await expectNoAdminOnlyNavigation();
			});
		});

		describe('when the user is a basic user and auditor', () => {
			it('shows the administrator navigation available to auditors', async () => {
				await renderLayout([Group.USER, Group.AUDITOR]);
				await expectSharedNavigation();
				await expectLink('/dashboard');
				await expectAdminOnlyNavigation();
				await expectNoLink('/admin/product-analytics');
			});
		});
	});

	describe('during a support recovery session', () => {
		const recoveryUser: Partial<Profile> = {
			email: 'owner@example.com',
			currentAuthProvider: RECOVERY_AUTH_PROVIDER,
			isRecoveryUser: () => true
		};

		it('shows the session banner first and hides the sidebar', async () => {
			await renderLayout(
				[Group.USER],
				{
					billingEnabled: true,
					licenseEntitlementViolations: [{ type: 'memoryLimit', namespace: '', name: '' }]
				},
				{},
				recoveryUser
			);

			await expect
				.element(page.getByText(/Signed in for support recovery as owner@example\.com/))
				.toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Finish recovery', exact: true }))
				.toBeVisible();
			await expect
				.element(page.getByText(/This environment is over its plan/))
				.not.toBeInTheDocument();
			await expectNoLink('/identity-access');
		});

		it('has no profile menu', async () => {
			await renderLayout([Group.USER], {}, {}, recoveryUser);

			await expect
				.element(page.getByRole('button', { name: 'Finish recovery', exact: true }))
				.toBeVisible();
			await expect.element(page.getByCSS('#btn-navbar-profile')).not.toBeInTheDocument();
		});

		it('keeps the profile menu outside of recovery', async () => {
			await renderLayout([Group.USER]);

			await expect.element(page.getByCSS('#btn-navbar-profile')).toBeInTheDocument();
		});

		it('ends the recovery session, then signs out, on Finish recovery', async () => {
			const signOut = vi.fn(() => new HttpResponse(null, { status: 204 }));
			worker.use(http.post('/api/recovery/sign-out', signOut));
			vi.mocked(navigation.navigateTo).mockImplementation(() => {});
			await renderLayout([Group.USER], {}, {}, recoveryUser);

			await page.getByRole('button', { name: 'Finish recovery', exact: true }).click();

			await vi.waitFor(() =>
				expect(navigation.navigateTo).toHaveBeenCalledWith('/oauth2/sign_out?rd=/')
			);
			expect(signOut).toHaveBeenCalledOnce();
		});

		it('stays on the page when ending the recovery session fails', async () => {
			const signOut = vi.fn(() => new HttpResponse('boom', { status: 500 }));
			worker.use(http.post('/api/recovery/sign-out', signOut));
			vi.mocked(navigation.navigateTo)
				.mockClear()
				.mockImplementation(() => {});
			await renderLayout([Group.USER], {}, {}, recoveryUser);

			await page.getByRole('button', { name: 'Finish recovery', exact: true }).click();

			await vi.waitFor(() => expect(signOut).toHaveBeenCalledOnce());
			await tick();
			expect(navigation.navigateTo).not.toHaveBeenCalled();
		});
	});

	describe('support recovery notice', () => {
		async function withNoticeSpy(
			fn: (initializeNotice: ReturnType<typeof vi.spyOn>) => Promise<void>
		) {
			worker.use(http.get('/api/recovery/notice', () => HttpResponse.json({})));
			// The store fetches once per page load, so watch the request for it rather than the fetch.
			const initializeNotice = vi.spyOn(recoveryNotice, 'initialize');
			try {
				await fn(initializeNotice);
			} finally {
				initializeNotice.mockRestore();
			}
		}

		it("isn't fetched while support recovery is off", () =>
			withNoticeSpy(async (initializeNotice) => {
				await renderLayout([Group.OWNER, Group.ADMIN], { recoveryEnabled: false });

				await expect.element(page.getByCSS('#btn-navbar-profile')).toBeInTheDocument();
				expect(initializeNotice).not.toHaveBeenCalled();
			}));

		it("isn't fetched for users who can't read it", () =>
			withNoticeSpy(async (initializeNotice) => {
				await renderLayout([Group.POWERUSER, Group.POWERUSER_PLUS], { recoveryEnabled: true });

				await expect.element(page.getByCSS('#btn-navbar-profile')).toBeInTheDocument();
				expect(initializeNotice).not.toHaveBeenCalled();
			}));

		it('is fetched for Auditors while support recovery is on', () =>
			withNoticeSpy(async (initializeNotice) => {
				await renderLayout([Group.USER, Group.AUDITOR], { recoveryEnabled: true });

				await vi.waitFor(() => expect(initializeNotice).toHaveBeenCalledOnce());
			}));

		async function withNotice(notice: Partial<RecoveryNotice>, fn: () => Promise<void>) {
			const initializeNotice = vi.spyOn(recoveryNotice, 'initialize').mockResolvedValue();
			recoveryNotice.current = {
				exchangedAt: '2026-12-01T15:00:00Z',
				subject: 'admin@example.com',
				actor: 'support@obot.ai',
				reason: 'TICKET-1',
				...notice
			};
			try {
				await renderLayout([Group.OWNER, Group.ADMIN], { recoveryEnabled: true });
				await fn();
			} finally {
				recoveryNotice.current = undefined;
				initializeNotice.mockRestore();
			}
		}

		it('says who recovery signed in as, who issued it and why', () =>
			withNotice({}, async () => {
				await expect
					.element(
						page.getByText(
							/to sign in as admin@example\.com\. Issued by support@obot\.ai\. Reason: TICKET-1$/
						)
					)
					.toBeVisible();
			}));

		it('leaves out the reason when the grant gave none', () =>
			withNotice({ reason: '' }, async () => {
				await expect
					.element(
						page.getByText(/to sign in as admin@example\.com\. Issued by support@obot\.ai\.$/)
					)
					.toBeVisible();
			}));

		it('stays dismissed until a later exchange', () =>
			withNotice({}, async () => {
				const text = page.getByText(/to sign in as admin@example\.com/);
				await expect.element(text).toBeVisible();

				// Native DOM click: Playwright actionability fails on the driver.js overlay.
				const dismiss = await page
					.getByRole('button', { name: 'Dismiss the support recovery notice' })
					.element();
				(dismiss as HTMLElement).click();
				await expect.element(text).not.toBeInTheDocument();

				recoveryNotice.current = {
					...recoveryNotice.current!,
					exchangedAt: '2026-12-02T15:00:00Z'
				};
				await expect.element(text).toBeVisible();
			}));
	});

	describe('plan limits banner', () => {
		const overMemory: Partial<Version> = {
			billingEnabled: true,
			licenseEntitlementViolations: [
				{
					type: 'memoryLimit',
					namespace: '',
					name: ''
				}
			]
		};

		it('shows admins that a billed environment is over its plan limits', async () => {
			await renderLayout([Group.ADMIN], overMemory);

			await expect
				.element(page.getByText(/This environment is over its plan\. To keep everyone signed in/))
				.toBeVisible();
			await expect
				.element(page.getByRole('link', { name: 'View Plan', exact: true }))
				.toBeVisible();
		});

		it('shows users the banner without the link to the plan', async () => {
			await renderLayout([Group.USER], overMemory);

			await expect
				.element(page.getByText(/This environment is over its plan\. To keep everyone signed in/))
				.toBeVisible();
			await expect
				.element(page.getByRole('link', { name: 'View Plan', exact: true }))
				.not.toBeInTheDocument();
		});

		it("isn't shown without billing", async () => {
			await renderLayout([Group.ADMIN], { ...overMemory, billingEnabled: false });

			await expect
				.element(page.getByText(/This environment is over its plan\. To keep everyone signed in/))
				.not.toBeInTheDocument();
		});

		it("doesn't warn a billed environment that it's nearing the user limit", async () => {
			await renderLayout([Group.ADMIN], { billingEnabled: true, userCount: 95, userLimit: 100 });

			await expect.element(page.getByText(/almost at the user limit/)).not.toBeInTheDocument();
		});

		it("doesn't show the license's user limit banner on the plan page", async () => {
			const url = vi
				.spyOn(appPage, 'url', 'get')
				.mockReturnValue(
					new URL('http://localhost/admin/platform?view=license') as typeof appPage.url
				);
			try {
				await renderLayout([Group.ADMIN], {
					billingEnabled: true,
					userCount: 7,
					userLimit: 6,
					licenseEntitlementViolations: [
						{
							type: 'userLimit',
							namespace: '',
							name: ''
						}
					]
				});

				await expect.element(page.getByText(/at the user limit/)).not.toBeInTheDocument();
				await expect
					.element(page.getByRole('button', { name: 'Resolve', exact: true }))
					.not.toBeInTheDocument();
			} finally {
				url.mockRestore();
			}
		});

		it('sends admins to the plan for a feature the plan is missing', async () => {
			await renderLayout([Group.ADMIN], {
				billingEnabled: true,
				licenseEntitlementViolations: [
					{
						type: 'authProvider',
						namespace: '',
						name: 'okta-auth-provider'
					}
				]
			});

			await expect
				.element(page.getByRole('link', { name: 'View Plan', exact: true }))
				.toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Resolve', exact: true }))
				.not.toBeInTheDocument();
		});
	});

	describe('SCIM setup banner', () => {
		const communityLicense: Partial<License> = {
			licenseKey: 'community-license-key',
			entitlements: { ...getLicenseResponse.entitlements, community: true }
		};
		const owner: Partial<Profile> = {
			isOwner: () => true
		};

		function okta(overrides: Partial<AuthProvider> = {}): AuthProvider {
			return {
				id: 'okta-auth-provider',
				created: '2026-09-01T00:00:00.000Z',
				type: 'authprovider',
				name: 'Okta',
				image: '',
				port: 0,
				configured: true,
				scimState: 'connected',
				...overrides
			};
		}

		async function renderWithAuthProviders(
			authProviders: AuthProvider[],
			groups: string[] = [Group.OWNER, Group.ADMIN],
			profileOverrides: Partial<Profile> = owner
		) {
			worker.use(
				http.get('/api/auth-providers', () => HttpResponse.json({ items: authProviders }))
			);
			await adminConfigStore.refresh();
			return renderLayout(groups, {}, communityLicense, profileOverrides);
		}

		const continueLink = () => page.getByRole('link', { name: 'Continue SCIM setup', exact: true });

		it('sends Owners to the SCIM tab until SCIM is enforced', async () => {
			await renderWithAuthProviders([okta()]);

			await expect.element(continueLink()).toBeVisible();
			await expect
				.element(continueLink())
				.toHaveAttribute('href', '/identity-access?view=auth-providers&subview=scim');
			await expect
				.element(page.getByText(/Okta provisions users and groups through SCIM/))
				.toBeVisible();
		});

		it('does not show once SCIM is enforced, or without SCIM', async () => {
			await renderWithAuthProviders([okta({ scimState: 'enforced' })]);
			await expect.element(continueLink()).not.toBeInTheDocument();

			await renderWithAuthProviders([okta({ scimState: undefined })]);
			await expect.element(continueLink()).not.toBeInTheDocument();
		});

		it('does not show for a provider that is not configured', async () => {
			await renderWithAuthProviders([okta({ configured: false })]);

			await expect.element(continueLink()).not.toBeInTheDocument();
		});

		it('does not show for administrators who are not Owners, or for the bootstrap user', async () => {
			await renderWithAuthProviders([okta()], [Group.ADMIN], {});
			await expect.element(continueLink()).not.toBeInTheDocument();

			await renderWithAuthProviders([okta()], [Group.OWNER, Group.ADMIN], {
				...owner,
				isBootstrapUser: () => true
			});
			await expect.element(continueLink()).not.toBeInTheDocument();
		});

		it('does not show on the SCIM tab it links to', async () => {
			const url = vi
				.spyOn(appPage, 'url', 'get')
				.mockReturnValue(
					new URL(
						'http://localhost/identity-access?view=auth-providers&subview=scim'
					) as typeof appPage.url
				);
			try {
				await renderWithAuthProviders([okta()]);
				await expect.element(continueLink()).not.toBeInTheDocument();
			} finally {
				url.mockRestore();
			}
		});

		it('cannot be dismissed, even on a device where it was dismissed before', async () => {
			localStorage.setItem('@obot/dismiss-scim-setup-banner', 'true');
			await renderWithAuthProviders([okta()]);

			await expect.element(continueLink()).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Dismiss SCIM setup banner', exact: true }))
				.not.toBeInTheDocument();
		});

		it('shows instead of the community signup banner', async () => {
			worker.use(http.get('/api/auth-providers', () => HttpResponse.json({ items: [okta()] })));
			await adminConfigStore.refresh();
			await renderLayout([Group.OWNER, Group.ADMIN], {}, {}, owner);

			await expect.element(continueLink()).toBeVisible();
			await expect
				.element(page.getByText(COMMUNITY_SIGNUP_BANNER_COPY, { exact: true }))
				.not.toBeInTheDocument();
		});
	});

	describe('SCIM token banner', () => {
		const day = 24 * 60 * 60 * 1000;
		const communityLicense: Partial<License> = {
			licenseKey: 'community-license-key',
			entitlements: { ...getLicenseResponse.entitlements, community: true }
		};
		const owner: Partial<Profile> = {
			isOwner: () => true
		};

		function oktaWithTokenExpiringIn(
			ms: number,
			overrides: Partial<AuthProvider> = {}
		): AuthProvider {
			return {
				id: 'okta-auth-provider',
				created: '2026-09-01T00:00:00.000Z',
				type: 'authprovider',
				name: 'Okta',
				image: '',
				port: 0,
				configured: true,
				scimState: 'enforced',
				scimTokenExpiresAt: new Date(Date.now() + ms).toISOString(),
				...overrides
			};
		}

		async function renderWithAuthProviders(
			authProviders: AuthProvider[],
			groups: string[] = [Group.OWNER, Group.ADMIN],
			profileOverrides: Partial<Profile> = owner
		) {
			worker.use(
				http.get('/api/auth-providers', () => HttpResponse.json({ items: authProviders }))
			);
			await adminConfigStore.refresh();
			return renderLayout(groups, {}, communityLicense, profileOverrides);
		}

		const rotateLink = () => page.getByRole('link', { name: 'Rotate SCIM token', exact: true });
		const dismissButton = () =>
			page.getByRole('button', { name: 'Dismiss SCIM token banner', exact: true });

		it('warns Owners within 30 days of the token expiring, and links to the SCIM tab', async () => {
			await renderWithAuthProviders([oktaWithTokenExpiringIn(10 * day)]);

			await expect.element(page.getByText(/The SCIM token for Okta expires on/)).toBeVisible();
			await expect
				.element(rotateLink())
				.toHaveAttribute('href', '/identity-access?view=auth-providers&subview=scim');
			await expect.element(dismissButton()).toBeVisible();
		});

		it('says that provisioning fails once the token has expired, until it is rotated', async () => {
			await renderWithAuthProviders([oktaWithTokenExpiringIn(-day)]);

			await expect
				.element(
					page.getByRole('alert').filter({ hasText: /expired on .*provisioning from Okta fails/ })
				)
				.toBeVisible();
			await expect.element(rotateLink()).toBeVisible();
			await expect.element(dismissButton()).not.toBeInTheDocument();
		});

		it('does not show while the token is far from expiring', async () => {
			await renderWithAuthProviders([oktaWithTokenExpiringIn(200 * day)]);

			await expect.element(rotateLink()).not.toBeInTheDocument();
		});

		it('does not show for a provider that is not configured', async () => {
			await renderWithAuthProviders([oktaWithTokenExpiringIn(-day, { configured: false })]);

			await expect.element(rotateLink()).not.toBeInTheDocument();
		});

		it('does not show for administrators who are not Owners, or for the bootstrap user', async () => {
			await renderWithAuthProviders([oktaWithTokenExpiringIn(-day)], [Group.ADMIN], {});
			await expect.element(rotateLink()).not.toBeInTheDocument();

			await renderWithAuthProviders([oktaWithTokenExpiringIn(-day)], [Group.OWNER, Group.ADMIN], {
				...owner,
				isBootstrapUser: () => true
			});
			await expect.element(rotateLink()).not.toBeInTheDocument();
		});

		it('does not show on the SCIM tab, which warns itself', async () => {
			const url = vi
				.spyOn(appPage, 'url', 'get')
				.mockReturnValue(
					new URL(
						'http://localhost/identity-access?view=auth-providers&subview=scim'
					) as typeof appPage.url
				);
			try {
				await renderWithAuthProviders([oktaWithTokenExpiringIn(-day)]);
				await expect.element(rotateLink()).not.toBeInTheDocument();
			} finally {
				url.mockRestore();
			}
		});

		it('stays dismissed until a token with another expiry is issued', async () => {
			const expiring = oktaWithTokenExpiringIn(10 * day);
			await renderWithAuthProviders([expiring]);

			// Native DOM click: Playwright actionability fails on driver.js overlays.
			const el = await dismissButton().element();
			if (!(el instanceof HTMLElement)) {
				throw new Error('Expected dismiss control to be an HTMLElement');
			}
			el.click();
			await expect.element(rotateLink()).not.toBeInTheDocument();

			await renderWithAuthProviders([expiring]);
			await expect.element(rotateLink()).not.toBeInTheDocument();

			// Every layout rendered so far reads the same providers, so each shows the new token's banner.
			await renderWithAuthProviders([oktaWithTokenExpiringIn(20 * day)]);
			await expect.element(rotateLink().first()).toBeVisible();
		});
	});

	describe('license violation banner with an expired license file', () => {
		const day = 24 * 60 * 60 * 1000;

		it('says the license file expired', async () => {
			await renderLayout(
				[Group.ADMIN],
				{
					licenseEntitlementViolations: [
						{ type: 'authProvider', namespace: 'default', name: 'okta-auth-provider' }
					]
				},
				{ licenseFile: true, expiresAt: new Date(Date.now() - day).toISOString() }
			);

			await expect.element(page.getByText('expired', { exact: true })).toBeVisible();
			await expect
				.element(page.getByRole('button', { name: 'Resolve', exact: true }).first())
				.toBeVisible();
		});
	});

	describe('community signup banner', () => {
		const copy = COMMUNITY_SIGNUP_BANNER_COPY;

		it('shows for administrators without a community or enterprise license', async () => {
			await renderLayout([Group.ADMIN]);

			await expect.element(page.getByText(copy, { exact: true })).toBeVisible();
			const register = page.getByRole('link', { name: 'Register', exact: true });
			await expect.element(register).toBeVisible();
			await expect.element(register).toHaveAttribute('href', '/admin/platform?view=license');
		});

		it('does not show for an air-gapped installation', async () => {
			await renderLayout([Group.ADMIN], {}, { airgap: true });

			await expect.element(page.getByText(copy, { exact: true })).not.toBeInTheDocument();
		});

		it('does not show for basic users', async () => {
			await renderLayout([Group.USER]);

			await expect.element(page.getByText(copy, { exact: true })).not.toBeInTheDocument();
		});

		it('does not show for auditors', async () => {
			await renderLayout([Group.USER, Group.AUDITOR]);

			await expect.element(page.getByText(copy, { exact: true })).not.toBeInTheDocument();
		});

		it('does not show license actions for auditors with violations', async () => {
			await renderLayout([Group.USER, Group.AUDITOR], {
				licenseEntitlementViolations: [
					{
						type: 'userLimit',
						namespace: 'default',
						name: 'users'
					}
				]
			});

			await expect
				.element(page.getByRole('button', { name: 'Resolve', exact: true }))
				.not.toBeInTheDocument();
			await expect.element(page.getByText(/Upgrade to Obot Enterprise/)).not.toBeInTheDocument();
		});

		it('does not show when a community license is present', async () => {
			await renderLayout(
				[Group.ADMIN],
				{},
				{
					licenseKey: 'community-license-key',
					entitlements: { ...getLicenseResponse.entitlements, community: true }
				}
			);

			await expect.element(page.getByText(copy, { exact: true })).not.toBeInTheDocument();
		});

		it('does not show when an enterprise license is present', async () => {
			await renderLayout(
				[Group.ADMIN],
				{ enterprise: true },
				{
					licenseKey: 'enterprise-license-key',
					entitlements: { ...getLicenseResponse.entitlements, enterprise: true }
				}
			);

			await expect.element(page.getByText(copy, { exact: true })).not.toBeInTheDocument();
		});

		it('can be dismissed for this device', async () => {
			await renderLayout([Group.ADMIN]);

			const dismiss = page.getByRole('button', {
				name: 'Dismiss community signup banner',
				exact: true
			});
			await expect.element(dismiss).toBeVisible();
			// Native DOM click: Playwright actionability fails on driver.js overlays.
			const el = await dismiss.element();
			if (!(el instanceof HTMLElement)) {
				throw new Error('Expected dismiss control to be an HTMLElement');
			}
			el.click();
			await expect.element(page.getByText(copy, { exact: true })).not.toBeInTheDocument();

			await renderLayout([Group.ADMIN]);
			await expect.element(page.getByText(copy, { exact: true })).not.toBeInTheDocument();
		});

		it('stays dismissed when dismissed after the profile was created', async () => {
			localStorage.setItem(
				'@obot/dismiss-community-signup-banner',
				JSON.stringify({ dismissedAt: '2026-08-10T00:00:00.000Z' })
			);

			await renderLayout([Group.ADMIN], {}, {}, { created: '2026-08-04T16:58:40.000Z' });

			await expect.element(page.getByText(copy, { exact: true })).not.toBeInTheDocument();
		});

		it('shows again when the profile was created after the banner was dismissed', async () => {
			localStorage.setItem(
				'@obot/dismiss-community-signup-banner',
				JSON.stringify({ dismissedAt: '2020-01-01T00:00:00.000Z' })
			);

			await renderLayout([Group.ADMIN], {}, {}, { created: '2026-08-04T16:58:40.000Z' });

			await expect.element(page.getByText(copy, { exact: true })).toBeVisible();
		});
	});
});

it.each([
	{ engine: 'docker' as const, enabled: false, visible: true },
	{ engine: 'kubernetes' as const, enabled: false, visible: false },
	{ engine: 'kubernetes' as const, enabled: true, visible: true }
])(
	'shows Claude environments for $engine with enabled=$enabled',
	async ({ engine, enabled, visible }) => {
		await renderLayout([], { engine, claudeEnvironmentsEnabled: enabled });
		if (visible) await expectLink('/claude-environments');
		else await expectNoLink('/claude-environments');
	}
);

describe('sidebar after crossing the mobile breakpoint', () => {
	async function resizeAcrossBreakpoint() {
		responsive.isMobile = true;
		await tick();
		await expect.element(page.getByCSS('a.sidebar-link')).not.toBeInTheDocument();
		responsive.isMobile = false;
		await tick();
	}

	it('reopens when it was open before the window became mobile-sized', async () => {
		await renderLayout();
		await expect.element(page.getByRole('button', { name: 'Close Sidebar' })).toBeInTheDocument();

		await resizeAcrossBreakpoint();

		await expect.element(page.getByRole('button', { name: 'Close Sidebar' })).toBeInTheDocument();
	});

	it('opens when the page loaded at mobile size and the window is widened', async () => {
		responsive.isMobile = true;
		try {
			await renderLayout();
			await expect.element(page.getByRole('button', { name: 'Open Menu' })).toBeInTheDocument();

			responsive.isMobile = false;
			await tick();

			await expect.element(page.getByRole('button', { name: 'Close Sidebar' })).toBeInTheDocument();
		} finally {
			responsive.isMobile = false;
		}
	});

	it('stays closed when the user closed it before the window became mobile-sized', async () => {
		await renderLayout();
		await page.getByRole('button', { name: 'Close Sidebar' }).click();

		await resizeAcrossBreakpoint();

		await expect.element(page.getByRole('button', { name: 'Open Sidebar' })).toBeInTheDocument();
		await expect.element(page.getByCSS('a.sidebar-link')).not.toBeInTheDocument();
	});
});
