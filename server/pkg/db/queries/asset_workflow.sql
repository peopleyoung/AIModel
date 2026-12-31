-- name: ListAssetsWithExistenceWorkflowFilters :many
SELECT sqlc.embed(a), sqlc.embed(v)
FROM asset a
JOIN LATERAL (
  SELECT av.id
  FROM asset_version av
  WHERE av.workspace_id = a.workspace_id
    AND av.asset_id = a.id
    AND (sqlc.arg(publication)::text IN ('all', 'archived') OR av.publication_status = sqlc.arg(publication)::text)
    AND (sqlc.arg(format)::text = '' OR av.metadata->>'format' = sqlc.arg(format)::text)
    AND (sqlc.arg(framework)::text = '' OR av.metadata->>'framework' = sqlc.arg(framework)::text)
    AND (sqlc.arg(task_type)::text = '' OR av.metadata->>'task_type' = sqlc.arg(task_type)::text)
    AND (sqlc.arg(verification)::text = '' OR av.verification_status = sqlc.arg(verification)::text)
    AND (sqlc.arg(review)::text = '' OR av.review_status = sqlc.arg(review)::text)
  ORDER BY av.created_at DESC, av.id DESC
  LIMIT 1
) chosen ON true
JOIN asset_version v ON v.id = chosen.id AND v.workspace_id = a.workspace_id
JOIN workspace w ON w.id = a.workspace_id
WHERE a.workspace_id = sqlc.arg(workspace_id)
  AND (
    (sqlc.arg(publication)::text = 'archived' AND a.archived_at IS NOT NULL)
    OR (sqlc.arg(publication)::text <> 'archived' AND a.archived_at IS NULL)
  )
  AND (sqlc.arg(kind)::text = '' OR a.kind = sqlc.arg(kind)::text)
  AND (sqlc.narg(project_id)::uuid IS NULL OR a.project_id = sqlc.narg(project_id)::uuid)
  AND (sqlc.arg(tag)::text = '' OR sqlc.arg(tag)::text = ANY(a.tags))
  AND (
    sqlc.arg(search)::text = ''
    OR strpos(lower(a.name || ' ' || a.description), lower(sqlc.arg(search)::text)) > 0
    OR (
      sqlc.arg(include_issue_search)::boolean
      AND EXISTS (
        SELECT 1
        FROM (
          SELECT l.reference_id AS issue_id FROM asset_location l
            WHERE l.workspace_id = a.workspace_id AND l.asset_id = a.id AND l.kind = 'issue' AND l.reference_id IS NOT NULL
          UNION ALL
          SELECT tj.issue_id FROM training_job tj
            WHERE tj.workspace_id = a.workspace_id AND tj.dataset_asset_id = a.id AND tj.issue_id IS NOT NULL
          UNION ALL
          SELECT tj.issue_id FROM training_job tj
            WHERE tj.workspace_id = a.workspace_id AND tj.base_model_asset_id = a.id AND tj.issue_id IS NOT NULL
          UNION ALL
          SELECT tj.issue_id FROM training_job tj
            WHERE tj.workspace_id = a.workspace_id AND tj.output_asset_id = a.id AND tj.issue_id IS NOT NULL
          UNION ALL
          SELECT dpj.issue_id FROM dataset_processing_job dpj
            WHERE dpj.workspace_id = a.workspace_id AND dpj.result_asset_id = a.id AND dpj.issue_id IS NOT NULL
          UNION ALL
          SELECT dpj.issue_id FROM dataset_processing_job dpj
            WHERE dpj.workspace_id = a.workspace_id AND dpj.target_asset_id = a.id AND dpj.issue_id IS NOT NULL
          UNION ALL
          SELECT at.issue_id FROM annotation_task at
            WHERE at.workspace_id = a.workspace_id AND at.asset_id = a.id AND at.issue_id IS NOT NULL
          UNION ALL
          SELECT aip.issue_id FROM asset_import_proposal aip
            WHERE aip.workspace_id = a.workspace_id AND aip.result_asset_id = a.id AND aip.issue_id IS NOT NULL
        ) links
        JOIN issue i ON i.workspace_id = a.workspace_id AND i.id = links.issue_id
        WHERE strpos(lower(w.issue_prefix || '-' || i.number::text || ' ' || i.title), lower(sqlc.arg(search)::text)) > 0
      )
    )
  )
  AND (
    sqlc.narg(issue_id)::uuid IS NULL
    OR EXISTS (
      SELECT 1
      FROM (
        SELECT l.reference_id AS issue_id FROM asset_location l
          WHERE l.workspace_id = a.workspace_id AND l.kind = 'issue' AND l.reference_id = sqlc.narg(issue_id)::uuid AND l.asset_id = a.id
        UNION ALL
        SELECT tj.issue_id FROM training_job tj
          WHERE tj.workspace_id = a.workspace_id AND tj.issue_id = sqlc.narg(issue_id)::uuid
            AND (tj.dataset_asset_id = a.id OR tj.base_model_asset_id = a.id OR tj.output_asset_id = a.id)
        UNION ALL
        SELECT dpj.issue_id FROM dataset_processing_job dpj
          WHERE dpj.workspace_id = a.workspace_id AND dpj.issue_id = sqlc.narg(issue_id)::uuid
            AND (dpj.result_asset_id = a.id OR dpj.target_asset_id = a.id)
        UNION ALL
        SELECT at.issue_id FROM annotation_task at
          WHERE at.workspace_id = a.workspace_id AND at.issue_id = sqlc.narg(issue_id)::uuid AND at.asset_id = a.id
        UNION ALL
        SELECT aip.issue_id FROM asset_import_proposal aip
          WHERE aip.workspace_id = a.workspace_id AND aip.issue_id = sqlc.narg(issue_id)::uuid AND aip.result_asset_id = a.id
      ) matched
      JOIN issue i ON i.workspace_id = a.workspace_id AND i.id = matched.issue_id
    )
  )
  AND (
    sqlc.arg(has_linked_issue)::text <> 'true'
    OR EXISTS (
      SELECT 1
      FROM (
        SELECT l.reference_id AS issue_id FROM asset_location l
          WHERE l.workspace_id = a.workspace_id AND l.asset_id = a.id AND l.kind = 'issue' AND l.reference_id IS NOT NULL
        UNION ALL
        SELECT tj.issue_id FROM training_job tj
          WHERE tj.workspace_id = a.workspace_id AND tj.dataset_asset_id = a.id AND tj.issue_id IS NOT NULL
        UNION ALL
        SELECT tj.issue_id FROM training_job tj
          WHERE tj.workspace_id = a.workspace_id AND tj.base_model_asset_id = a.id AND tj.issue_id IS NOT NULL
        UNION ALL
        SELECT tj.issue_id FROM training_job tj
          WHERE tj.workspace_id = a.workspace_id AND tj.output_asset_id = a.id AND tj.issue_id IS NOT NULL
        UNION ALL
        SELECT dpj.issue_id FROM dataset_processing_job dpj
          WHERE dpj.workspace_id = a.workspace_id AND dpj.result_asset_id = a.id AND dpj.issue_id IS NOT NULL
        UNION ALL
        SELECT dpj.issue_id FROM dataset_processing_job dpj
          WHERE dpj.workspace_id = a.workspace_id AND dpj.target_asset_id = a.id AND dpj.issue_id IS NOT NULL
        UNION ALL
        SELECT at.issue_id FROM annotation_task at
          WHERE at.workspace_id = a.workspace_id AND at.asset_id = a.id AND at.issue_id IS NOT NULL
        UNION ALL
        SELECT aip.issue_id FROM asset_import_proposal aip
          WHERE aip.workspace_id = a.workspace_id AND aip.result_asset_id = a.id AND aip.issue_id IS NOT NULL
      ) links
      JOIN issue i ON i.workspace_id = a.workspace_id AND i.id = links.issue_id
    )
  )
  AND (
    NOT sqlc.arg(require_unlinked)::boolean
    OR NOT EXISTS (
      SELECT 1
      FROM (
        SELECT l.reference_id AS issue_id FROM asset_location l
          WHERE l.workspace_id = a.workspace_id AND l.asset_id = a.id AND l.kind = 'issue' AND l.reference_id IS NOT NULL
        UNION ALL
        SELECT tj.issue_id FROM training_job tj
          WHERE tj.workspace_id = a.workspace_id AND tj.dataset_asset_id = a.id AND tj.issue_id IS NOT NULL
        UNION ALL
        SELECT tj.issue_id FROM training_job tj
          WHERE tj.workspace_id = a.workspace_id AND tj.base_model_asset_id = a.id AND tj.issue_id IS NOT NULL
        UNION ALL
        SELECT tj.issue_id FROM training_job tj
          WHERE tj.workspace_id = a.workspace_id AND tj.output_asset_id = a.id AND tj.issue_id IS NOT NULL
        UNION ALL
        SELECT dpj.issue_id FROM dataset_processing_job dpj
          WHERE dpj.workspace_id = a.workspace_id AND dpj.result_asset_id = a.id AND dpj.issue_id IS NOT NULL
        UNION ALL
        SELECT dpj.issue_id FROM dataset_processing_job dpj
          WHERE dpj.workspace_id = a.workspace_id AND dpj.target_asset_id = a.id AND dpj.issue_id IS NOT NULL
        UNION ALL
        SELECT at.issue_id FROM annotation_task at
          WHERE at.workspace_id = a.workspace_id AND at.asset_id = a.id AND at.issue_id IS NOT NULL
        UNION ALL
        SELECT aip.issue_id FROM asset_import_proposal aip
          WHERE aip.workspace_id = a.workspace_id AND aip.result_asset_id = a.id AND aip.issue_id IS NOT NULL
      ) links
      JOIN issue i ON i.workspace_id = a.workspace_id AND i.id = links.issue_id
    )
  )
  AND (
    sqlc.narg(before_id)::uuid IS NULL
    OR (sqlc.arg(sort)::text = 'updated_desc' AND (a.updated_at, a.id) < (sqlc.narg(before_time)::timestamptz, sqlc.narg(before_id)::uuid))
    OR (sqlc.arg(sort)::text = 'name_asc' AND (a.name, a.id) > (sqlc.narg(before_name)::text, sqlc.narg(before_id)::uuid))
  )
