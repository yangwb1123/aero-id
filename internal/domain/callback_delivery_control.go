package domain

// CallbackDeliveryControlState is the subscription's local delivery setting.
// Revision is positive and identifies the state used for compare-and-set.
type CallbackDeliveryControlState struct {
	SubscriptionID ID
	Paused         bool
	Revision       int64
}
