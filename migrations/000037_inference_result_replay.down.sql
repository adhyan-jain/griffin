ALTER TABLE inference_reservations
    DROP CONSTRAINT inference_reservations_result_object,
    DROP COLUMN result;
