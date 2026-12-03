package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/api/server/audit"
	"github.com/obot-platform/obot/pkg/api/server/requestinfo"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	"github.com/obot-platform/obot/pkg/recovery"
)

const (
	maxRecoveryExchangeBodyBytes = 16 << 10
	recoveryGrantsWindow         = 14 * 24 * time.Hour
)

type RecoveryHandler struct {
	svc *recovery.Service
}

type recoveryExchangeRequest struct {
	Grant string `json:"grant"`
}

type recoveryExchangeResponse struct {
	ExpiresAt types.Time `json:"expiresAt"`
}

func NewRecoveryHandler(svc *recovery.Service) *RecoveryHandler {
	return &RecoveryHandler{svc: svc}
}

// Every refusal gets the same 403; only the log says why.
func (h *RecoveryHandler) Exchange(req api.Context) error {
	sourceIP := requestinfo.GetSourceIP(req.Request)

	var body recoveryExchangeRequest
	data, err := req.Body(api.BodyOptions{MaxBytes: maxRecoveryExchangeBodyBytes})
	if err != nil || json.Unmarshal(data, &body) != nil || body.Grant == "" {
		return h.refuse(req, sourceIP, errors.New("malformed request body"))
	}

	session, err := h.svc.Exchange(req.Context(), body.Grant, sourceIP)
	if errors.Is(err, recovery.ErrInvalidGrant) || errors.Is(err, gateway.ErrRecoveryGrantRejected) {
		return h.refuse(req, sourceIP, err)
	} else if err != nil {
		return err
	}

	if entry := audit.EntryFromContext(req.Context()); entry != nil {
		entry.RecoveryGrantID = session.Claims.ID
		entry.RecoveryActor = session.Claims.Actor
		entry.RecoveryReason = session.Claims.Reason
	}
	slog.Info("Exchanged a support recovery grant", "grantID", session.Claims.ID, "actor", session.Claims.Actor, "sourceIP", sourceIP)

	h.svc.SetSessionCookie(req.ResponseWriter, session.Token)
	return req.WriteCode(recoveryExchangeResponse{ExpiresAt: *types.NewTime(session.ExpiresAt)}, http.StatusOK)
}

func (h *RecoveryHandler) Finish(req api.Context) error {
	hadCookie, err := h.svc.Finish(req.ResponseWriter, req.Request, req.User, "finished")
	if err != nil {
		return err
	}
	if !hadCookie {
		return types.NewErrHTTP(http.StatusForbidden, "only a support recovery session can finish recovery")
	}
	req.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *RecoveryHandler) GetSettings(req api.Context) error {
	disabled, err := req.GatewayClient.SupportRecoveryDisabled(req.Context())
	if err != nil {
		return err
	}
	return req.Write(types.RecoverySettings{Enabled: !disabled})
}

func (h *RecoveryHandler) UpdateSettings(req api.Context) error {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := req.Read(&body); err != nil || body.Enabled == nil {
		return types.NewErrBadRequest("a body with enabled set to true or false is required")
	}
	if err := req.GatewayClient.SetSupportRecoveryDisabled(req.Context(), !*body.Enabled, time.Now()); err != nil {
		return err
	}
	slog.Info("Changed the support recovery setting", "enabled", *body.Enabled, "userID", req.User.GetUID())
	return req.Write(types.RecoverySettings{Enabled: *body.Enabled})
}

func (h *RecoveryHandler) ListGrants(req api.Context) error {
	records, err := req.GatewayClient.RecentRecoveryGrants(req.Context(), time.Now().Add(-recoveryGrantsWindow))
	if err != nil {
		return err
	}
	items := make([]types.RecoveryGrant, 0, len(records))
	for _, record := range records {
		items = append(items, types.RecoveryGrant{
			ID:          record.ID,
			Email:       record.Email,
			Actor:       record.Actor,
			Reason:      record.Reason,
			ExchangedAt: *types.NewTime(record.ExchangedAt),
		})
	}
	return req.Write(types.RecoveryGrantList{Items: items})
}

func (h *RecoveryHandler) refuse(req api.Context, sourceIP string, reason error) error {
	slog.Warn("Refused a support recovery grant", "reason", reason.Error(), "sourceIP", sourceIP)
	return types.NewErrHTTP(http.StatusForbidden, apiMessage(req, "recovery_grant_refused"))
}
