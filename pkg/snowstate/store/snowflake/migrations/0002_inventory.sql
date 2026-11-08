-- Inventory (SPEC §6.2.1): extracted when a version is written, so nothing
-- that reads it needs the state body. Columns are NULL on versions written
-- before Inventory existed, until snowstate inventory rebuild fills them.
ALTER TABLE STATE_VERSIONS ADD COLUMN IF NOT EXISTS INVENTORY_STATUS VARCHAR(16);
ALTER TABLE STATE_VERSIONS ADD COLUMN IF NOT EXISTS INVENTORY_REASON VARCHAR;
ALTER TABLE STATE_VERSIONS ADD COLUMN IF NOT EXISTS INVENTORY_RULES NUMBER(9,0);
ALTER TABLE STATE_VERSIONS ADD COLUMN IF NOT EXISTS INVENTORY_ROWS NUMBER(9,0);

-- One row per Instance per version. An ordinary table: it is for reading, not
-- locking (D80). Text columns are unbounded, because a value too long for a
-- fixed width would fail the whole state write.
CREATE TABLE IF NOT EXISTS STATE_INSTANCES (
  VERSION_ID     VARCHAR(36)   NOT NULL,
  STATE_KEY      VARCHAR(512)  NOT NULL,
  ADDRESS        VARCHAR       NOT NULL,
  MODE           VARCHAR       NOT NULL,
  RESOURCE_TYPE  VARCHAR       NOT NULL,
  RESOURCE_NAME  VARCHAR       NOT NULL,
  MODULE         VARCHAR,
  PROVIDER       VARCHAR,
  INDEX_KEY      VARCHAR,
  STATUS         VARCHAR,
  DEPOSED        VARCHAR
) CLUSTER BY (STATE_KEY);

CREATE OR REPLACE SECURE VIEW CURRENT_INSTANCES AS
SELECT s.STATE_KEY, s.PROJECT, i.VERSION_ID, s.SERIAL, i.ADDRESS, i.MODE, i.RESOURCE_TYPE, i.RESOURCE_NAME,
       i.MODULE, i.PROVIDER, i.INDEX_KEY, i.STATUS, i.DEPOSED
FROM STATES s
JOIN STATE_INSTANCES i ON i.VERSION_ID = s.CURRENT_VERSION_ID
WHERE s.DELETED_AT IS NULL;

-- Same columns as before. Extracted versions come from STATE_INSTANCES, which
-- covers stage-stored states. Any other inline version, not yet extracted or
-- skipped, falls back to parsing its body, as the view always did. COPY GRANTS keeps
-- any grant made on the old view, such as one to a reader role.
CREATE OR REPLACE SECURE VIEW STATE_RESOURCES COPY GRANTS AS
SELECT s.STATE_KEY, s.PROJECT, v.VERSION_ID, v.SERIAL,
       i.MODE, i.RESOURCE_TYPE, i.RESOURCE_NAME, i.MODULE, i.PROVIDER,
       COUNT(*) AS INSTANCE_COUNT
FROM STATES s
JOIN STATE_VERSIONS v ON v.VERSION_ID = s.CURRENT_VERSION_ID
JOIN STATE_INSTANCES i ON i.VERSION_ID = v.VERSION_ID
WHERE s.DELETED_AT IS NULL AND v.INVENTORY_STATUS = 'extracted'
GROUP BY s.STATE_KEY, s.PROJECT, v.VERSION_ID, v.SERIAL, i.MODE, i.RESOURCE_TYPE, i.RESOURCE_NAME, i.MODULE, i.PROVIDER
UNION ALL
SELECT s.STATE_KEY, s.PROJECT, v.VERSION_ID, v.SERIAL,
       r.value:mode::string     AS MODE,
       r.value:type::string     AS RESOURCE_TYPE,
       r.value:name::string     AS RESOURCE_NAME,
       r.value:module::string   AS MODULE,
       r.value:provider::string AS PROVIDER,
       ARRAY_SIZE(r.value:instances) AS INSTANCE_COUNT
FROM STATES s
JOIN STATE_VERSIONS v ON v.VERSION_ID = s.CURRENT_VERSION_ID
, LATERAL FLATTEN(input => TRY_PARSE_JSON(IFF(v.SIZE_BYTES <= 134217728, DECOMPRESS_STRING(v.CONTENT_ZLIB, 'ZLIB'), NULL)):resources) r
WHERE s.DELETED_AT IS NULL AND v.STORAGE = 'INLINE' AND v.INVENTORY_STATUS IS DISTINCT FROM 'extracted';
