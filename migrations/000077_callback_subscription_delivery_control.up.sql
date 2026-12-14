-- Delivery pause is independent of activation and verification. Existing
-- subscriptions start unpaused at revision 1 without a row rewrite.
ALTER TABLE public.callback_subscriptions
    ADD COLUMN delivery_paused_at timestamptz,
    ADD COLUMN delivery_control_revision bigint NOT NULL DEFAULT 1,
    ADD CONSTRAINT ck_callback_subscription_delivery_control_revision CHECK (delivery_control_revision > 0);

CREATE FUNCTION public.advance_callback_subscription_delivery_control_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.delivery_control_revision = 9223372036854775807 THEN
        RAISE EXCEPTION 'callback subscription delivery control revision exhausted';
    END IF;
    NEW.delivery_control_revision := OLD.delivery_control_revision + 1;
    RETURN NEW;
END;
$$;

CREATE TRIGGER callback_subscription_delivery_control_revision_guard
    BEFORE UPDATE ON public.callback_subscriptions
    FOR EACH ROW EXECUTE FUNCTION public.advance_callback_subscription_delivery_control_revision();
ALTER TABLE public.callback_subscriptions ENABLE ALWAYS TRIGGER callback_subscription_delivery_control_revision_guard;
