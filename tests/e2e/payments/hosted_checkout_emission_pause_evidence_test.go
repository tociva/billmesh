//go:build emission_pause_seed || emission_pause_drain

package payments_test

type emissionPauseEvidence struct {
	Organization  string `json:"organization"`
	CreditPackID  string `json:"credit_pack_id"`
	PurchaseID    string `json:"purchase_id"`
	CheckoutToken string `json:"checkout_token"`
	CheckoutHost  string `json:"checkout_host"`
}
