import { LOCAL_AUTH_MIN_PASSWORD_LENGTH } from '$lib/constants';
import type { AuthProvider } from '$lib/services';
import LocalAuthInitialUserForm from './LocalAuthInitialUserForm.svelte';
import { describe, expect, it, vi } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';

const provider: AuthProvider = {
	id: 'local-auth-provider',
	created: '2026-08-04T16:58:40-04:00',
	type: 'authprovider',
	name: 'Local',
	icon: '/admin/assets/local_icon_small.png',
	image: '',
	port: 0,
	configured: true,
	missingConfigurationParameters: []
};

const validPassword = 'a'.repeat(LOCAL_AUTH_MIN_PASSWORD_LENGTH);

function renderForm(
	props: {
		provider?: AuthProvider;
		readonly?: boolean;
		onConfigure?: (form: Record<string, string>) => Promise<string | undefined>;
		onCreated?: (userCount: number, email?: string) => void;
		onSubmitOwner?: (email: string, password: string) => Promise<string | undefined>;
	} = {}
) {
	return render(LocalAuthInitialUserForm, {
		provider,
		onConfigure: vi.fn(async () => undefined),
		...props
	});
}

describe('LocalAuthInitialUserForm', () => {
	it('keeps Continue enabled and flags every empty field without creating a user', async () => {
		const onSubmitOwner = vi.fn();
		renderForm({ onSubmitOwner });

		const continueButton = page.getByRole('button', { name: 'Continue', exact: true });
		await expect.element(continueButton).toBeEnabled();
		await continueButton.click();

		const email = page.getByLabelText('Email', { exact: true });
		await expect.element(email).toHaveAttribute('aria-invalid', 'true');
		await expect.element(email).toHaveFocus();
		await expect
			.element(page.getByLabelText('Password', { exact: true }))
			.toHaveAttribute('aria-invalid', 'true');
		await expect
			.element(page.getByLabelText('Confirm password', { exact: true }))
			.toHaveAttribute('aria-invalid', 'true');
		expect(onSubmitOwner).not.toHaveBeenCalled();

		await email.fill('ada@example.com');
		await expect.element(email).toHaveAttribute('aria-invalid', 'false');
		await expect
			.element(page.getByLabelText('Password', { exact: true }))
			.toHaveAttribute('aria-invalid', 'true');
	});

	it('rejects an invalid email, a short password, and a mismatched confirmation', async () => {
		const onSubmitOwner = vi.fn();
		renderForm({ onSubmitOwner });

		await page.getByLabelText('Email', { exact: true }).fill('ada');
		await page.getByLabelText('Password', { exact: true }).fill('short');
		await page.getByLabelText('Confirm password', { exact: true }).fill('short');
		await page.getByRole('button', { name: 'Continue', exact: true }).click();

		await expect
			.element(page.getByText('Enter a valid email address, such as name@example.com.'))
			.toBeVisible();
		await expect
			.element(
				page.getByText(`Passwords must be at least ${LOCAL_AUTH_MIN_PASSWORD_LENGTH} characters.`)
			)
			.toBeVisible();
		await expect
			.element(page.getByLabelText('Confirm password', { exact: true }))
			.not.toHaveAttribute('aria-invalid');
		expect(onSubmitOwner).not.toHaveBeenCalled();

		await page.getByLabelText('Email', { exact: true }).fill('ada@example.com');
		await page.getByLabelText('Password', { exact: true }).fill(validPassword);
		await page.getByLabelText('Confirm password', { exact: true }).fill(`${validPassword}x`);
		await page.getByRole('button', { name: 'Continue', exact: true }).click();

		await expect.element(page.getByText('The passwords do not match.')).toBeVisible();
		await expect
			.element(page.getByText('Enter a valid email address, such as name@example.com.'))
			.not.toBeInTheDocument();
		expect(onSubmitOwner).not.toHaveBeenCalled();
	});

	it('submits the trimmed email and password once every field is valid', async () => {
		const onSubmitOwner = vi.fn(async () => undefined);
		renderForm({ onSubmitOwner });

		await page.getByLabelText('Email', { exact: true }).fill('  ada@example.com  ');
		await page.getByLabelText('Password', { exact: true }).fill(validPassword);
		await page.getByLabelText('Confirm password', { exact: true }).fill(validPassword);
		await page.getByRole('button', { name: 'Continue', exact: true }).click();

		await vi.waitFor(() =>
			expect(onSubmitOwner).toHaveBeenCalledWith('ada@example.com', validPassword)
		);
	});

	it('ties a server error to the fields until the user edits them', async () => {
		const onSubmitOwner = vi.fn(async () => 'Email is already in use.');
		renderForm({ onSubmitOwner });

		const email = page.getByLabelText('Email', { exact: true });
		await email.fill('ada@example.com');
		await page.getByLabelText('Password', { exact: true }).fill(validPassword);
		await page.getByLabelText('Confirm password', { exact: true }).fill(validPassword);
		await page.getByRole('button', { name: 'Continue', exact: true }).click();

		await expect.element(page.getByRole('alert')).toHaveTextContent('Email is already in use.');
		await expect.element(email).toHaveAttribute('aria-invalid', 'true');
		await expect.element(email).toHaveAccessibleDescription('Email is already in use.');

		await email.fill('grace@example.com');
		await expect.element(email).toHaveAttribute('aria-invalid', 'false');
		await expect.element(page.getByRole('alert')).not.toBeInTheDocument();
	});

	it('does not create the user when local auth cannot be configured', async () => {
		const onSubmitOwner = vi.fn();
		const onConfigure = vi.fn(async () => 'Could not configure local authentication.');
		renderForm({
			provider: { ...provider, configured: false },
			onConfigure,
			onSubmitOwner
		});

		const continueButton = page.getByRole('button', { name: 'Continue', exact: true });
		await expect.element(continueButton).toBeEnabled();
		await expect
			.element(page.getByRole('alert'))
			.toHaveTextContent('Could not configure local authentication.');

		await page.getByLabelText('Email', { exact: true }).fill('ada@example.com');
		await page.getByLabelText('Password', { exact: true }).fill(validPassword);
		await page.getByLabelText('Confirm password', { exact: true }).fill(validPassword);
		await continueButton.click();

		await vi.waitFor(() => expect(onConfigure).toHaveBeenCalledTimes(2));
		expect(onSubmitOwner).not.toHaveBeenCalled();
	});

	it('reports the current user count from Continue while read-only', async () => {
		const onCreated = vi.fn();
		const onSubmitOwner = vi.fn();
		renderForm({ readonly: true, onCreated, onSubmitOwner });

		await page.getByRole('button', { name: 'Continue', exact: true }).click();

		expect(onCreated).toHaveBeenCalledWith(0);
		expect(onSubmitOwner).not.toHaveBeenCalled();
		await expect.element(page.getByText('This field is required.')).not.toBeInTheDocument();
	});
});