ORDER BY
  CASE WHEN sqlc.arg(sort)::text = 'name_asc' THEN a.name END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'updated_desc' THEN a.updated_at END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'name_asc' THEN a.id END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'updated_desc' THEN a.id END DESC
LIMIT sqlc.arg(page_limit);

-- name: ListAssetsWithPrimaryIssueFilters :many
WITH asset_issue_links AS (
  SELECT l.asset_id, l.reference_id AS issue_id
  FROM asset_location l
  WHERE l.workspace_id = sqlc.arg(workspace_id)
    AND l.kind = 'issue'
    AND l.reference_id IS NOT NULL
  UNION ALL
  SELECT tj.dataset_asset_id AS asset_id, tj.issue_id
  FROM training_job tj
  WHERE tj.workspace_id = sqlc.arg(workspace_id)
    AND tj.issue_id IS NOT NULL
  UNION ALL
  SELECT tj.base_model_asset_id AS asset_id, tj.issue_id
  FROM training_job tj
  WHERE tj.workspace_id = sqlc.arg(workspace_id)
    AND tj.base_model_asset_id IS NOT NULL
    AND tj.issue_id IS NOT NULL
  UNION ALL
  SELECT tj.output_asset_id AS asset_id, tj.issue_id
  FROM training_job tj
  WHERE tj.workspace_id = sqlc.arg(workspace_id)
    AND tj.output_asset_id IS NOT NULL
    AND tj.issue_id IS NOT NULL
  UNION ALL
  SELECT dpj.result_asset_id AS asset_id, dpj.issue_id
  FROM dataset_processing_job dpj
  WHERE dpj.workspace_id = sqlc.arg(workspace_id)
    AND dpj.result_asset_id IS NOT NULL
    AND dpj.issue_id IS NOT NULL
  UNION ALL
  SELECT dpj.target_asset_id AS asset_id, dpj.issue_id
  FROM dataset_processing_job dpj
  WHERE dpj.workspace_id = sqlc.arg(workspace_id)
    AND dpj.target_asset_id IS NOT NULL
    AND dpj.issue_id IS NOT NULL
  UNION ALL
  SELECT at.asset_id, at.issue_id
  FROM annotation_task at
  WHERE at.workspace_id = sqlc.arg(workspace_id)
    AND at.issue_id IS NOT NULL
  UNION ALL
  SELECT aip.result_asset_id AS asset_id, aip.issue_id
  FROM asset_import_proposal aip
  WHERE aip.workspace_id = sqlc.arg(workspace_id)
    AND aip.result_asset_id IS NOT NULL
    AND aip.issue_id IS NOT NULL
),
scored_links AS (
  SELECT
    links.asset_id,
    i.id AS issue_id,
    i.status,
    COALESCE(
      ist.category,
      CASE i.status
        WHEN 'backlog' THEN 'unstarted'
        WHEN 'todo' THEN 'unstarted'
        WHEN 'in_progress' THEN 'started'
        WHEN 'in_review' THEN 'started'
        WHEN 'blocked' THEN 'started'
        WHEN 'done' THEN 'done'
        WHEN 'cancelled' THEN 'closed'
        ELSE 'unstarted'
      END
    )::text AS status_category,
    i.assignee_id,
    i.updated_at
  FROM asset_issue_links links
  JOIN issue i
    ON i.workspace_id = sqlc.arg(workspace_id)
   AND i.id = links.issue_id
  LEFT JOIN issue_status ist
    ON ist.workspace_id = i.workspace_id
   AND ist.key = i.status
),
primary_issues AS (
  SELECT DISTINCT ON (s.asset_id)
    s.asset_id,
    s.issue_id,
    s.status,
    s.status_category,
    s.assignee_id
  FROM scored_links s
  ORDER BY
    s.asset_id,
    CASE
      WHEN s.status = 'blocked' THEN 100
      WHEN s.status = 'in_review' THEN 90
      WHEN s.status = 'in_progress' THEN 80
      WHEN s.status_category = 'started' THEN 75
      WHEN s.status = 'todo' THEN 60
      WHEN s.status <> 'backlog' AND s.status_category = 'unstarted' THEN 55
      WHEN s.status = 'backlog' THEN 50
      WHEN s.status = 'done' OR s.status_category = 'done' THEN 30
      WHEN s.status = 'cancelled' OR s.status_category = 'closed' THEN 10
      ELSE 0
    END DESC,
    s.updated_at DESC,
    s.issue_id DESC
)
SELECT sqlc.embed(a), sqlc.embed(v)
FROM asset a
JOIN primary_issues pi ON pi.asset_id = a.id
JOIN LATERAL (
  SELECT av.id
  FROM asset_version av
  WHERE av.workspace_id = a.workspace_id
    AND av.asset_id = a.id
    AND (sqlc.arg(publication)::text IN ('all', 'archived') OR av.publication_status = sqlc.arg(publication)::text)
    AND (sqlc.arg(format)::text = '' OR av.metadata->>'format' = sqlc.arg(format)::text)
    AND (sqlc.arg(framework)::text = '' OR av.metadata->>'framework' = sqlc.arg(framework)::text)
    AND (sqlc.arg(task_type)::text = '' OR av.metadata->>'task_type' = sqlc.arg(task_type)::text)
    AND (sqlc.arg(verification)::text = '' OR av.verification_status = sqlc.arg(verification)::text)
    AND (sqlc.arg(review)::text = '' OR av.review_status = sqlc.arg(review)::text)
  ORDER BY av.created_at DESC, av.id DESC
  LIMIT 1
) chosen ON true
JOIN asset_version v ON v.id = chosen.id AND v.workspace_id = a.workspace_id
JOIN workspace w ON w.id = a.workspace_id
WHERE a.workspace_id = sqlc.arg(workspace_id)
  AND (
    (sqlc.arg(publication)::text = 'archived' AND a.archived_at IS NOT NULL)
    OR (sqlc.arg(publication)::text <> 'archived' AND a.archived_at IS NULL)
  )
  AND (sqlc.arg(kind)::text = '' OR a.kind = sqlc.arg(kind)::text)
  AND (sqlc.narg(project_id)::uuid IS NULL OR a.project_id = sqlc.narg(project_id)::uuid)
  AND (sqlc.arg(tag)::text = '' OR sqlc.arg(tag)::text = ANY(a.tags))
  AND (sqlc.arg(issue_status)::text = '' OR pi.status = sqlc.arg(issue_status)::text)
  AND (sqlc.arg(issue_status_category)::text = '' OR pi.status_category = sqlc.arg(issue_status_category)::text)
  AND (sqlc.narg(assignee_id)::uuid IS NULL OR pi.assignee_id = sqlc.narg(assignee_id)::uuid)
  AND (
    sqlc.narg(issue_id)::uuid IS NULL
    OR EXISTS (
      SELECT 1
      FROM scored_links l
      WHERE l.asset_id = a.id
        AND l.issue_id = sqlc.narg(issue_id)::uuid
    )
  )
  AND (
    sqlc.arg(search)::text = ''
    OR strpos(lower(a.name || ' ' || a.description), lower(sqlc.arg(search)::text)) > 0
    OR (
      sqlc.arg(include_issue_search)::boolean
      AND EXISTS (
        SELECT 1
        FROM asset_issue_links l
        JOIN issue i ON i.workspace_id = a.workspace_id AND i.id = l.issue_id
        WHERE l.asset_id = a.id
          AND strpos(lower(w.issue_prefix || '-' || i.number::text || ' ' || i.title), lower(sqlc.arg(search)::text)) > 0
      )
    )
  )
  AND (
    sqlc.narg(before_id)::uuid IS NULL
    OR (sqlc.arg(sort)::text = 'updated_desc' AND (a.updated_at, a.id) < (sqlc.narg(before_time)::timestamptz, sqlc.narg(before_id)::uuid))
    OR (sqlc.arg(sort)::text = 'name_asc' AND (a.name, a.id) > (sqlc.narg(before_name)::text, sqlc.narg(before_id)::uuid))
  )
