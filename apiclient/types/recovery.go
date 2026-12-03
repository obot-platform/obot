package types

type RecoverySettings struct {
	Enabled bool `json:"enabled"`
}

type RecoveryGrant struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	Actor       string `json:"actor"`
	Reason      string `json:"reason"`
	ExchangedAt Time   `json:"exchangedAt"`
}

type RecoveryGrantList List[RecoveryGrant]
