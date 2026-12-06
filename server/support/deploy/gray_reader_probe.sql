START TRANSACTION READ ONLY;
SELECT id, status, deleted_at, quota FROM users LIMIT 0;
SELECT execution_id, request_id, public_model, user_id, started_at FROM ztapi_health_requests LIMIT 0;
SELECT id, execution_id, request_id, public_model, completed_at, result, reason, http_status,
       result_valid, source, stale_generation FROM ztapi_health_events LIMIT 0;
SELECT id, request_id, user_id, public_model, created_at, status, operation_id, initial_reserved_quota,
       reserved_quota, charged_quota, token_charged_quota, refunded_quota, last_ledger_id
       FROM ztapi_request_settlements LIMIT 0;
SELECT id, delta, idempotency_key, source_type, user_id, request_id FROM balance_ledgers LIMIT 0;
ROLLBACK;
