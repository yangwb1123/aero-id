package migrate

import (
	"fmt"

	"gorm.io/gorm"
)

const MinSyncProjectionVisibilityVersion uint64 = 76

// VerifySyncProjectionVisibility extends startup compatibility only for cells
// that enable exact local projection visibility.
func VerifySyncProjectionVisibility(db *gorm.DB, enabled bool) error {
	if !enabled {
		return nil
	}
	if err := RequireVersion(db, MinSyncProjectionVisibilityVersion); err != nil {
		return err
	}
	return verifySyncProjectionVisibilitySchema(db)
}

func (m *Migrator) VerifySyncProjectionVisibility(enabled bool) error {
	return VerifySyncProjectionVisibility(m.db, enabled)
}

func verifySyncProjectionVisibilitySchema(db *gorm.DB) error {
	columnShape, err := syncProjectionVisibilityColumns(db)
	if err != nil {
		return fmt.Errorf("check sync projection visibility columns and constraints: %w", err)
	}
	guardShape, err := syncProjectionVisibilityGuards(db)
	if err != nil {
		return fmt.Errorf("check sync projection visibility database guards: %w", err)
	}
	if !columnShape || !guardShape {
		return fmt.Errorf("sync projection visibility schema is incompatible (columns_ok=%t guards_ok=%t); run 'migrate up' before enabling it",
			columnShape, guardShape)
	}
	return nil
}

const syncProjectionReceiptColumns = `{
    "job_id":["uuid",null],"source":["text",null],"execution_attempt":["integer",null],"request_sha256":["text",null],
    "home_region":["text",null],"writer_epoch":["bigint",null],"outcome":["text",null],"refs":["jsonb",null],
    "sealed_at":["timestamp with time zone","clock_timestamp()"]
}`

var syncProjectionReceiptConstraints = []string{
	"pk_sync_summary_application_receipts:PRIMARY KEY (job_id, source, execution_attempt)",
	"fk_sync_summary_application_replay:FOREIGN KEY (job_id, source, execution_attempt) " +
		"REFERENCES sync_job_summary_replays(job_id, source, execution_attempt) ON DELETE CASCADE",
	"ck_sync_summary_application_digest:CHECK ((request_sha256 ~ '^[0-9a-f]{64}$'::text))",
	"ck_sync_summary_application_region:CHECK ((home_region <> ''::text))",
	"ck_sync_summary_application_epoch:CHECK ((writer_epoch >= 0))",
	"ck_sync_summary_application_outcome:CHECK ((outcome = ANY (ARRAY['applied'::text, 'stale_ignored'::text, 'incomplete'::text, 'reconciled'::text])))",
	"ck_sync_summary_application_refs:CHECK (valid_sync_summary_application_refs(refs))",
	"ck_sync_summary_application_no_write:CHECK (((outcome = ANY (ARRAY['applied'::text, 'reconciled'::text])) OR (refs = '[]'::jsonb)))",
}

func syncProjectionVisibilityColumns(db *gorm.DB) (bool, error) {
	var valid bool
	err := db.Raw(`SELECT EXISTS (
    SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'account_snapshots'
    AND column_name = 'local_revision' AND data_type = 'uuid' AND is_nullable = 'YES'
    AND column_default IS NULL AND is_generated = 'NEVER' AND is_identity = 'NO'
) AND EXISTS (
    SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'sync_job_summary_application_receipts'
    GROUP BY table_schema, table_name HAVING bool_and(is_nullable = 'NO' AND is_generated = 'NEVER' AND is_identity = 'NO')
    AND jsonb_object_agg(column_name, jsonb_build_array(data_type, column_default)) = ?::jsonb
) AND (
    SELECT count(*) FROM pg_constraint WHERE conrelid = to_regclass('public.sync_job_summary_application_receipts')
    AND convalidated AND NOT condeferrable AND conname || ':' || replace(pg_get_constraintdef(oid), 'public.', '') IN ?
) = ?`, syncProjectionReceiptColumns, syncProjectionReceiptConstraints, len(syncProjectionReceiptConstraints)).Scan(&valid).Error
	return valid, err
}

// These hashes pin the exact bodies in migration 000076. Catalog checks also
// verify where, when and under which privilege each function runs.
const (
	assignSnapshotRevisionSHA = "f86f3bc7e5ff6bbf11ff437fa2beef21e2c039c22dc7ceb6fde616194f4e61cb"
	protectProjectionSealSHA  = "0e3b3a4598d55a4b6b358d51e7e2978ffac4b4727108cb0e94a2625857fb866c"
	validateProjectionRefsSHA = "217cc9841253cfb97d99e29364591437ece409cd4ddd3ddb97a7492fd079b710"
)

func syncProjectionVisibilityGuards(db *gorm.DB) (bool, error) {
	var valid bool
	err := db.Raw(`WITH expected(relation, trigger_name, trigger_type, function_name, source_hash) AS (VALUES
    ('public.account_snapshots', 'account_snapshot_local_revision_guard', 23, 'assign_account_snapshot_local_revision', ?),
    ('public.sync_job_summary_application_receipts', 'sync_summary_application_receipt_guard', 27,
        'protect_sync_summary_application_receipt', ?)
), functions AS (
    SELECT p.*, encode(sha256(convert_to(p.prosrc, 'UTF8')), 'hex') AS source_hash
    FROM pg_proc p JOIN pg_language l ON l.oid = p.prolang
    WHERE p.pronamespace = 'public'::regnamespace AND l.lanname = 'plpgsql'
    AND p.prokind = 'f' AND NOT p.prosecdef AND p.proconfig IS NULL
)
SELECT (SELECT count(*) FROM expected e
    JOIN pg_trigger t ON t.tgrelid = to_regclass(e.relation) AND t.tgname = e.trigger_name AND t.tgtype = e.trigger_type
    JOIN functions p ON p.oid = t.tgfoid AND p.proname = e.function_name AND p.source_hash = e.source_hash
    WHERE NOT t.tgisinternal AND t.tgenabled = 'A' AND t.tgnargs = 0 AND t.tgqual IS NULL AND t.tgattr::text = ''
    AND p.pronargs = 0 AND p.prorettype = 'trigger'::regtype
) = 2 AND EXISTS (SELECT 1 FROM functions p
    WHERE p.proname = 'valid_sync_summary_application_refs' AND p.source_hash = ?
    AND p.pronargs = 1 AND p.proargtypes[0] = 'jsonb'::regtype AND p.prorettype = 'boolean'::regtype
    AND p.proisstrict AND p.provolatile = 'i'
)`, assignSnapshotRevisionSHA, protectProjectionSealSHA, validateProjectionRefsSHA).Scan(&valid).Error
	return valid, err
}
