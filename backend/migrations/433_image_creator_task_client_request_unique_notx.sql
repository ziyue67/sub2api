CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_image_creator_tasks_user_client_request
    ON image_creator_tasks (user_id, client_request_id)
    WHERE client_request_id IS NOT NULL;
