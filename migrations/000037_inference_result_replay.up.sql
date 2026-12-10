-- Store the provider result with settlement so an ambiguous client retry can replay
-- a successfully charged invocation without dispatching the model a second time.
ALTER TABLE inference_reservations
    ADD COLUMN result jsonb,
    ADD CONSTRAINT inference_reservations_result_object
        CHECK (result IS NULL OR (jsonb_typeof(result) = 'object' AND status = 'settled'));
