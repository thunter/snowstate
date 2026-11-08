-- Inventory (SPEC §6.2.1): extracted when a version is written, so nothing
-- that reads it needs the state body. Columns are NULL on versions written
-- before Inventory existed, until snowstate inventory rebuild fills them.
ALTER TABLE STATE_VERSIONS ADD COLUMN IF NOT EXISTS INVENTORY_STATUS VARCHAR(16);
ALTER TABLE STATE_VERSIONS ADD COLUMN IF NOT EXISTS INVENTORY_REASON VARCHAR;
ALTER TABLE STATE_VERSIONS ADD COLUMN IF NOT EXISTS INVENTORY_RULES VARCHAR;
ALTER TABLE STATE_VERSIONS ADD COLUMN IF NOT EXISTS INVENTORY_ROWS NUMBER(9,0);

-- One row per Instance per version. An ordinary table: it is for reading, not
-- locking (D80). Text columns are unbounded, because a value too long for a
-- fixed width would fail the whole state write.
CREATE TABLE IF NOT EXISTS STATE_INSTANCES (
  VERSION_ID     VARCHAR(36)   NOT NULL,
  STATE_KEY      VARCHAR(512)  NOT NULL,
  ADDRESS        VARCHAR       NOT NULL,
  RESOURCE_ADDRESS VARCHAR     NOT NULL,
  CONFIG_ADDRESS VARCHAR       NOT NULL,
  MODE           VARCHAR       NOT NULL,
  RESOURCE_TYPE  VARCHAR       NOT NULL,
  RESOURCE_NAME  VARCHAR       NOT NULL,
  MODULE         VARCHAR,
  PROVIDER       VARCHAR,
  INDEX_KEY      VARCHAR,
  STATUS         VARCHAR,
  DEPOSED        VARCHAR,
  IDENTIFYING_ATTRIBUTES VARCHAR
) CLUSTER BY (STATE_KEY);

-- Dependencies run from an Instance to a configuration address, as state
-- records them, resolved in extraction to the Resource meant (TO_RESOURCE),
-- or NULL when the target is gone. Modules list every module instance with
-- its parent.
CREATE TABLE IF NOT EXISTS STATE_DEPENDENCIES (
  VERSION_ID     VARCHAR(36)   NOT NULL,
  STATE_KEY      VARCHAR(512)  NOT NULL,
  FROM_ADDRESS   VARCHAR       NOT NULL,
  FROM_RESOURCE  VARCHAR       NOT NULL,
  TO_ADDRESS     VARCHAR       NOT NULL,
  TO_RESOURCE    VARCHAR
) CLUSTER BY (STATE_KEY);

CREATE TABLE IF NOT EXISTS STATE_MODULES (
  VERSION_ID     VARCHAR(36)   NOT NULL,
  STATE_KEY      VARCHAR(512)  NOT NULL,
  PATH           VARCHAR       NOT NULL,
  PARENT         VARCHAR,
  NAME           VARCHAR       NOT NULL
) CLUSTER BY (STATE_KEY);

-- Outputs keep a name, type and sensitive flag, never a value. Links record
-- the backend a terraform_remote_state reads, and the snowstate state key
-- when there is one; nothing else of its configuration.
CREATE TABLE IF NOT EXISTS STATE_OUTPUTS (
  VERSION_ID     VARCHAR(36)   NOT NULL,
  STATE_KEY      VARCHAR(512)  NOT NULL,
  NAME           VARCHAR       NOT NULL,
  TYPE           VARCHAR,
  SENSITIVE      BOOLEAN       NOT NULL
) CLUSTER BY (STATE_KEY);

CREATE TABLE IF NOT EXISTS STATE_LINKS (
  VERSION_ID     VARCHAR(36)   NOT NULL,
  STATE_KEY      VARCHAR(512)  NOT NULL,
  FROM_ADDRESS   VARCHAR       NOT NULL,
  FROM_RESOURCE  VARCHAR       NOT NULL,
  BACKEND        VARCHAR,
  TARGET_KEY     VARCHAR(512)
) CLUSTER BY (STATE_KEY);

CREATE OR REPLACE SECURE VIEW CURRENT_OUTPUTS AS
SELECT s.STATE_KEY, s.PROJECT, o.VERSION_ID, s.SERIAL, o.NAME, o.TYPE, o.SENSITIVE
FROM STATES s
JOIN STATE_OUTPUTS o ON o.VERSION_ID = s.CURRENT_VERSION_ID
WHERE s.DELETED_AT IS NULL;

