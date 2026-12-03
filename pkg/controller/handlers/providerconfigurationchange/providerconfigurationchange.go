package providerconfigurationchange

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"time"

	"github.com/obot-platform/nah/pkg/name"
	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/pkg/controller/handlers/provider"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/gateway/server/dispatcher"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/localauth"
	"github.com/obot-platform/obot/pkg/scim/setup"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/retry"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// OrphanedStagedCredentialGracePeriod protects credentials staged immediately
	// before their ProviderConfigurationChange is persisted.
	OrphanedStagedCredentialGracePeriod = 5 * time.Minute
)

type Handler struct {
	gatewayClient       *gateway.Client
	dispatcher          *dispatcher.Dispatcher
	entitlementProvider gateway.EntitlementProvider
	postgresDSN         string
	// storage reads without a cache. Setting up SCIM must see every auth provider cleanup and group reference that
	// exists, not the ones a cache has caught up with.
	storage kclient.Reader
}

// authProviderConflictError refuses a change while another provider holds an active configuration.
type authProviderConflictError struct {
	// provider is the provider that holds it, which must be deconfigured first.
	provider string
}

// terminalError rejects a change on its own merits rather than on a transient failure. It is
// recorded on the change instead of requeued, so the waiting caller gets the reason, not a timeout.
type terminalError struct {
	msg string
	// code is the HTTP status the API answers the rejection with, 400 when unset.
	code int
}

func (e *authProviderConflictError) Error() string {
	return fmt.Sprintf("only one authentication provider can be configured at a time. Please deconfigure %q first", e.provider)
}

func (e *terminalError) Error() string { return e.msg }

func terminalf(format string, args ...any) error {
	return &terminalError{msg: fmt.Sprintf(format, args...)}
}

// terminalConflictf rejects a change that the current state of the provider's data conflicts with, as the API does
// when it finds that state first.
func terminalConflictf(format string, args ...any) error {
	return &terminalError{
		msg:  fmt.Sprintf(format, args...),
		code: http.StatusConflict,
	}
}

// New returns the Handler. storage must read without a cache.
func New(gatewayClient *gateway.Client, dispatcher *dispatcher.Dispatcher, entitlementProvider gateway.EntitlementProvider, postgresDSN string, storage kclient.Reader) *Handler {
	return &Handler{
		gatewayClient:       gatewayClient,
		dispatcher:          dispatcher,
		entitlementProvider: entitlementProvider,
		postgresDSN:         postgresDSN,
		storage:             storage,
	}
}

func (h *Handler) Reconcile(req router.Request, _ router.Response) error {
	change := req.Object.(*v1.ProviderConfigurationChange)

	if change.Status.Applied || change.Status.Error != "" {
		if change.Spec.StagedCredentialName != "" {
			if _, err := h.gatewayClient.DeleteCredential(req.Ctx, system.StagedProviderCredentialContext, change.Spec.StagedCredentialName); err != nil {
				return fmt.Errorf("delete staged provider credential %q: %w", change.Spec.StagedCredentialName, err)
			}
		}
		return req.Delete(change)
	}

	if err := validateChange(change); err != nil {
		// The next reconciliation will delete the PCC.
		change.Status.Error = err.Error()
		return nil
	}

	var stagedSecrets map[string]string
	if change.Spec.StagedCredentialName != "" {
		credential, err := h.gatewayClient.RevealCredential(req.Ctx, []string{system.StagedProviderCredentialContext}, change.Spec.StagedCredentialName)
		if err != nil {
			return fmt.Errorf("reveal staged provider credential %q: %w", change.Spec.StagedCredentialName, err)
		}
		stagedSecrets = credential.Secrets
	}

	switch change.Spec.ProviderType {
	case v1.ProviderTypeAuth:
		if err := h.reconcileAuthProvider(req.Ctx, req.Client, change, stagedSecrets); err != nil {
			if conflictErr, ok := errors.AsType[*authProviderConflictError](err); ok {
				change.Status.Error = conflictErr.Error()
				return nil
			}
			if terminal, ok := errors.AsType[*terminalError](err); ok {
				change.Status.Error = terminal.Error()
				change.Status.ErrorCode = terminal.code
				return nil
			}
			return err
		}
	case v1.ProviderTypeModel:
		// Model providers were replaced by the LLM gateway, whose providers are configured in
		// the gateway itself.
		change.Status.Error = "model providers are configured in the LLM gateway"
		return nil
	}

	// Moving a provider to SCIM changes no configuration that its daemon runs with.
	if change.Spec.DesiredState != v1.ProviderDesiredStateMigrated {
		if err := h.advanceDaemonSync(req.Ctx, req.Client, change); err != nil {
			return err
		}
	}

	change.Status.Applied = true
	return nil
}