ORDER BY
  CASE WHEN sqlc.arg(sort)::text = 'name_asc' THEN a.name END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'updated_desc' THEN a.updated_at END DESC,
  CASE WHEN sqlc.arg(sort)::text = 'name_asc' THEN a.id END ASC,
  CASE WHEN sqlc.arg(sort)::text = 'updated_desc' THEN a.id END DESC
LIMIT sqlc.arg(page_limit);

-- name: ListAssetLinkedIssuesBatch :many
WITH links AS (
  SELECT
    l.asset_id,
    l.reference_id AS issue_id,
    CASE WHEN l.description LIKE 'output:%' THEN 'output' ELSE 'input' END::text AS relation_role,
    'asset_location'::text AS source
  FROM asset_location l
  WHERE l.workspace_id = sqlc.arg(workspace_id)
    AND l.asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND l.kind = 'issue'
    AND l.reference_id IS NOT NULL
  UNION ALL
  SELECT
    tj.dataset_asset_id AS asset_id,
    tj.issue_id,
    'input'::text AS relation_role,
    'training_job'::text AS source
  FROM training_job tj
  WHERE tj.workspace_id = sqlc.arg(workspace_id)
    AND tj.dataset_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND tj.issue_id IS NOT NULL
  UNION ALL
  SELECT
    tj.base_model_asset_id AS asset_id,
    tj.issue_id,
    'input'::text AS relation_role,
    'training_job'::text AS source
  FROM training_job tj
  WHERE tj.workspace_id = sqlc.arg(workspace_id)
    AND tj.base_model_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND tj.base_model_asset_id IS NOT NULL
    AND tj.issue_id IS NOT NULL
  UNION ALL
  SELECT
    tj.output_asset_id AS asset_id,
    tj.issue_id,
    'output'::text AS relation_role,
    'training_job'::text AS source
  FROM training_job tj
  WHERE tj.workspace_id = sqlc.arg(workspace_id)
    AND tj.output_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND tj.output_asset_id IS NOT NULL
    AND tj.issue_id IS NOT NULL
  UNION ALL
  SELECT
    dpj.result_asset_id AS asset_id,
    dpj.issue_id,
    'output'::text AS relation_role,
    'dataset_processing_job'::text AS source
  FROM dataset_processing_job dpj
  WHERE dpj.workspace_id = sqlc.arg(workspace_id)
    AND dpj.result_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND dpj.result_asset_id IS NOT NULL
    AND dpj.issue_id IS NOT NULL
  UNION ALL
  SELECT
    dpj.target_asset_id AS asset_id,
    dpj.issue_id,
    'output'::text AS relation_role,
    'dataset_processing_job'::text AS source
  FROM dataset_processing_job dpj
  WHERE dpj.workspace_id = sqlc.arg(workspace_id)
    AND dpj.target_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND dpj.target_asset_id IS NOT NULL
    AND dpj.issue_id IS NOT NULL
  UNION ALL
  SELECT
    at.asset_id,
    at.issue_id,
    CASE WHEN at.output_version_id IS NOT NULL THEN 'output' ELSE 'input' END::text AS relation_role,
    'annotation_task'::text AS source
  FROM annotation_task at
  WHERE at.workspace_id = sqlc.arg(workspace_id)
    AND at.asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND at.issue_id IS NOT NULL
  UNION ALL
  SELECT
    aip.result_asset_id AS asset_id,
    aip.issue_id,
    'output'::text AS relation_role,
    'asset_import_proposal'::text AS source
  FROM asset_import_proposal aip
  WHERE aip.workspace_id = sqlc.arg(workspace_id)
    AND aip.result_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND aip.result_asset_id IS NOT NULL
    AND aip.issue_id IS NOT NULL
)
SELECT
  links.asset_id,
  links.relation_role,
  links.source,
  i.id AS issue_id,
  (w.issue_prefix || '-' || i.number::text)::text AS identifier,
  i.title,
  i.status,
  COALESCE(
    ist.category,
    CASE i.status
      WHEN 'backlog' THEN 'unstarted'
      WHEN 'todo' THEN 'unstarted'
      WHEN 'in_progress' THEN 'started'
      WHEN 'in_review' THEN 'started'
      WHEN 'blocked' THEN 'started'
      WHEN 'done' THEN 'done'
      WHEN 'cancelled' THEN 'closed'
      ELSE 'unstarted'
    END
  )::text AS status_category,
  COALESCE(ist.name, i.status)::text AS status_name,
  COALESCE(ist.color, '')::text AS status_color,
  i.assignee_type,
  i.assignee_id,
  COALESCE(ag.name, u.name, sq.name, '')::text AS assignee_name,
  i.parent_issue_id,
  COALESCE(CASE WHEN parent_i.id IS NOT NULL THEN w.issue_prefix || '-' || parent_i.number::text END, '')::text AS parent_identifier,
  i.stage,
  i.updated_at
