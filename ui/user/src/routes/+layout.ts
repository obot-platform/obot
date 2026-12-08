import { dev } from '$app/env';
import { AUTH_PROVIDERS_VIEW_PATH, ENVIRONMENT_RESTRICTED_COOKIE } from '$lib/constants';
import { hasCookie } from '$lib/cookies';
import { getHttpStatusCode } from '$lib/errors';
import {
	AdminService,
	Group,
	UserService,
	type AppNotification,
	type AppPreferences,
	type DefaultModelAlias,
	type License,
	type Model,
	type ProductTelemetryConsent,
	type Profile,
	type Version
} from '$lib/services';
import { compileAppPreferences } from '$lib/stores/appPreferences.svelte';
import type { LayoutLoad } from './$types';
import { redirect } from '@sveltejs/kit';

export const prerender = 'auto';
export const ssr = dev;

const ACCOUNT_INACTIVE_KEY = 'obot-account-inactive';
// ACCOUNT_INACTIVE_COOKIE is set by the server as it sends a refused page load of an account that is not active to the
// login page (accountInactiveCookie in pkg/api/server/server.go). A link can add a parameter to the login page's URL,
// but cannot set a cookie, so only the cookie is trusted.
const ACCOUNT_INACTIVE_COOKIE = 'obot_account_inactive';

const ENVIRONMENT_RESTRICTED_KEY = 'obot-environment-restricted';

// takeCookie reports whether the server set the cookie name to true, and clears it, so that it is read once.
function takeCookie(name: string): boolean {
	const set = hasCookie(name);
	if (set) {
		document.cookie = `${name}=; Path=/; Max-Age=0; SameSite=Lax`;
	}
	return set;
}

// accountInactive reports whether to tell the visitor that their account is not active. The server refuses every
// request from such an account and ends its session, so only the first response says why: a 403 from the API, or a
// redirect of a page load to the login page with ACCOUNT_INACTIVE_COOKIE. The answer is kept for the rest of the visit,
// so that it survives the redirects that follow, until someone signs in.
function accountInactive(profileResult: PromiseSettledResult<Profile>): boolean {
	const redirected = takeCookie(ACCOUNT_INACTIVE_COOKIE);
	const refused =
		profileResult.status === 'rejected' &&
		(getHttpStatusCode(profileResult.reason) === 403 || redirected);
	if (typeof sessionStorage === 'undefined') {
		return refused;
	}
	if (refused) {
		sessionStorage.setItem(ACCOUNT_INACTIVE_KEY, 'true');
		return true;
	}
	if (profileResult.status === 'fulfilled') {
		sessionStorage.removeItem(ACCOUNT_INACTIVE_KEY);
		return false;
	}
	return sessionStorage.getItem(ACCOUNT_INACTIVE_KEY) === 'true';
}

// environmentRestricted reports whether to tell the visitor they were signed out because the environment is
// restricted: the profile was refused with a 402, or a page load was sent to the login page with
// ENVIRONMENT_RESTRICTED_COOKIE. Like accountInactive, the answer is kept for the rest of the visit, until someone signs
// in.
function environmentRestricted(profileResult: PromiseSettledResult<Profile>): boolean {
	const redirected = takeCookie(ENVIRONMENT_RESTRICTED_COOKIE);
	const refused =
		profileResult.status === 'rejected' &&
		(getHttpStatusCode(profileResult.reason) === 402 || redirected);
	if (typeof sessionStorage === 'undefined') {
		return refused;
	}
	if (refused) {
		sessionStorage.setItem(ENVIRONMENT_RESTRICTED_KEY, 'true');
		return true;
	}
	if (profileResult.status === 'fulfilled') {
		sessionStorage.removeItem(ENVIRONMENT_RESTRICTED_KEY);
		return false;
	}
	return sessionStorage.getItem(ENVIRONMENT_RESTRICTED_KEY) === 'true';
}