func validateChange(change *v1.ProviderConfigurationChange) error {
	if change.Spec.ProviderName == "" {
		return fmt.Errorf("provider configuration change %q has no provider name", change.Name)
	}

	var expectedName string
	switch change.Spec.ProviderType {
	case v1.ProviderTypeAuth:
		expectedName = system.ProviderChangeAuthName
	case v1.ProviderTypeModel:
		expectedName = name.SafeConcatName(system.ProviderChangePrefix, change.Spec.ProviderName)
	default:
		return fmt.Errorf("provider configuration change %q has invalid provider type %q", change.Name, change.Spec.ProviderType)
	}
	if change.Name != expectedName {
		return fmt.Errorf("provider configuration change %q must be named %q", change.Name, expectedName)
	}

	switch change.Spec.DesiredState {
	case v1.ProviderDesiredStateConfigured:
		if change.Spec.StagedCredentialName == "" {
			return fmt.Errorf("provider configuration change %q has no staged credential", change.Name)
		}
		if change.Spec.ReplacesProviderName != "" {
			return fmt.Errorf("configuration change %q must not replace a provider; use %q", change.Name, v1.ProviderDesiredStateSwitched)
		}
	case v1.ProviderDesiredStateSwitched:
		if change.Spec.ProviderType != v1.ProviderTypeAuth {
			return fmt.Errorf("switch change %q may only target an auth provider", change.Name)
		}
		// The settings a switch promotes are the ones already staged under the replacement
		// context, so a switch carries no transient credential of its own.
		if change.Spec.StagedCredentialName != "" {
			return fmt.Errorf("switch change %q must not reference a staged credential", change.Name)
		}
		if change.Spec.ReplacesProviderName == "" {
			return fmt.Errorf("switch change %q must name the provider it replaces", change.Name)
		}
		if change.Spec.ReplacesProviderName == change.Spec.ProviderName {
			return fmt.Errorf("switch change %q cannot replace itself", change.Name)
		}
	case v1.ProviderDesiredStateStaged:
		if change.Spec.ProviderType != v1.ProviderTypeAuth {
			return fmt.Errorf("staging change %q may only target an auth provider", change.Name)
		}
		if change.Spec.StagedCredentialName == "" {
			return fmt.Errorf("staging change %q has no staged credential", change.Name)
		}
		if change.Spec.ReplacesProviderName != "" {
			return fmt.Errorf("staging change %q must not replace a provider; use %q", change.Name, v1.ProviderDesiredStateSwitched)
		}
	case v1.ProviderDesiredStateUnstaged:
		if change.Spec.ProviderType != v1.ProviderTypeAuth {
			return fmt.Errorf("unstaging change %q may only target an auth provider", change.Name)
		}
		if change.Spec.StagedCredentialName != "" {
			return fmt.Errorf("unstaging change %q must not reference a staged credential", change.Name)
		}
		if change.Spec.ReplacesProviderName != "" {
			return fmt.Errorf("unstaging change %q must not replace a provider", change.Name)
		}
	case v1.ProviderDesiredStateMigrated:
		if change.Spec.ProviderType != v1.ProviderTypeAuth {
			return fmt.Errorf("migration change %q may only target an auth provider", change.Name)
		}
		if change.Spec.StagedCredentialName != "" {
			return fmt.Errorf("migration change %q must not reference a staged credential", change.Name)
		}
		if change.Spec.ReplacesProviderName != "" {
			return fmt.Errorf("migration change %q must not replace a provider", change.Name)
		}
	case v1.ProviderDesiredStateDeconfigured:
		if change.Spec.StagedCredentialName != "" {
			return fmt.Errorf("deconfiguration change %q must not reference a staged credential", change.Name)
		}
		if change.Spec.ReplacesProviderName != "" {
			return fmt.Errorf("deconfiguration change %q must not replace a provider", change.Name)
		}
	default:
		return fmt.Errorf("provider configuration change %q has invalid desired state %q", change.Name, change.Spec.DesiredState)
	}
	return nil
}

