-- name: GetOntologyCandidateRevision :one
SELECT * FROM ontology_candidate_revision WHERE workspace_id=$1 AND extraction_id=$2 AND revision=$3;

-- name: GetLatestOntologyCandidateRevision :one
SELECT * FROM ontology_candidate_revision WHERE workspace_id=$1 AND extraction_id=$2 ORDER BY revision DESC LIMIT 1;

-- name: FindOntologyCandidateRevisionRetry :one
SELECT * FROM ontology_candidate_revision WHERE workspace_id=$1 AND extraction_id=$2 AND client_token=$3;

-- name: ListOntologyCandidateRevisions :many
SELECT revision, created_by, reason, digest, created_at FROM ontology_candidate_revision
WHERE workspace_id=$1 AND extraction_id=$2 AND revision<$3
ORDER BY revision DESC LIMIT $4;

-- name: CreateOntologyCandidateRevision :one
INSERT INTO ontology_candidate_revision (workspace_id, extraction_id, revision, client_token, created_by, reason, digest, document)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING *;
