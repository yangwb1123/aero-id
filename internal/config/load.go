package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"
)

// Load reads and validates one immutable process configuration. Secrets may
// arrive through bound environment variables, but never from the YAML file.
func Load(path string) (*Config, error) {
	loader, err := newConfigLoader(path)
	if err != nil {
		return nil, err
	}
	cfg, err := decodeConfig(loader, path)
	if err != nil {
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if cfg.Replication.MaxTerminalAttempts == 0 {
		cfg.Replication.MaxTerminalAttempts = DefaultReplicationMaxTerminalAttempts
	}
	return cfg, nil
}

func newConfigLoader(path string) (*viper.Viper, error) {
	loader := viper.New()
	loader.SetConfigFile(path)
	loader.SetConfigType("yaml")
	loader.SetEnvPrefix("AERO_ID")
	loader.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	loader.AutomaticEnv()
	if err := bindConfigEnvironment(loader); err != nil {
		return nil, err
	}
	return loader, nil
}

func bindConfigEnvironment(loader *viper.Viper) error {
	for _, key := range configEnvironmentKeys() {
		if err := loader.BindEnv(key); err != nil {
			return fmt.Errorf("bind source environment: %w", err)
		}
	}
	return nil
}

func configEnvironmentKeys() []string {
	keys := []string{
		"sources.aero_im.allow_insecure_loopback", "sources.snaplink.allow_insecure_loopback",
		"sources.aero_vault.allow_insecure_loopback", "sources.aero_vault.capabilities.erase",
		"sources.aero_vault.capabilities.operation_status", "sources.snaplink.capabilities.summary",
		"sources.snaplink.capabilities.erase", "sources.snaplink.capabilities.operation_status",
		"sources.snaplink.capabilities.erase_contract_version", "replication.max_terminal_attempts",
		"callback.master_key", "callback.previous_master_keys",
		"callback.secret_envelope_version", "callback.delivery_paused",
		"callback.subscription_delivery_control",
		"callback.protect_held_dead_letters",
		"account.sync_projection_visibility",
		"database.health_max_open_conns",
		"app.node_role",
		"export.encryption_key", "export.audit_framed_artifacts", "export.ciphertext_spool_directory",
	}
	for _, source := range []string{"snaplink", "aero_im", "aero_vault"} {
		for _, setting := range []string{"bearer_token", "oauth_token_url", "oauth_client_id", "oauth_client_secret",
			"oauth_scope", "oauth_resource", "oauth_tls_ca_file", "oauth_tls_cert_file", "oauth_tls_key_file",
			"oauth_tls_server_name", "oauth_tenant_id"} {
			keys = append(keys, "sources."+source+"."+setting)
		}
	}
	for _, source := range []string{"snaplink", "aero_im", "aero_vault"} {
		for _, setting := range []string{"query_max_concurrency", "background_query_max_concurrency", "command_max_concurrency", "health_max_concurrency"} {
			keys = append(keys, "sources."+source+"."+setting)
		}
	}
	return keys
}

func decodeConfig(loader *viper.Viper, path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil || loader.ReadConfig(bytes.NewReader(data)) != nil {
		return nil, errors.New("read config: configuration file is unavailable")
	}
	var document map[string]any
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, errors.New("unmarshal config: configuration contains an invalid or unsupported field")
	}
	if err := rejectSourceSecretConfig(document); err != nil {
		return nil, err
	}
	budgets, err := decodeDatasetFreshnessBudgets(document)
	if err != nil {
		return nil, err
	}
	if budgets != nil {
		// Preserve registered dataset IDs containing dots. Viper treats dots in
		// ordinary YAML map keys as structural separators during UnmarshalExact.
		loader.Set(datasetFreshnessBudgetKey, budgets)
	}
	var cfg Config
	// Do not return mapstructure's raw type error: decoder text can contain a
	// secret, path, or URL. Unknown keys are still rejected by UnmarshalExact.
	if err := loader.UnmarshalExact(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", redactedUnmarshalError(err))
	}
	applySourceEnvironmentOverrides(&cfg)
	return &cfg, nil
}