func (h *Handler) reconcileAuthProvider(ctx context.Context, client kclient.Client, change *v1.ProviderConfigurationChange, stagedSecrets map[string]string) error {
	var authProvider v1.AuthProvider
	if err := client.Get(ctx, kclient.ObjectKey{Namespace: change.Namespace, Name: change.Spec.ProviderName}, &authProvider); err != nil {
		return fmt.Errorf("get auth provider %q: %w", change.Spec.ProviderName, err)
	}

	switch change.Spec.DesiredState {
	case v1.ProviderDesiredStateConfigured:
		configuredProvider, err := h.dispatcher.GetConfiguredAuthProvider(ctx)
		if err != nil {
			return fmt.Errorf("get configured auth provider: %w", err)
		}
		if configuredProvider != "" && configuredProvider != authProvider.Name {
			return &authProviderConflictError{provider: configuredProvider}
		}
		// The SCIM connection of a provider configured without directory credentials must exist before the
		// credential does, so that no sign-in through the provider ever asks it for groups. Whether the provider is
		// already configured decides whether it may omit them, so it fails closed: the provider's own active
		// credential counts, even when the configured provider could not be determined.
		configured := func() (bool, error) {
			if configuredProvider == authProvider.Name {
				return true, nil
			}
			return h.hasActiveCredential(ctx, authProvider)
		}
		if err := h.prepareSCIMSetup(ctx, authProvider, configured, stagedSecrets); err != nil {
			return err
		}
		if err := h.gatewayClient.UpsertCredential(ctx, gatewaytypes.Credential{
			Context: authProvider.Name,
			Name:    authProvider.Name,
			Secrets: stagedSecrets,
		}); err != nil {
			return fmt.Errorf("promote credential for auth provider %q: %w", authProvider.Name, err)
		}

	case v1.ProviderDesiredStateSwitched:
		// Stricter than the configure path: that one accepts an empty slot, this one accepts only
		// the exact provider the caller expects to replace, or this provider when a retry resumes the switch.
		configuredProvider, err := h.dispatcher.GetConfiguredAuthProvider(ctx)
		if err != nil {
			return fmt.Errorf("get configured auth provider: %w", err)
		}
		if configuredProvider != change.Spec.ReplacesProviderName && configuredProvider != authProvider.Name {
			return &authProviderConflictError{provider: configuredProvider}
		}

		var outgoingProvider v1.AuthProvider
		if err := client.Get(ctx, kclient.ObjectKey{Namespace: change.Namespace, Name: change.Spec.ReplacesProviderName}, &outgoingProvider); err != nil {
			return fmt.Errorf("get outgoing auth provider %q: %w", change.Spec.ReplacesProviderName, err)
		}

		// A retry finds this provider configured once an earlier attempt promoted it: as the only configured provider
		// once the outgoing provider's credential is gone, or listed before the outgoing provider while both hold one.
		// The retry resumes the switch, whose steps can all be repeated, while the switch is unfinished: while this
		// provider is still staged, or the outgoing provider holds no credential. A switch whose outgoing provider is
		// staged again finished long ago, and is refused: deconfiguring the outgoing provider would delete what staging
		// it set up, such as its SCIM connection.
		resumed := false
		if configuredProvider == authProvider.Name {
			outgoingStaged, err := h.gatewayClient.HasCredential(ctx, []string{system.ReplacementAuthProviderCredentialContext}, outgoingProvider.Name)
			if err != nil {
				return fmt.Errorf("check for the staged configuration of auth provider %q: %w", outgoingProvider.Name, err)
			}
			if outgoingStaged {
				return terminalf("the switch to %q finished already, and %q is staged again", authProvider.Name, outgoingProvider.Name)
			}
			stillStaged, err := h.gatewayClient.HasCredential(ctx, []string{system.ReplacementAuthProviderCredentialContext}, authProvider.Name)
			if err != nil {
				return fmt.Errorf("check for the staged configuration of auth provider %q: %w", authProvider.Name, err)
			}
			active, err := h.hasActiveCredential(ctx, outgoingProvider)
			if err != nil {
				return err
			}
			if active && !stillStaged {
				return &authProviderConflictError{provider: outgoingProvider.Name}
			}
			resumed = true
		}

		replacement, err := h.gatewayClient.RevealCredential(ctx, []string{system.ReplacementAuthProviderCredentialContext}, authProvider.Name)
		notFound := errors.As(err, &gateway.CredentialNotFoundError{})
		switch {
		case notFound && resumed:
			// The staged configuration goes last, so the earlier attempt promoted it already.
		case notFound:
			return terminalf("no staged configuration for auth provider %q", authProvider.Name)
		case err != nil:
			return fmt.Errorf("read staged configuration for auth provider %q: %w", authProvider.Name, err)
		default:
			// Staging without directory credentials created the SCIM connection already. Applying the SCIM rules
			// again means a switch never promotes a credential that no sign-in could use, and fails before the
			// outgoing provider is touched.
			if err := h.prepareSCIMSetup(ctx, authProvider, notConfigured, replacement.Secrets); err != nil {
				return err
			}

			// Promote before deconfiguring, so a failure in the second half leaves the provider the
			// owner is signed in through configured rather than locking everyone out.
			if err := h.gatewayClient.UpsertCredential(ctx, gatewaytypes.Credential{
				Context: authProvider.Name,
				Name:    authProvider.Name,
				Secrets: replacement.Secrets,
			}); err != nil {
				return fmt.Errorf("promote credential for auth provider %q: %w", authProvider.Name, err)
			}
		}
		if err := h.deconfigureAuthProvider(ctx, client, outgoingProvider); err != nil {
			return err
		}
		if err := provider.SetAuthProviderConfiguredStatus(ctx, h.gatewayClient, h.entitlementProvider, &outgoingProvider); err != nil {
			return fmt.Errorf("recompute auth provider %q status: %w", outgoingProvider.Name, err)
		}
		if err := client.Status().Update(ctx, &outgoingProvider); err != nil {
			return fmt.Errorf("update auth provider %q status: %w", outgoingProvider.Name, err)
		}
		if err := AdvanceDaemonRevision(ctx, client, v1.ProviderTypeAuth, change.Namespace, outgoingProvider.Name); err != nil {
			return err
		}
		if _, err := h.gatewayClient.DeleteCredential(ctx, system.ReplacementAuthProviderCredentialContext, authProvider.Name); err != nil {
			return fmt.Errorf("clear staged configuration for auth provider %q: %w", authProvider.Name, err)
		}
		// A completed switch ends recovery.
		if ended, err := h.gatewayClient.EndRecoverySessions(ctx, time.Now()); err != nil {
			return fmt.Errorf("end support recovery sessions: %w", err)
		} else if ended > 0 {
			slog.Info("Ended support recovery sessions", "reason", "auth provider switched", "authProvider", authProvider.Name, "count", ended)
		}

	case v1.ProviderDesiredStateStaged:
		configuredProvider, err := h.dispatcher.GetConfiguredAuthProvider(ctx)
		if err != nil {
			return fmt.Errorf("get configured auth provider: %w", err)
		}
		if configuredProvider == "" {
			return terminalf("no authentication provider is configured, so there is nothing to replace")
		}
		if configuredProvider == authProvider.Name {
			return terminalf("%q is already the active authentication provider", authProvider.Name)
		}
		// Checked here rather than in the handler so it runs under the same serialization as the
		// check above, and two concurrent stagings cannot both pass it.
		stagedProvider, err := h.dispatcher.GetStagedAuthProvider(ctx)
		if err != nil {
			return fmt.Errorf("get staged auth provider: %w", err)
		}
		if stagedProvider != "" && stagedProvider != authProvider.Name {
			return terminalf("only one replacement provider can be staged at a time. Please discard %q first", stagedProvider)
		}
		// The verification login runs through the staged provider, so its SCIM connection must exist first.
		if err := h.prepareSCIMSetup(ctx, authProvider, notConfigured, stagedSecrets); err != nil {
			return err
		}
		if err := h.gatewayClient.UpsertCredential(ctx, gatewaytypes.Credential{
			Context: system.ReplacementAuthProviderCredentialContext,
			Name:    authProvider.Name,
			Secrets: stagedSecrets,
		}); err != nil {
			return fmt.Errorf("stage credential for auth provider %q: %w", authProvider.Name, err)
		}

	case v1.ProviderDesiredStateUnstaged:
		// Staging without directory credentials created a SCIM connection. A staged provider's connection never has a
		// bearer token, so it cannot have been set up in the identity provider, and it goes with the staging. It goes
		// first, so that a retry after a failure still finds the staging to discard.
		deletedConn, err := h.gatewayClient.DeleteStagedSCIMConnection(ctx, gateway.AuthProviderRef{
			Namespace: authProvider.Namespace,
			Name:      authProvider.Name,
		})
		if err != nil {
			return err
		}
		if deletedConn != nil {
			slog.Info("Deleted the SCIM connection of an unstaged auth provider", "authProvider", authProvider.Name, "connection", deletedConn.ConnectionID)
		}
		// The verification sign-in ran through the staged provider, which may have created its tables and recorded the
		// signed-in user's groups. They are dropped before the staged credential, so that a retry after a failure
		// still finds the staging and drops them again. A switch interrupted after promoting the staged credential
		// leaves the provider with an active credential of its own as well as the staged one; its tables then hold the
		// live sessions and groups, and stay. The provider's own credential decides, not which provider the dispatcher
		// reports as configured, which may still be the outgoing one, and an error keeps the tables.
		active, err := h.hasActiveCredential(ctx, authProvider)
		if err != nil {
			return err
		}
		if !active {
			staged, err := h.gatewayClient.HasCredential(ctx, []string{system.ReplacementAuthProviderCredentialContext}, authProvider.Name)
			if err != nil {
				return fmt.Errorf("check for the staged configuration of auth provider %q: %w", authProvider.Name, err)
			}
			if staged {
				if err := dropAuthProviderTables(authProvider, h.postgresDSN); err != nil {
					return err
				}
			}
		}
		deleted, err := h.gatewayClient.DeleteCredential(ctx, system.ReplacementAuthProviderCredentialContext, authProvider.Name)
		if err != nil {
			return fmt.Errorf("discard staged configuration for auth provider %q: %w", authProvider.Name, err)
		}
		if !deleted {
			return terminalf("no staged configuration for auth provider %q", authProvider.Name)
		}

	case v1.ProviderDesiredStateMigrated:
		if err := h.enableSCIM(ctx, client, authProvider); err != nil {
			return err
		}

	default:
		// Deconfiguring would leave the staging in place without what it set up, such as its SCIM connection, so a
		// verification sign-in would ask a provider staged without directory credentials for groups.
		staged, err := h.gatewayClient.HasCredential(ctx, []string{system.ReplacementAuthProviderCredentialContext}, authProvider.Name)
		if err != nil {
			return fmt.Errorf("check for the staged configuration of auth provider %q: %w", authProvider.Name, err)
		}
		if staged {
			return terminalf("%q is staged as a replacement. Discard the staged switch instead", authProvider.Name)
		}
		if err := h.deconfigureAuthProvider(ctx, client, authProvider); err != nil {
			return err
		}
	}

	if err := provider.SetAuthProviderConfiguredStatus(ctx, h.gatewayClient, h.entitlementProvider, &authProvider); err != nil {
		return fmt.Errorf("recompute auth provider %q status: %w", authProvider.Name, err)
	}
	if err := client.Status().Update(ctx, &authProvider); err != nil {
		return fmt.Errorf("update auth provider %q status: %w", authProvider.Name, err)
	}
	return nil
}

