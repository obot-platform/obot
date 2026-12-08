package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/server/requestinfo"
	"github.com/obot-platform/obot/pkg/auth"
	"github.com/obot-platform/obot/pkg/recovery"
)

type recoveryExchangeRequest struct {
	Grant string `json:"grant"`
}

type RecoveryHandler struct {
	service *recovery.Service
	secure  bool
}

// NewRecoveryHandler returns the support recovery handler. service is nil when support recovery is off. serverURL decides
// whether the session cookie is secure.
func NewRecoveryHandler(service *recovery.Service, serverURL string) *RecoveryHandler {
	return &RecoveryHandler{
		service: service,
		secure:  strings.HasPrefix(serverURL, "https://"),
	}
}

// RegisterRoutes registers the routes with handle. With support recovery off, it registers none.
func (h *RecoveryHandler) RegisterRoutes(handle func(pattern string, f api.HandlerFunc)) {
	if h.service == nil {
		return
	}

	handle("POST /api/recovery/exchange", h.Exchange)
	handle("POST /api/recovery/sign-out", h.SignOut)
}

// Exchange trades a recovery grant for a recovery session cookie. Every failure gets the same 403.
func (h *RecoveryHandler) Exchange(req api.Context) error {
	var body recoveryExchangeRequest
	if err := req.Read(&body); err != nil || body.Grant == "" {
		return types.NewErrHTTP(http.StatusForbidden, apiMessage(req, "recovery_invalid_link"))
	}

	ip := requestinfo.GetSourceIP(req.Request)
	token, expiresAt, err := h.service.Exchange(req.Context(), body.Grant, ip)
	if err != nil {
		if errors.Is(err, recovery.ErrInvalidGrant) {
			slog.Warn("Refused a support recovery grant", "sourceIP", ip, "error", err)
		} else {
			slog.Error("Failed to exchange a support recovery grant", "error", err)
		}
		return types.NewErrHTTP(http.StatusForbidden, apiMessage(req, "recovery_invalid_link"))
	}

	http.SetCookie(req.ResponseWriter, auth.NewRecoverySessionCookie(token, expiresAt, h.secure))
	// The API audit log records an entry only when the status is written.
	req.WriteHeader(http.StatusOK)
	return nil
}

// SignOut ends the caller's recovery session and clears its cookie. Any caller may, so a browser whose session already
// expired can still clear it. Finish recovery then signs the browser out of anything else at /oauth2/sign_out.
func (h *RecoveryHandler) SignOut(req api.Context) error {
	if token := auth.RecoverySessionToken(req.Request, h.secure); token != "" {
		if err := h.service.SignOut(req.Context(), token); err != nil {
			return err
		}
	}
	auth.ClearRecoverySessionCookie(req.ResponseWriter, h.secure)
	req.WriteHeader(http.StatusNoContent)
	return nil
}

