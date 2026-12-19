-- Persist the client-supplied request identity (Idempotency-Key) of an image
-- creator submission so that a retry after a timeout or lost response returns
-- the original task instead of creating and billing a second one.
-- request_fingerprint is the SHA-256 of the normalized request (including the
-- reference image bytes); a reused key with a different fingerprint is a
-- conflict. Rows created without a key keep both columns NULL.
ALTER TABLE image_creator_tasks
    ADD COLUMN IF NOT EXISTS client_request_id VARCHAR(128),
    ADD COLUMN IF NOT EXISTS request_fingerprint VARCHAR(64);

ALTER TABLE image_creator_tasks
    DROP CONSTRAINT IF EXISTS chk_image_creator_tasks_client_request_id;

ALTER TABLE image_creator_tasks
    ADD CONSTRAINT chk_image_creator_tasks_client_request_id
    CHECK (client_request_id IS NULL OR client_request_id ~ '^[A-Za-z0-9._:-]{8,128}$');
