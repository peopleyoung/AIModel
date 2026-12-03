ALTER TABLE chat_session
    ADD COLUMN ontology_mode boolean NOT NULL DEFAULT false,
    ADD COLUMN ontology_extraction_id uuid;