-- A target counts as in the graph when it is a current state whose current
-- version has extracted Inventory, because only then does it have a node.
CREATE OR REPLACE SECURE VIEW GRAPH_STATES AS
SELECT s.STATE_KEY
FROM STATES s
JOIN STATE_VERSIONS v ON v.VERSION_ID = s.CURRENT_VERSION_ID
WHERE s.DELETED_AT IS NULL AND v.INVENTORY_STATUS = 'extracted';

CREATE OR REPLACE SECURE VIEW CURRENT_STATE_LINKS AS
SELECT s.STATE_KEY, s.PROJECT, l.VERSION_ID, s.SERIAL, l.FROM_ADDRESS, l.FROM_RESOURCE, l.BACKEND, l.TARGET_KEY,
       t.STATE_KEY IS NOT NULL AS TARGET_IN_GRAPH
FROM STATES s
JOIN STATE_LINKS l ON l.VERSION_ID = s.CURRENT_VERSION_ID
LEFT JOIN GRAPH_STATES t ON t.STATE_KEY = l.TARGET_KEY
WHERE s.DELETED_AT IS NULL;

CREATE OR REPLACE SECURE VIEW CURRENT_INSTANCES AS
SELECT s.STATE_KEY, s.PROJECT, i.VERSION_ID, s.SERIAL, i.ADDRESS, i.MODE, i.RESOURCE_TYPE, i.RESOURCE_NAME,
       i.MODULE, i.PROVIDER, i.INDEX_KEY, i.STATUS, i.DEPOSED, PARSE_JSON(i.IDENTIFYING_ATTRIBUTES) AS IDENTIFYING_ATTRIBUTES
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


-- Graph views (§6.2.1, D83): the only contract a visualisation reads. Each
-- row has a LEVEL, resource or instance, and filtering one level gives a whole
-- graph. Node IDs are the state key, '#', and an address, which hold across
-- versions; '#' can't appear in a state key. An Instance's ID adds '#instance',
-- or '#deposed:<key>', so it never equals its Resource's ID.
CREATE OR REPLACE SECURE VIEW GRAPH_NODES_HISTORY AS
WITH levels AS (SELECT 'resource' AS LEVEL UNION ALL SELECT 'instance'),
versions AS (SELECT VERSION_ID, STATE_KEY FROM STATE_VERSIONS WHERE INVENTORY_STATUS = 'extracted')
SELECT v.VERSION_ID, v.STATE_KEY, l.LEVEL, v.STATE_KEY AS ID, v.STATE_KEY AS LABEL, 'state' AS KIND,
       NULL::VARCHAR AS PARENT_ID, NULL::VARCHAR AS TYPE, NULL::VARCHAR AS PROVIDER, NULL::VARIANT AS IDENTIFYING_ATTRIBUTES
FROM versions v CROSS JOIN levels l
UNION ALL
SELECT m.VERSION_ID, m.STATE_KEY, l.LEVEL, m.STATE_KEY || '#' || m.PATH, m.NAME, 'module',
       m.STATE_KEY || IFF(m.PARENT IS NULL, '', '#' || m.PARENT), NULL, NULL, NULL
FROM STATE_MODULES m CROSS JOIN levels l
UNION ALL
-- A Resource shows its Instance's identifying attributes only when it has
-- exactly one current object; deposed objects don't count.
SELECT i.VERSION_ID, i.STATE_KEY, l.LEVEL, i.STATE_KEY || '#' || i.RESOURCE_ADDRESS,
       IFF(i.MODE = 'data', 'data.', '') || i.RESOURCE_TYPE || '.' || i.RESOURCE_NAME,
       IFF(i.MODE = 'data', 'data source', 'resource'),
       i.STATE_KEY || IFF(i.MODULE IS NULL, '', '#' || i.MODULE), i.RESOURCE_TYPE, i.PROVIDER,
       IFF(COUNT_IF(i.DEPOSED IS NULL) = 1, PARSE_JSON(MAX(IFF(i.DEPOSED IS NULL, i.IDENTIFYING_ATTRIBUTES, NULL))), NULL)
FROM STATE_INSTANCES i CROSS JOIN levels l
GROUP BY i.VERSION_ID, i.STATE_KEY, l.LEVEL, i.RESOURCE_ADDRESS, i.MODE, i.RESOURCE_TYPE, i.RESOURCE_NAME, i.MODULE, i.PROVIDER
UNION ALL
SELECT i.VERSION_ID, i.STATE_KEY, 'instance', i.STATE_KEY || '#' || i.ADDRESS || IFF(i.DEPOSED IS NULL, '#instance', '#deposed:' || i.DEPOSED),
       COALESCE('[' || i.INDEX_KEY || ']', i.RESOURCE_NAME) || IFF(i.DEPOSED IS NULL, '', ' (deposed)'),
       'instance', i.STATE_KEY || '#' || i.RESOURCE_ADDRESS, i.RESOURCE_TYPE, i.PROVIDER, PARSE_JSON(i.IDENTIFYING_ATTRIBUTES)
