-- The migration runner holds this lock through the check, DDL and watermark
-- update, so a concurrent writer cannot create state after the check.
LOCK TABLE public.callback_subscriptions IN ACCESS EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM public.callback_subscriptions
               WHERE delivery_paused_at IS NOT NULL OR delivery_control_revision > 1) THEN
        RAISE EXCEPTION 'refusing to drop callback subscription delivery control with pauses or advanced revisions';
    END IF;
END;
$$;

DROP TRIGGER callback_subscription_delivery_control_revision_guard ON public.callback_subscriptions;
DROP FUNCTION public.advance_callback_subscription_delivery_control_revision();
ALTER TABLE public.callback_subscriptions
    DROP CONSTRAINT ck_callback_subscription_delivery_control_revision,
    DROP COLUMN delivery_control_revision,
    DROP COLUMN delivery_paused_at;
