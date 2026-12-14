package config

import "testing"

func TestCallbackSubscriptionDeliveryControlIsOptIn(t *testing.T) {
	const flag = "AERO_ID_CALLBACK_SUBSCRIPTION_DELIVERY_CONTROL"
	t.Setenv(flag, "")
	legacy := writeTemp(t, sample)
	enabled := writeTemp(t, sample+"\ncallback: {subscription_delivery_control: true}\n")
	for _, tc := range []struct {
		name, path, env string
		want            bool
	}{
		{"default disabled", legacy, "", false},
		{"file enabled", enabled, "", true},
		{"env enabled without file key", legacy, "true", true},
		{"env disables file setting", enabled, "false", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(flag, tc.env)
			cfg, err := Load(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Callback.SubscriptionDeliveryControl != tc.want {
				t.Fatalf("subscription control = %t, want %t", cfg.Callback.SubscriptionDeliveryControl, tc.want)
			}
		})
	}
	t.Setenv(flag, "not-a-bool")
	if _, err := Load(legacy); err == nil {
		t.Fatal("invalid subscription delivery control configuration was accepted")
	}
}
