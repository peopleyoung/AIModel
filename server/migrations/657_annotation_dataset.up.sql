CREATE TABLE annotation_dataset (
    workspace_id UUID NOT NULL,
    project_id UUID NOT NULL,
    asset_id UUID NOT NULL,
    version_id UUID NOT NULL,
    records JSONB NOT NULL
);
