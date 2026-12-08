package types

// RecoveryNotice is the most recent support recovery exchange of the notice window, shown to Owners, Admins and
// Auditors. It's empty when there's none.
type RecoveryNotice struct {
	ExchangedAt *Time `json:"exchangedAt,omitempty"`
	// Subject is the email the grant was issued for.
	Subject string `json:"subject,omitempty"`
	// Actor is the support operator who issued the grant.
	Actor string `json:"actor,omitempty"`
	// Reason is the support ticket the grant was issued for.
	Reason string `json:"reason,omitempty"`
}