// prepareSCIMSetup applies the SCIM rules of an auth provider that is being configured or staged with secrets, and
// changes secrets to what the provider stores. configured reports whether the provider is already configured. The
// rules are setup.CheckConfiguration's, which the API applies too. A configuration that omits the directory
// parameters of a provider that is not configured creates the SCIM connection here, before the provider's credential
// exists.
//
// The provider's stored configuration is never decrypted here: a change must apply even when it cannot be, such as
// after the encryption key changed. The API checked the secrets against it, so they stand for it.
func (h *Handler) prepareSCIMSetup(ctx context.Context, authProvider v1.AuthProvider, configured func() (bool, error), secrets map[string]string) error {
	_, scimSetup, err := setup.CheckConfiguration(ctx, h.gatewayClient, authProvider, configured, func() (map[string]string, error) {
		return maps.Clone(secrets), nil
	}, secrets)
	if refused, ok := errors.AsType[*setup.ConfigurationError](err); ok {
		return terminalf("%s", refused.Message)
	} else if err != nil {
		return err
	}
	if scimSetup != setup.SetupSCIMFirst {
		return nil
	}

	displayName := cmp.Or(authProvider.Spec.Name, authProvider.Name)
	conn, err := setup.EnsureSCIMFirstConnection(ctx, h.storage, h.gatewayClient, authProvider, secrets)
	if ineligible, ok := errors.AsType[*setup.IneligibleError](err); ok {
		return terminalf("%s", ineligible.Error())
	} else if residual, ok := errors.AsType[*setup.ResidualGroupDataError](err); ok {
		return terminalConflictf("%s", residual.Error())
	} else if pending, ok := errors.AsType[*setup.CleanupPendingError](err); ok {
		return terminalf("%s is still being deconfigured (%s); wait for its cleanup to finish before configuring it again", displayName, pending.CleanupName)
	} else if err != nil {
		return fmt.Errorf("set up SCIM for auth provider %q: %w", authProvider.Name, err)
	}
	slog.Info("Set up SCIM provisioning for an auth provider configured without directory credentials", "authProvider", authProvider.Name, "connection", conn.ID)
	return nil
}

