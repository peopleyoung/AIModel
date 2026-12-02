ALTER TABLE training_deployment ADD COLUMN batch_index integer NOT NULL DEFAULT 0 CHECK (batch_index BETWEEN 0 AND 19);