FROM links
JOIN issue i
  ON i.workspace_id = sqlc.arg(workspace_id)
 AND i.id = links.issue_id
JOIN workspace w ON w.id = i.workspace_id
LEFT JOIN issue parent_i
  ON parent_i.workspace_id = i.workspace_id
 AND parent_i.id = i.parent_issue_id
LEFT JOIN issue_status ist
  ON ist.workspace_id = i.workspace_id
 AND ist.key = i.status
LEFT JOIN agent ag
  ON i.assignee_type = 'agent'
 AND ag.id = i.assignee_id
 AND ag.workspace_id = i.workspace_id
LEFT JOIN "user" u
  ON i.assignee_type = 'member'
 AND u.id = i.assignee_id
LEFT JOIN squad sq
  ON i.assignee_type = 'squad'
 AND sq.id = i.assignee_id
 AND sq.workspace_id = i.workspace_id
ORDER BY links.asset_id, i.updated_at DESC, i.id DESC;

-- name: ListAssetLineageUpstream :many
WITH RECURSIVE walk(version_id, source_version_id, relation_kind, depth, path) AS (
  SELECT
    r.version_id,
    r.source_version_id,
    r.kind,
    1::int4 AS depth,
    ARRAY[r.version_id, r.source_version_id]::uuid[] AS path
  FROM asset_relation r
  WHERE r.workspace_id = sqlc.arg(workspace_id)
    AND r.version_id = sqlc.arg(start_version_id)
    AND r.source_version_id <> r.version_id
  UNION ALL
  SELECT
    r.version_id,
    r.source_version_id,
    r.kind,
    w.depth + 1,
    w.path || r.source_version_id
  FROM walk w
  JOIN asset_relation r
    ON r.workspace_id = sqlc.arg(workspace_id)
   AND r.version_id = w.source_version_id
  WHERE w.depth < sqlc.arg(max_depth)::int4
    AND NOT (r.source_version_id = ANY(w.path))
)
SELECT DISTINCT
  w.version_id AS target_version_id,
  w.source_version_id,
  w.relation_kind,
  w.depth
