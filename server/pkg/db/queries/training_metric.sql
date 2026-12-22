-- name: AppendTrainingMetric :one
INSERT INTO training_job_metric (id, workspace_id, job_id, sequence, epoch, step, split, metric_name, metric_value, unit, payload)
VALUES (sqlc.arg(id), sqlc.arg(workspace_id), sqlc.arg(job_id), sqlc.arg(sequence), sqlc.arg(epoch), sqlc.arg(step), sqlc.arg(split), sqlc.arg(metric_name), sqlc.arg(metric_value), sqlc.arg(unit), sqlc.arg(payload))
ON CONFLICT (job_id, sequence, metric_name) DO UPDATE SET sequence=EXCLUDED.sequence
RETURNING *;

-- name: ListTrainingMetrics :many
SELECT * FROM training_job_metric WHERE workspace_id=$1 AND job_id=$2 AND sequence>$3 ORDER BY sequence, metric_name LIMIT $4;
