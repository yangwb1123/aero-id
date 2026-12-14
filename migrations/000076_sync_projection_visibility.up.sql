-- Existing snapshots have no local revision until their first post-migration write.
ALTER TABLE public.account_snapshots ADD COLUMN local_revision uuid;

CREATE FUNCTION public.assign_account_snapshot_local_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.local_revision := pg_catalog.gen_random_uuid();
    RETURN NEW;
END
$$;

CREATE TRIGGER account_snapshot_local_revision_guard
    BEFORE INSERT OR UPDATE ON public.account_snapshots
    FOR EACH ROW EXECUTE FUNCTION public.assign_account_snapshot_local_revision();
ALTER TABLE public.account_snapshots ENABLE ALWAYS TRIGGER account_snapshot_local_revision_guard;

CREATE FUNCTION public.valid_sync_summary_application_refs(refs jsonb) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE STRICT AS $$
DECLARE
    entry jsonb;
    dataset_name text;
    seen text[] := ARRAY[]::text[];
    uuid_pattern CONSTANT text := '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$';
    nil_uuid CONSTANT text := '00000000-0000-0000-0000-000000000000';
BEGIN
    IF jsonb_typeof(refs) <> 'array' THEN
        RETURN false;
    END IF;
    IF jsonb_array_length(refs) > 11 THEN
        RETURN false;
    END IF;
    FOR entry IN SELECT value FROM jsonb_array_elements(refs) LOOP
        IF jsonb_typeof(entry) <> 'object' THEN
            RETURN false;
        END IF;
        IF entry - ARRAY['dataset', 'snapshot_id', 'revision'] <> '{}'::jsonb OR
           jsonb_typeof(entry->'dataset') IS DISTINCT FROM 'string' OR
           jsonb_typeof(entry->'snapshot_id') IS DISTINCT FROM 'string' OR
           jsonb_typeof(entry->'revision') IS DISTINCT FROM 'string' THEN
            RETURN false;
        END IF;
        dataset_name := entry->>'dataset';
        IF dataset_name !~ '^[a-z][a-z0-9-]{0,63}\.[a-z][a-z0-9_]{0,62}$' OR dataset_name = ANY(seen) OR
           entry->>'snapshot_id' !~ uuid_pattern OR entry->>'snapshot_id' = nil_uuid OR
           entry->>'revision' !~ uuid_pattern OR entry->>'revision' = nil_uuid THEN
            RETURN false;
        END IF;
        seen := array_append(seen, dataset_name);
    END LOOP;
    RETURN true;
END
$$;

-- The replay request remains the authority for job/source/attempt and binds the
-- seal by digest. A receipt can survive later replacement of its snapshots.
CREATE TABLE public.sync_job_summary_application_receipts (
    job_id            uuid NOT NULL,
    source            text NOT NULL,
    execution_attempt int NOT NULL,
    request_sha256    text NOT NULL,
    home_region       text NOT NULL,
    writer_epoch      bigint NOT NULL,
    outcome           text NOT NULL,
    refs              jsonb NOT NULL,
    sealed_at         timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT pk_sync_summary_application_receipts PRIMARY KEY (job_id, source, execution_attempt),
    CONSTRAINT fk_sync_summary_application_replay FOREIGN KEY (job_id, source, execution_attempt)
        REFERENCES public.sync_job_summary_replays (job_id, source, execution_attempt) ON DELETE CASCADE,
    CONSTRAINT ck_sync_summary_application_digest CHECK (request_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT ck_sync_summary_application_region CHECK (home_region <> ''),
    CONSTRAINT ck_sync_summary_application_epoch CHECK (writer_epoch >= 0),
    CONSTRAINT ck_sync_summary_application_outcome CHECK (outcome IN ('applied', 'stale_ignored', 'incomplete', 'reconciled')),
    CONSTRAINT ck_sync_summary_application_refs CHECK (public.valid_sync_summary_application_refs(refs)),
    CONSTRAINT ck_sync_summary_application_no_write CHECK (outcome IN ('applied', 'reconciled') OR refs = '[]'::jsonb)
);

CREATE FUNCTION public.protect_sync_summary_application_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' AND NOT EXISTS (
        SELECT 1 FROM public.sync_job_summary_replays
        WHERE job_id = OLD.job_id AND source = OLD.source AND execution_attempt = OLD.execution_attempt
    ) THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'sync summary application receipts are append-only';
END
$$;

CREATE TRIGGER sync_summary_application_receipt_guard
    BEFORE UPDATE OR DELETE ON public.sync_job_summary_application_receipts
    FOR EACH ROW EXECUTE FUNCTION public.protect_sync_summary_application_receipt();
ALTER TABLE public.sync_job_summary_application_receipts ENABLE ALWAYS TRIGGER sync_summary_application_receipt_guard;
