ALTER TABLE nuwa_extraction ADD COLUMN decisions JSONB NOT NULL DEFAULT '[]'::jsonb;
