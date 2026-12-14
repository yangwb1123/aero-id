package migrate

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

const MinCallbackSubscriptionDeliveryControlVersion uint64 = 77

// VerifyCallbackSubscriptionDeliveryControl reports whether worker enforcement
// must use the pause columns. Once installed, enforcement stays on even when
// management writes are disabled. Incomplete installations fail closed.
func VerifyCallbackSubscriptionDeliveryControl(db *gorm.DB, requested bool) (bool, error) {
	version, err := CurrentVersion(db)
	if err != nil {
		return false, err
	}
	if version < MinCallbackSubscriptionDeliveryControlVersion {
		if requested {
			return false, errors.New(schemaVersionMessage(version, MinCallbackSubscriptionDeliveryControlVersion))
		}
		return false, verifyLegacyCallbackSubscriptionDeliveryControl(db)
	}
	if err := RequireVersion(db, MinCallbackSubscriptionDeliveryControlVersion); err != nil {
		return false, err
	}
	if err := verifyCallbackSubscriptionDeliveryControlSchema(db); err != nil {
		return false, err
	}
	return true, nil
}

func (m *Migrator) VerifyCallbackSubscriptionDeliveryControl(requested bool) (bool, error) {
	return VerifyCallbackSubscriptionDeliveryControl(m.db, requested)
}

// Detecting the two columns even without bookkeeping avoids accidentally
// bypassing durable pauses after a manually removed migration record.
func verifyLegacyCallbackSubscriptionDeliveryControl(db *gorm.DB) error {
	var partial bool
	err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_attribute
    WHERE attrelid = to_regclass('public.callback_subscriptions') AND NOT attisdropped
    AND attname IN ('delivery_paused_at','delivery_control_revision'))
  OR EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = to_regclass('public.callback_subscriptions')
    AND tgname = 'callback_subscription_delivery_control_revision_guard')
  OR EXISTS (SELECT 1 FROM pg_proc WHERE pronamespace = 'public'::regnamespace
    AND proname = 'advance_callback_subscription_delivery_control_revision')`).Scan(&partial).Error
	if err != nil {
		return fmt.Errorf("check callback subscription delivery control migration: %w", err)
	}
	if partial {
		return errors.New("callback subscription delivery control schema exists without migration 000077 bookkeeping")
	}
	return nil
}

const callbackSubscriptionRevisionGuard = `
BEGIN
    IF OLD.delivery_control_revision = 9223372036854775807 THEN
        RAISE EXCEPTION 'callback subscription delivery control revision exhausted';
    END IF;
    NEW.delivery_control_revision := OLD.delivery_control_revision + 1;
    RETURN NEW;
END;
`

func verifyCallbackSubscriptionDeliveryControlSchema(db *gorm.DB) error {
	var valid bool
	err := db.Raw(`SELECT EXISTS (SELECT 1 FROM information_schema.columns
    WHERE table_schema = 'public' AND table_name = 'callback_subscriptions' AND column_name = 'delivery_paused_at'
    AND data_type = 'timestamp with time zone' AND is_nullable = 'YES' AND column_default IS NULL AND is_generated = 'NEVER')
  AND EXISTS (SELECT 1 FROM information_schema.columns
    WHERE table_schema = 'public' AND table_name = 'callback_subscriptions' AND column_name = 'delivery_control_revision'
    AND data_type = 'bigint' AND is_nullable = 'NO' AND column_default = '1' AND is_generated = 'NEVER' AND is_identity = 'NO')
  AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = to_regclass('public.callback_subscriptions')
    AND conname = 'ck_callback_subscription_delivery_control_revision' AND contype = 'c' AND convalidated
    AND pg_get_constraintdef(oid) = 'CHECK ((delivery_control_revision > 0))')
  AND EXISTS (SELECT 1 FROM pg_trigger t JOIN pg_proc p ON p.oid = t.tgfoid JOIN pg_language l ON l.oid = p.prolang
    WHERE t.tgrelid = to_regclass('public.callback_subscriptions') AND t.tgname = 'callback_subscription_delivery_control_revision_guard'
    AND NOT t.tgisinternal AND t.tgenabled = 'A' AND t.tgtype = 19 AND t.tgnargs = 0 AND t.tgqual IS NULL AND t.tgattr::text = ''
    AND p.pronamespace = 'public'::regnamespace AND p.proname = 'advance_callback_subscription_delivery_control_revision'
    AND p.pronargs = 0 AND p.prorettype = 'trigger'::regtype AND p.prokind = 'f' AND p.provolatile = 'v'
    AND NOT p.prosecdef AND p.proconfig IS NULL AND l.lanname = 'plpgsql' AND p.prosrc = ?)`, callbackSubscriptionRevisionGuard).Scan(&valid).Error
	if err != nil {
		return fmt.Errorf("check callback subscription delivery control schema: %w", err)
	}
	if !valid {
		return errors.New("callback subscription delivery control schema is incompatible; verify migration 000077 before starting")
	}
	return nil
}