FROM walk w
ORDER BY w.depth ASC, w.source_version_id ASC, w.version_id ASC
LIMIT 256;

-- name: ListAssetLineageDownstream :many
WITH RECURSIVE walk(source_version_id, version_id, relation_kind, depth, path) AS (
  SELECT
    r.source_version_id,
    r.version_id,
    r.kind,
    1::int4 AS depth,
    ARRAY[r.source_version_id, r.version_id]::uuid[] AS path
  FROM asset_relation r
  WHERE r.workspace_id = sqlc.arg(workspace_id)
    AND r.source_version_id = sqlc.arg(start_version_id)
    AND r.version_id <> r.source_version_id
  UNION ALL
  SELECT
    r.source_version_id,
    r.version_id,
    r.kind,
    w.depth + 1,
    w.path || r.version_id
  FROM walk w
  JOIN asset_relation r
    ON r.workspace_id = sqlc.arg(workspace_id)
   AND r.source_version_id = w.version_id
  WHERE w.depth < sqlc.arg(max_depth)::int4
    AND NOT (r.version_id = ANY(w.path))
)
SELECT DISTINCT
  w.source_version_id,
  w.version_id AS target_version_id,
  w.relation_kind,
  w.depth
FROM walk w
ORDER BY w.depth ASC, w.version_id ASC, w.source_version_id ASC
LIMIT 256;