// enableSCIM creates the SCIM connection that permanently replaces the login-time directory synchronization of the
// configured auth provider. The caller issues the connection's token and deletes the provider's unreferenced groups
// once the change is applied.
//
// Only the configured provider synchronizes its directory, and a staged replacement would deconfigure it. Both are
// checked here, under the serialization of provider configuration changes, so that no switch, and no auth provider
// cleanup that a switch creates, can interleave with the connection's creation.
func (h *Handler) enableSCIM(ctx context.Context, client kclient.Client, authProvider v1.AuthProvider) error {
	displayName := cmp.Or(authProvider.Spec.Name, authProvider.Name)

	configuredProvider, err := h.dispatcher.GetConfiguredAuthProvider(ctx)
	if err != nil {
		return fmt.Errorf("get configured auth provider: %w", err)
	}
	if configuredProvider != authProvider.Name {
		return terminalf("SCIM can only be enabled for the configured auth provider, and %s is not configured", displayName)
	}
	stagedProvider, err := h.dispatcher.GetStagedAuthProvider(ctx)
	if err != nil {
		return fmt.Errorf("get staged auth provider: %w", err)
	}
	if stagedProvider != "" {
		stagedName := stagedProvider
		var staged v1.AuthProvider
		if err := client.Get(ctx, kclient.ObjectKey{Namespace: authProvider.Namespace, Name: stagedProvider}, &staged); err == nil {
			stagedName = cmp.Or(staged.Spec.Name, staged.Name)
		}
		return terminalf("a switch to %s is staged. Complete or discard it first", stagedName)
	}

	conn, err := setup.EnableConnection(ctx, h.storage, h.gatewayClient, authProvider)
	if blocked, ok := errors.AsType[*setup.EnableBlockedError](err); ok {
		return terminalf("%s", blocked.Error())
	} else if err != nil {
		return fmt.Errorf("enable SCIM for auth provider %q: %w", authProvider.Name, err)
	}
	slog.Info("Enabled SCIM for an auth provider that synchronized its directory at sign-in", "authProvider", authProvider.Name, "connection", conn.ID)
	return nil
}

