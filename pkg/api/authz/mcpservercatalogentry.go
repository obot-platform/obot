package authz

import (
	"net/http"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/pkg/api/operations"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
)

func (a *Authorizer) checkCatalogEntry(req *http.Request, resources *Resources, u User) (bool, error) {
	if resources.MCPServerCatalogEntryID == "" {
		return true, nil
	}

	var entry v1.MCPServerCatalogEntry
	if err := a.get(req.Context(), router.Key(system.DefaultNamespace, resources.MCPServerCatalogEntryID), &entry); err != nil {
		return false, err
	}

	return operations.CanReadCatalogEntry(req.Context(), u, &entry, a.acrHelper)
}