-- name: ListAssetVersionsWithAssetsByIDs :many
SELECT
  sqlc.embed(v),
  a.name AS asset_name,
  a.kind AS asset_kind,
  a.archived_at AS asset_archived_at,
  a.updated_at AS asset_updated_at
FROM asset_version v
JOIN asset a
  ON a.workspace_id = v.workspace_id
 AND a.id = v.asset_id
WHERE v.workspace_id = sqlc.arg(workspace_id)
  AND v.id = ANY(sqlc.arg(version_ids)::uuid[]);

-- name: ListAssetsByIDs :many
SELECT *
FROM asset
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(asset_ids)::uuid[]);

-- name: ListAssetWorkflowLocations :many
SELECT *
FROM asset_location
WHERE workspace_id = $1
  AND asset_id = $2
  AND kind = 'issue'
  AND reference_id IS NOT NULL
ORDER BY created_at DESC
LIMIT 200;

-- name: ListAssetWorkflowImportProposals :many
SELECT *
FROM asset_import_proposal
WHERE workspace_id = $1
  AND result_asset_id = $2
ORDER BY updated_at DESC
LIMIT 100;

-- name: ListAssetWorkflowAnnotationTasks :many
SELECT *
FROM annotation_task
WHERE workspace_id = $1
  AND asset_id = $2