// notConfigured is the configured check of a provider that is being staged or switched to, which is never the
// configured provider.
func notConfigured() (bool, error) {
	return false, nil
}

// hasActiveCredential reports whether an auth provider holds an active configuration. It does not decrypt the
// credential, so a credential that cannot be decrypted still counts.
func (h *Handler) hasActiveCredential(ctx context.Context, authProvider v1.AuthProvider) (bool, error) {
	active, err := h.gatewayClient.HasCredential(ctx, []string{authProvider.Name, system.GenericAuthProviderCredentialContext}, authProvider.Name)
	if err != nil {
		return false, fmt.Errorf("check whether auth provider %q is configured: %w", authProvider.Name, err)
	}
	return active, nil
}

func (h *Handler) deconfigureAuthProvider(ctx context.Context, client kclient.Client, authProvider v1.AuthProvider) error {
	var cleanup *v1.AuthProviderCleanup
	if authProvider.Spec.GroupIDPrefix != "" {
		var err error
		cleanup, err = ensureAuthProviderCleanup(ctx, client, authProvider)
		if err != nil {
			return err
		}
	}

	if err := deleteResolvedCredential(ctx, h.gatewayClient, []string{authProvider.Name, system.GenericAuthProviderCredentialContext}, authProvider.Name); err != nil {
		return fmt.Errorf("remove credential for auth provider %q: %w", authProvider.Name, err)
	}

	// A provider that SCIM manages loses its SCIM connection, with everything SCIM wrote and its groups, as any
	// deconfigured provider loses its groups. Its users are kept, and those that SCIM disabled stay disabled until an
	// administrator enables them. The credential goes first, so that no sign-in that starts afterwards is served by the
	// provider, which without its connection would create users that SCIM never provisioned. A sign-in that read the
	// configured provider just before the credential went can still finish after the connection is gone; that is one
	// request, and the provider is not configured for the next. The cleanup then removes the groups from access
	// policies and reconciles the provider's users.
	deletedConn, err := h.gatewayClient.DeleteAuthProviderSCIMConnection(ctx, gateway.AuthProviderRef{
		Namespace: authProvider.Namespace,
		Name:      authProvider.Name,
	})
	if err != nil {
		return err
	}
	if deletedConn != nil {
		slog.Info("Deleted the SCIM connection of a deconfigured auth provider", "authProvider", authProvider.Name, "connection", deletedConn.ConnectionID)
	}

	if authProvider.Name == localauth.ProviderName {
		if err := h.gatewayClient.DeleteAllLocalAuthSessions(ctx); err != nil {
			return fmt.Errorf("delete local auth sessions: %w", err)
		}
	}
	if err := dropAuthProviderTables(authProvider, h.postgresDSN); err != nil {
		return err
	}

	if cleanup != nil {
		if err := markAuthProviderCleanupReady(ctx, client, cleanup.Name); err != nil {
			return err
		}
	}
	return nil
}

