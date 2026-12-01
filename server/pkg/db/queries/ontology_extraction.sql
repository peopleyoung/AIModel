-- name: CreateOntologyExtraction :one
INSERT INTO ontology_extraction (id, build_id, workspace_id, created_by, task_id, client_token, input_digest, sources, state, document, operation, operation_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
ON CONFLICT (workspace_id, created_by, client_token) DO UPDATE SET client_token=EXCLUDED.client_token
RETURNING *;

-- name: GetOntologyExtraction :one
SELECT * FROM ontology_extraction WHERE workspace_id=$1 AND id=$2;

-- name: LockOntologyExtraction :one
SELECT * FROM ontology_extraction WHERE workspace_id=$1 AND id=$2 FOR UPDATE;

-- name: FindOntologyExtractionRetry :one
SELECT * FROM ontology_extraction WHERE workspace_id=$1 AND created_by=$2 AND client_token=$3;

-- name: ListOntologyExtractions :many
SELECT * FROM ontology_extraction WHERE workspace_id=$1 ORDER BY created_at DESC, id DESC LIMIT 100;

-- name: SaveOntologyExtraction :one
UPDATE ontology_extraction SET state=$3, document=$4, operation=$5, operation_id=$6, lease_until=NULL, updated_at=now()
WHERE workspace_id=$1 AND id=$2 RETURNING *;

-- name: ClaimOntologyExtraction :one
UPDATE ontology_extraction SET lease_until=now()+interval '60 seconds'
WHERE (workspace_id,id)=(SELECT workspace_id,id FROM ontology_extraction WHERE operation<>'' AND (lease_until IS NULL OR lease_until<now()) ORDER BY updated_at LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: FinishOntologyExtractionOperation :execrows
UPDATE ontology_extraction SET state=$4, document=$5, operation=$6, lease_until=NULL, updated_at=now()
WHERE workspace_id=$1 AND id=$2 AND operation_id=$3;
