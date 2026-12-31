-- name: WorkbenchSummary :one
-- A single snapshot, independent of list limits. Built-in keys are their own
-- categories even in workspaces without a materialized status catalog.
SELECT count(*) FILTER (WHERE i.assignee_type = 'member' AND i.assignee_id = sqlc.arg(user_id)::uuid) AS my_open_issues,
       count(*) AS open_issues,
       (SELECT count(*) FROM annotation_task
        WHERE workspace_id = sqlc.arg(workspace_id)::uuid AND status = 'in_progress')::bigint AS annotation_active_tasks,
       (SELECT count(*) FROM training_job
        WHERE workspace_id = sqlc.arg(workspace_id)::uuid
          AND status IN ('queued','claimed','preparing','running','uploading','cancelling'))::bigint AS training_active_jobs,
       (SELECT count(*) FROM training_job
        WHERE workspace_id = sqlc.arg(workspace_id)::uuid AND status = 'proposed')::bigint AS training_proposed_jobs,
       (SELECT count(*) FROM inbox_item
        WHERE workspace_id = sqlc.arg(workspace_id)::uuid AND recipient_type = 'member'
          AND recipient_id = sqlc.arg(user_id)::uuid AND NOT read AND NOT archived)::bigint AS unread_inbox
FROM issue i
LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
WHERE i.workspace_id = sqlc.arg(workspace_id)::uuid
  AND COALESCE(s.category, i.status) NOT IN ('done', 'closed', 'cancelled');
