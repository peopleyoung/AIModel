ALTER TABLE ontology_extraction ADD COLUMN IF NOT EXISTS build_id UUID;

UPDATE ontology_extraction
SET build_id = id
WHERE build_id IS NULL;

ALTER TABLE ontology_extraction ALTER COLUMN build_id SET NOT NULL;
