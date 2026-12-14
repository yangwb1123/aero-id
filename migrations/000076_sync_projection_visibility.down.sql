-- Lock the proof table before checking for evidence. The migration runner
-- performs this guard, the DDL and the version change in one transaction.
LOCK TABLE public.sync_job_summary_application_receipts IN ACCESS EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM public.sync_job_summary_application_receipts) THEN
        RAISE EXCEPTION 'refusing to drop sync projection visibility while application receipts exist';
    END IF;
END
$$;

DROP TABLE public.sync_job_summary_application_receipts;
DROP FUNCTION public.protect_sync_summary_application_receipt();
DROP FUNCTION public.valid_sync_summary_application_refs(jsonb);
DROP TRIGGER account_snapshot_local_revision_guard ON public.account_snapshots;
DROP FUNCTION public.assign_account_snapshot_local_revision();
ALTER TABLE public.account_snapshots DROP COLUMN local_revision;
