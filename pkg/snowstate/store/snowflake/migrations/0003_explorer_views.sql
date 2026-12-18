-- Views for Explorer (SPEC §14.4), so a reader sees states, locks and the audit
-- log without any table. A lock is named by a SHA-256 of its ID, which lets
-- lock and write events be matched without handing out the ID itself. Free
-- text (a lock's Info and Path, and its raw LockInfo), the caller's address and
-- the rest of an audit row's DETAIL are left out, because they can hold anything.
CREATE OR REPLACE SECURE VIEW STATE_SUMMARY AS
SELECT STATE_KEY, PROJECT, CURRENT_VERSION_ID, SERIAL, LINEAGE, TF_VERSION, STATE_MD5, SIZE_BYTES,
       CREATED_AT, UPDATED_AT, UPDATED_BY, DELETED_AT
FROM STATES;

CREATE OR REPLACE SECURE VIEW LOCK_SUMMARY AS
SELECT STATE_KEY, SHA2(LOCK_ID, 256) AS LOCK_REF, SOURCE, OPERATION, WHO, TF_VERSION, LOCK_CREATED,
       ACQUIRED_AT, ACQUIRED_BY
FROM LOCKS;

CREATE OR REPLACE SECURE VIEW AUDIT_EVENTS AS
SELECT EVENT_ID, EVENT_TIME, PRINCIPAL, ACTION, STATE_KEY, VERSION_ID, SHA2(LOCK_ID, 256) AS LOCK_REF,
       RESULT, HTTP_STATUS, DETAIL:run_url::VARCHAR AS RUN_URL, DETAIL:repository::VARCHAR AS REPOSITORY
FROM AUDIT_LOG;