ORDER BY updated_at DESC
LIMIT 100;

-- name: ListAssetWorkflowDataJobsByAsset :many
SELECT *
FROM dataset_processing_job
WHERE workspace_id = $1
  AND (result_asset_id = $2 OR target_asset_id = $2)
ORDER BY updated_at DESC
LIMIT 100;

-- name: ListAssetWorkflowDataJobsByIssueIDs :many
SELECT *
FROM dataset_processing_job
WHERE workspace_id = sqlc.arg(workspace_id)
  AND issue_id = ANY(sqlc.arg(issue_ids)::uuid[])
ORDER BY updated_at DESC
LIMIT 100;

-- name: ListAssetWorkflowTrainingJobs :many
SELECT *
FROM training_job
WHERE workspace_id = $1
  AND (dataset_asset_id = $2 OR base_model_asset_id = $2 OR output_asset_id = $2)
ORDER BY created_at DESC
LIMIT 100;

-- name: ListAssetWorkflowEvaluations :many
SELECT *
FROM asset_evaluation
WHERE workspace_id = $1
  AND model_version_id = $2
ORDER BY created_at DESC, id DESC
LIMIT 10;

-- name: ListLineageEdgeSourcesByTargetAssets :many
WITH candidates AS (
  SELECT
    tj.output_version_id AS target_version_id,
    'training'::text AS action_kind,
    tj.issue_id,
    1::int4 AS source_priority,
    tj.updated_at AS event_time
  FROM training_job tj
  WHERE tj.workspace_id = sqlc.arg(workspace_id)
    AND tj.output_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND tj.output_version_id = ANY(sqlc.arg(version_ids)::uuid[])
    AND tj.issue_id IS NOT NULL
  UNION ALL
  SELECT
    at.output_version_id AS target_version_id,
    'annotation'::text AS action_kind,
    at.issue_id,
    2::int4 AS source_priority,
    at.updated_at AS event_time
  FROM annotation_task at
  WHERE at.workspace_id = sqlc.arg(workspace_id)
    AND at.asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND at.output_version_id = ANY(sqlc.arg(version_ids)::uuid[])
    AND at.issue_id IS NOT NULL
  UNION ALL
  SELECT
    dpj.result_version_id AS target_version_id,
    'data_processing'::text AS action_kind,
    dpj.issue_id,
    3::int4 AS source_priority,
    dpj.updated_at AS event_time
  FROM dataset_processing_job dpj
  WHERE dpj.workspace_id = sqlc.arg(workspace_id)
    AND dpj.result_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND dpj.result_version_id = ANY(sqlc.arg(version_ids)::uuid[])
    AND dpj.issue_id IS NOT NULL
  UNION ALL
  SELECT
    aip.result_version_id AS target_version_id,
    'import'::text AS action_kind,
    aip.issue_id,
    4::int4 AS source_priority,
    aip.updated_at AS event_time
  FROM asset_import_proposal aip
  WHERE aip.workspace_id = sqlc.arg(workspace_id)
    AND aip.result_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND aip.result_version_id = ANY(sqlc.arg(version_ids)::uuid[])
    AND aip.issue_id IS NOT NULL
  UNION ALL
  SELECT
    l.version_id AS target_version_id,
    substring(l.description FROM 8)::text AS action_kind,
    l.reference_id AS issue_id,
    5::int4 AS source_priority,
    l.created_at AS event_time
  FROM asset_location l
  WHERE l.workspace_id = sqlc.arg(workspace_id)
    AND l.asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
    AND l.version_id = ANY(sqlc.arg(version_ids)::uuid[])
    AND l.kind = 'issue'
    AND l.reference_id IS NOT NULL
    AND l.description LIKE 'output:%'
)
SELECT
  c.target_version_id,
  c.action_kind,
  c.issue_id
