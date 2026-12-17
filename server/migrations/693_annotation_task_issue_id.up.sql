-- Support attaching proposed annotation tasks directly to issues so human confirmation cards appear on issue pages.
ALTER TABLE annotation_task ADD COLUMN IF NOT EXISTS issue_id UUID;