export const load: LayoutLoad = async ({ fetch, url }) => {
	const [versionResult, licenseResult, appPreferencesResult, profileResult] =
		await Promise.allSettled([
			UserService.getVersion({ fetch }),
			UserService.getLicense({ fetch }),
			UserService.listAppPreferences({ fetch }),
			UserService.getProfile({ fetch })
		]);

	const version: Version | undefined =
		versionResult.status === 'fulfilled' ? versionResult.value : undefined;
	const license: License | undefined =
		licenseResult.status === 'fulfilled' ? licenseResult.value : undefined;
	const appPreferences: AppPreferences =
		appPreferencesResult.status === 'fulfilled'
			? compileAppPreferences(appPreferencesResult.value)
			: compileAppPreferences();
	const inactive = accountInactive(profileResult);
	const restricted = environmentRestricted(profileResult);
	const profile: Profile =
		profileResult.status === 'fulfilled'
			? profileResult.value
			: {
					id: '',
					email: '',
					iconURL: '',
					role: 0,
					effectiveRole: 0,
					groups: [],
					unauthorized: true,
					accountInactive: inactive,
					environmentRestricted: restricted,
					username: ''
				};

	if (
		profile.requirePasswordChange &&
		url.pathname !== '/change-password' &&
		url.pathname !== '/activate' &&
		url.pathname !== '/recover'
	) {
		throw redirect(303, `/change-password?rd=${encodeURIComponent(url.pathname + url.search)}`);
	}

	// A support recovery session may only use the auth providers view, /recover to redeem a newer
	// grant, and Local's sign-in page, which switching to Local sends it through. The server refuses it
	// everything else. url.search is read only for the session, so this load doesn't rerun on every
	// query change for everyone else.
	if (
		profile.isRecoveryUser?.() &&
		url.pathname !== '/recover' &&
		url.pathname !== '/login/local' &&
		url.pathname + url.search !== AUTH_PROVIDERS_VIEW_PATH
	) {
		throw redirect(303, AUTH_PROVIDERS_VIEW_PATH);
	}

	let defaultModelAliases: DefaultModelAlias[] | undefined;
	let models: Model[] | undefined;
	let appNotification: AppNotification | undefined;
	let productTelemetryConsent: ProductTelemetryConsent | undefined;
	let productTelemetryConsentAvailable: boolean | undefined;

	// A restricted session and a support recovery session are refused these requests, and the
	// password page renders without them, so avoid guaranteed 403s on every load.
	if (!profile.unauthorized && !profile.requirePasswordChange && !profile.isRecoveryUser?.()) {
		const isAdmin = profile.groups.includes(Group.ADMIN);
		const [
			defaultModelAliasesResult,
			modelsResult,
			appNotificationResult,
			productTelemetryConsentResult
		] = await Promise.allSettled([
			UserService.listDefaultModelAliases({ fetch }),
			UserService.listModels({ fetch }),
			UserService.getAppNotification({ fetch }),
			isAdmin
				? AdminService.getProductTelemetryConsent({ fetch, dontLogErrors: true })
				: Promise.resolve(undefined)
		]);
		defaultModelAliases =
			defaultModelAliasesResult.status === 'fulfilled'
				? defaultModelAliasesResult.value
				: undefined;
		models = modelsResult.status === 'fulfilled' ? modelsResult.value : undefined;
		appNotification =
			appNotificationResult.status === 'fulfilled' ? appNotificationResult.value : undefined;

		if (isAdmin) {
			if (productTelemetryConsentResult.status === 'fulfilled') {
				productTelemetryConsent = productTelemetryConsentResult.value;
				productTelemetryConsentAvailable = true;
			} else {
				productTelemetryConsentAvailable =
					getHttpStatusCode(productTelemetryConsentResult.reason) === 404 ? false : undefined;
			}
		}
	}

	return {
		appPreferences,
		profile,
		version,
		license,
		defaultModelAliases,
		models,
		appNotification,
		productTelemetryConsent,
		productTelemetryConsentAvailable
	};
};