func deleteResolvedCredential(ctx context.Context, gatewayClient *gateway.Client, contexts []string, credentialName string) error {
	credential, err := gatewayClient.RevealCredential(ctx, contexts, credentialName)
	if err != nil {
		if errors.As(err, &gateway.CredentialNotFoundError{}) {
			return nil
		}
		return err
	}
	_, err = gatewayClient.DeleteCredential(ctx, credential.Context, credentialName)
	return err
}

func ensureAuthProviderCleanup(ctx context.Context, client kclient.Client, authProvider v1.AuthProvider) (*v1.AuthProviderCleanup, error) {
	cleanupName := name.SafeConcatName(system.AuthProviderCleanupPrefix, authProvider.Name)
	var cleanup v1.AuthProviderCleanup
	if err := client.Get(ctx, kclient.ObjectKey{Namespace: authProvider.Namespace, Name: cleanupName}, &cleanup); err == nil {
		if cleanup.Spec.AuthProviderName != authProvider.Name || cleanup.Spec.GroupIDPrefix != authProvider.Spec.GroupIDPrefix {
			return nil, fmt.Errorf("auth provider cleanup %q does not match auth provider %q", cleanupName, authProvider.Name)
		}
		return &cleanup, nil
	} else if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("get auth provider cleanup %q: %w", cleanupName, err)
	}

	cleanup = v1.AuthProviderCleanup{
		Name:      cleanupName,
		Namespace: authProvider.Namespace,
		Spec: v1.AuthProviderCleanupSpec{
			AuthProviderName: authProvider.Name,
			GroupIDPrefix:    authProvider.Spec.GroupIDPrefix,
		},
	}
	if err := client.Create(ctx, &cleanup); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return ensureAuthProviderCleanup(ctx, client, authProvider)
		}
		return nil, fmt.Errorf("persist cleanup intent for auth provider %q: %w", authProvider.Name, err)
	}
	return &cleanup, nil
}

func markAuthProviderCleanupReady(ctx context.Context, client kclient.Client, cleanupName string) error {
	var cleanup v1.AuthProviderCleanup
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := client.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: cleanupName}, &cleanup); err != nil {
			return err
		}
		if cleanup.Spec.Ready {
			return nil
		}
		cleanup.Spec.Ready = true
		return client.Update(ctx, &cleanup)
	})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("mark auth provider cleanup %q ready: %w", cleanupName, err)
	}
	return nil
}

