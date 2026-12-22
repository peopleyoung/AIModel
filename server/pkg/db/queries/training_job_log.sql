-- name: AppendTrainingLog :one
INSERT INTO training_job_log (id, workspace_id, job_id, sequence, level, stage, message, metadata)
VALUES (sqlc.arg(id), sqlc.arg(workspace_id), sqlc.arg(job_id), sqlc.arg(sequence), sqlc.arg(level), sqlc.arg(stage), sqlc.arg(message), sqlc.arg(metadata))
ON CONFLICT (job_id, sequence) DO UPDATE SET sequence=EXCLUDED.sequence
RETURNING *;

-- name: ListTrainingLogs :many
SELECT * FROM training_job_log WHERE workspace_id=$1 AND job_id=$2 AND sequence>$3 ORDER BY sequence LIMIT $4;
