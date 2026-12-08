package v1

import (
	"github.com/obot-platform/nah/pkg/fields"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	_ DeleteRefs    = (*OAuthAuthRequest)(nil)
	_ fields.Fields = (*OAuthAuthRequest)(nil)
)

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type OAuthAuthRequest struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              OAuthAuthRequestSpec   `json:"spec"`
	Status            OAuthAuthRequestStatus `json:"status"`
}

// UpstreamOAuthRequirement is owned by an OAuth transaction after temporary ticket handoff.
// It contains no credentials or operation payload; completion is recorded only by the callback.
type UpstreamOAuthRequirement struct {
	Component  string `json:"component"`
	Realm      string `json:"realm,omitempty"`
	ErrorURI   string `json:"errorURI,omitempty"`
	ConnectID  string `json:"connectID"`
	URL        string `json:"url"`
	TargetHash string `json:"targetHash"`
	// RouteRevision is the route of the component when challenged (mcp.ServerConfig.OAuthRouteRevision): only a
	// token authorized for it can meet the requirement.
	RouteRevision    string `json:"routeRevision,omitempty"`
	StatusCode       int    `json:"statusCode"`
	ResourceMetadata string `json:"resourceMetadata,omitempty"`
	Scope            string `json:"scope,omitempty"`
	ErrorCode        string `json:"errorCode,omitempty"`
	ErrorDescription string `json:"errorDescription,omitempty"`
	// TokenFingerprint identifies the upstream token the user held for the component when challenged,
	// empty when there was none, so a later token shows the requirement was met.
	TokenFingerprint string `json:"tokenFingerprint,omitempty"`
	Started          bool   `json:"started,omitempty"`
	// StartedAt is Unix time, used to distinguish in-flight setup from lost pending state.
	StartedAt int64 `json:"startedAt,omitempty"`
	Completed bool  `json:"completed,omitempty"`
	Failed    bool  `json:"failed,omitempty"`
}

type OAuthAuthRequestSpec struct {
	UpstreamOAuth             []UpstreamOAuthRequirement `json:"upstreamOAuth,omitempty"`
	RedirectURI               string                     `json:"redirectURI"`
	State                     string                     `json:"state"`
	ClientID                  string                     `json:"clientID"`
	CodeChallenge             string                     `json:"codeChallenge"`
	Scope                     string                     `json:"scope"`
	CodeChallengeMethod       string                     `json:"codeChallengeMethod"`
	GrantType                 string                     `json:"grantType"`
	Resource                  string                     `json:"resource"`
	HashedAuthCode            string                     `json:"hashedAuthCode"`
	UserID                    uint                       `json:"userID"`
	MCPID                     string                     `json:"mcpID"`
	Audience                  string                     `json:"audience"`
	AuthProviderUserID        string                     `json:"authProviderUserID"`
	AuthProviderNamespace     string                     `json:"authProviderNamespace"`
	AuthProviderName          string                     `json:"authProviderName"`
	ConsentPrepared           bool                       `json:"consentPrepared"`
	ConsentMCPConfigRequired  bool                       `json:"consentMCPConfigRequired"`
	ConsentApproved           bool                       `json:"consentApproved"`
	ConsentMCPAuthRequired    bool                       `json:"consentMCPAuthRequired"`
	ConsentMCPAuthURL         string                     `json:"consentMCPAuthURL"`
	UserHasSecondLevelOAuthed bool                       `json:"userHasSecondLevelOAuthed"`
	ConsentMCPServerName      string                     `json:"consentMCPServerName"`
	ConsentMCPServerURL       string                     `json:"consentMCPServerURL"`
}

type OAuthAuthRequestStatus struct {
	Ok    bool              `json:"ok"`
	Error string            `json:"error"`
	Data  map[string]string `json:"data"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type OAuthAuthRequestList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []OAuthAuthRequest `json:"items"`
}

func (in *OAuthAuthRequest) Has(field string) bool {
	return in.Get(field) != ""
}

func (in *OAuthAuthRequest) Get(field string) string {
	if in != nil {
		switch field {
		case "spec.hashedAuthCode":
			return in.Spec.HashedAuthCode
		}
	}

	return ""
}

func (in *OAuthAuthRequest) FieldNames() []string {
	return []string{"spec.hashedAuthCode"}
}

func (in *OAuthAuthRequest) DeleteRefs() []Ref {
	return []Ref{
		{ObjType: new(OAuthClient), Name: in.Spec.ClientID},
	}
}