func dropAuthProviderTables(authProvider v1.AuthProvider, postgresDSN string) error {
	if postgresDSN == "" || authProvider.Spec.PostgresTablePrefix == "" {
		return nil
	}
	db, err := gorm.Open(postgres.Open(postgresDSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return fmt.Errorf("connect to postgres for auth provider cleanup: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("get postgres connection for auth provider cleanup: %w", err)
	}
	defer sqlDB.Close()

	tablePrefix := authProvider.Spec.PostgresTablePrefix
	if err := db.Exec("DROP TABLE IF EXISTS " + tablePrefix + "sessions;").Error; err != nil {
		return fmt.Errorf("drop auth provider sessions table: %w", err)
	}
	if err := db.Exec("DROP TABLE IF EXISTS " + tablePrefix + "session_locks;").Error; err != nil {
		return fmt.Errorf("drop auth provider session locks table: %w", err)
	}
	// Providers whose identity provider has no directory API, such as PingFederate, record the groups they see at
	// sign-in in these tables. Memberships reference users, so they are dropped first.
	for _, table := range []string{"directory_memberships", "directory_users"} {
		if err := db.Exec("DROP TABLE IF EXISTS " + tablePrefix + table + ";").Error; err != nil {
			return fmt.Errorf("drop auth provider %s table: %w", table, err)
		}
	}
	return nil
}

func EnsureDaemonSync(ctx context.Context, client kclient.Client) error {
	sync := &v1.ProviderSync{
		Name:      system.ProviderSyncName,
		Namespace: system.DefaultNamespace,
	}
	if err := client.Create(ctx, sync); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("ensure provider daemon sync: %w", err)
	}
	return nil
}

// CleanupOrphanedStagedCredentials deletes old staged credentials that are not
// referenced by an existing ProviderConfigurationChange.
func CleanupOrphanedStagedCredentials(ctx context.Context, client kclient.Client, gatewayClient *gateway.Client, now time.Time, gracePeriod time.Duration) error {
	var changes v1.ProviderConfigurationChangeList
	if err := client.List(ctx, &changes); err != nil {
		return fmt.Errorf("list provider configuration changes: %w", err)
	}

	referencedCredentials := make(map[string]struct{}, len(changes.Items))
	for _, change := range changes.Items {
		if change.Spec.StagedCredentialName != "" {
			referencedCredentials[change.Spec.StagedCredentialName] = struct{}{}
		}
	}

	credentials, err := gatewayClient.ListCredentials(ctx, gateway.ListCredentialsOptions{
		CredentialContexts: []string{system.StagedProviderCredentialContext},
	})
	if err != nil {
		return fmt.Errorf("list staged provider credentials: %w", err)
	}

	cutoff := now.Add(-gracePeriod)
	var cleanupErrors []error
	for _, credential := range credentials {
		if _, ok := referencedCredentials[credential.Name]; ok || credential.CreatedAt.After(cutoff) {
			continue
		}
		if _, err := gatewayClient.DeleteCredential(ctx, system.StagedProviderCredentialContext, credential.Name); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("delete orphaned staged provider credential %q: %w", credential.Name, err))
		}
	}
	return errors.Join(cleanupErrors...)
}

func (h *Handler) advanceDaemonSync(ctx context.Context, client kclient.Client, change *v1.ProviderConfigurationChange) error {
	return AdvanceDaemonRevision(ctx, client, change.Spec.ProviderType, change.Namespace, change.Spec.ProviderName)
}

// AdvanceDaemonRevision bumps a provider's revision so every replica drops its daemon and restarts
// it with the current configuration on the next request.
func AdvanceDaemonRevision(ctx context.Context, client kclient.Client, providerType v1.ProviderType, namespace, providerName string) error {
	_, err := advanceRevision(ctx, client, providerType, namespace, providerName)
	return err
}

func advanceRevision(ctx context.Context, client kclient.Client, providerType v1.ProviderType, namespace, providerName string) (int64, error) {
	if err := EnsureDaemonSync(ctx, client); err != nil {
		return 0, err
	}
	revisionKey := providerDaemonRevisionKey(providerType, namespace, providerName)
	var (
		daemonSync v1.ProviderSync
		advanced   int64
	)
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := client.Get(ctx, kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: system.ProviderSyncName}, &daemonSync); err != nil {
			// EnsureDaemonSync above created the singleton if it was missing, so
			// anything failing here is worth requeuing the whole change for.
			return err
		}
		if daemonSync.Spec.Revisions == nil {
			daemonSync.Spec.Revisions = make(map[string]v1.ProviderRevision)
		}
		revision := daemonSync.Spec.Revisions[revisionKey]
		revision.ProviderType = providerType
		revision.ProviderNamespace = namespace
		revision.ProviderName = providerName
		revision.Revision++
		daemonSync.Spec.Revisions[revisionKey] = revision
		advanced = revision.Revision
		return client.Update(ctx, &daemonSync)
	})
	if err != nil {
		return 0, fmt.Errorf("advance provider daemon sync: %w", err)
	}
	return advanced, nil
}

func providerDaemonRevisionKey(providerType v1.ProviderType, namespace, providerName string) string {
	return fmt.Sprintf("%s/%s/%s", providerType, namespace, providerName)
}