FROM STATE_INSTANCES i
UNION ALL
-- A dangling Dependency's target gets a placeholder node, so every edge has
-- both ends, which graph libraries need.
SELECT DISTINCT d.VERSION_ID, d.STATE_KEY, l.LEVEL, d.STATE_KEY || '#' || d.TO_ADDRESS, d.TO_ADDRESS, 'missing',
       d.STATE_KEY, NULL, NULL, NULL
FROM STATE_DEPENDENCIES d CROSS JOIN levels l
WHERE d.TO_RESOURCE IS NULL
UNION ALL
SELECT o.VERSION_ID, o.STATE_KEY, l.LEVEL, o.STATE_KEY || '#output.' || o.NAME, o.NAME, 'output',
       o.STATE_KEY, o.TYPE, NULL, NULL
FROM STATE_OUTPUTS o CROSS JOIN levels l
UNION ALL
-- A state another one reads, but which has no node in the graph. The reader
-- owns the placeholder, so two readers of one missing state never share an ID.
SELECT DISTINCT k.VERSION_ID, k.STATE_KEY, l.LEVEL, k.STATE_KEY || '#state:' || k.TARGET_KEY, k.TARGET_KEY, 'missing',
       NULL, NULL, NULL, NULL
FROM STATE_LINKS k CROSS JOIN levels l
LEFT JOIN GRAPH_STATES t ON t.STATE_KEY = k.TARGET_KEY
WHERE k.TARGET_KEY IS NOT NULL AND t.STATE_KEY IS NULL;

-- Contains edges come from the parent links. At instance level a Dependency
-- reaches every object of the Resource it resolved to.
CREATE OR REPLACE SECURE VIEW GRAPH_EDGES_HISTORY AS
SELECT VERSION_ID, STATE_KEY, LEVEL, PARENT_ID AS SOURCE_ID, ID AS TARGET_ID, 'contains' AS KIND, FALSE AS DANGLING
FROM GRAPH_NODES_HISTORY WHERE PARENT_ID IS NOT NULL
UNION ALL
SELECT DISTINCT d.VERSION_ID, d.STATE_KEY, 'resource', d.STATE_KEY || '#' || d.FROM_RESOURCE,
       d.STATE_KEY || '#' || COALESCE(d.TO_RESOURCE, d.TO_ADDRESS), 'dependency', d.TO_RESOURCE IS NULL
FROM STATE_DEPENDENCIES d
UNION ALL
SELECT DISTINCT d.VERSION_ID, d.STATE_KEY, 'instance', d.STATE_KEY || '#' || d.FROM_ADDRESS || '#instance',
       d.STATE_KEY || '#' || COALESCE(t.ADDRESS || IFF(t.DEPOSED IS NULL, '#instance', '#deposed:' || t.DEPOSED), d.TO_ADDRESS),
       'dependency', d.TO_RESOURCE IS NULL
FROM STATE_DEPENDENCIES d
LEFT JOIN STATE_INSTANCES t ON t.VERSION_ID = d.VERSION_ID AND t.RESOURCE_ADDRESS = d.TO_RESOURCE
UNION ALL
-- A terraform_remote_state reads another state: an edge to that state's node,
-- which is a whole-estate edge, so it crosses STATE_KEY.
SELECT DISTINCT k.VERSION_ID, k.STATE_KEY, l.LEVEL,
       k.STATE_KEY || '#' || IFF(l.LEVEL = 'resource', k.FROM_RESOURCE, k.FROM_ADDRESS || '#instance'),
       IFF(t.STATE_KEY IS NULL, k.STATE_KEY || '#state:' || k.TARGET_KEY, k.TARGET_KEY), 'reads state', t.STATE_KEY IS NULL
FROM STATE_LINKS k CROSS JOIN (SELECT 'resource' AS LEVEL UNION ALL SELECT 'instance') l
LEFT JOIN GRAPH_STATES t ON t.STATE_KEY = k.TARGET_KEY
WHERE k.TARGET_KEY IS NOT NULL;

CREATE OR REPLACE SECURE VIEW GRAPH_NODES AS
SELECT n.* FROM GRAPH_NODES_HISTORY n
JOIN STATES s ON s.CURRENT_VERSION_ID = n.VERSION_ID
WHERE s.DELETED_AT IS NULL;

CREATE OR REPLACE SECURE VIEW GRAPH_EDGES AS
SELECT e.* FROM GRAPH_EDGES_HISTORY e
JOIN STATES s ON s.CURRENT_VERSION_ID = e.VERSION_ID
WHERE s.DELETED_AT IS NULL;