FROM candidates c
JOIN issue i
  ON i.workspace_id = sqlc.arg(workspace_id)
 AND i.id = c.issue_id
ORDER BY c.target_version_id ASC, c.source_priority ASC, c.event_time DESC, c.issue_id DESC;

-- name: ListIssuesDetailedByIDs :many
SELECT
  i.id AS issue_id,
  (w.issue_prefix || '-' || i.number::text)::text AS identifier,
  i.title,
  i.status,
  COALESCE(
    ist.category,
    CASE i.status
      WHEN 'backlog' THEN 'unstarted'
      WHEN 'todo' THEN 'unstarted'
      WHEN 'in_progress' THEN 'started'
      WHEN 'in_review' THEN 'started'
      WHEN 'blocked' THEN 'started'
      WHEN 'done' THEN 'done'
      WHEN 'cancelled' THEN 'closed'
      ELSE 'unstarted'
    END
  )::text AS status_category,
  COALESCE(ist.name, i.status)::text AS status_name,
  COALESCE(ist.color, '')::text AS status_color,
  i.assignee_type,
  i.assignee_id,
  COALESCE(ag.name, u.name, sq.name, '')::text AS assignee_name,
  i.parent_issue_id,
  COALESCE(CASE WHEN parent_i.id IS NOT NULL THEN w.issue_prefix || '-' || parent_i.number::text END, '')::text AS parent_identifier,
  i.stage,
  i.updated_at
FROM issue i
JOIN workspace w ON w.id = i.workspace_id
LEFT JOIN issue parent_i
  ON parent_i.workspace_id = i.workspace_id
 AND parent_i.id = i.parent_issue_id
LEFT JOIN issue_status ist
  ON ist.workspace_id = i.workspace_id
 AND ist.key = i.status
LEFT JOIN agent ag
  ON i.assignee_type = 'agent'
 AND ag.id = i.assignee_id
 AND ag.workspace_id = i.workspace_id
LEFT JOIN "user" u
  ON i.assignee_type = 'member'
 AND u.id = i.assignee_id
LEFT JOIN squad sq
  ON i.assignee_type = 'squad'
 AND sq.id = i.assignee_id
 AND sq.workspace_id = i.workspace_id
WHERE i.workspace_id = sqlc.arg(workspace_id)
  AND i.id = ANY(sqlc.arg(issue_ids)::uuid[])
ORDER BY i.updated_at DESC, i.id DESC;

-- name: ListAgentNamesByIDs :many
SELECT id, name
FROM agent
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(ids)::uuid[]);

-- name: ListIssueAssetLocations :many
SELECT *
FROM asset_location
WHERE workspace_id = $1
  AND kind = 'issue'
  AND reference_id = $2
ORDER BY created_at ASC, id ASC;

-- name: ListIssueImportProposals :many
SELECT *
FROM asset_import_proposal
WHERE workspace_id = $1
  AND issue_id = $2
ORDER BY updated_at DESC;

-- name: ListIssueAnnotationTasks :many
SELECT *
FROM annotation_task
WHERE workspace_id = $1
  AND issue_id = $2
ORDER BY updated_at DESC;

-- name: ListIssueDataProcessingJobs :many
SELECT *
FROM dataset_processing_job
WHERE workspace_id = $1
  AND issue_id = $2
ORDER BY updated_at DESC;

-- name: ListIssueTrainingJobs :many
SELECT *
FROM training_job
WHERE workspace_id = $1
  AND issue_id = $2
ORDER BY updated_at DESC;

-- name: ListAnnotationTasksByIDs :many
SELECT *
FROM annotation_task
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(ids)::uuid[]);
