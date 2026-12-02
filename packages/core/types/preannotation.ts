export interface PreannotationBox {
  label: string;
  x1: number;
  y1: number;
  x2: number;
  y2: number;
}

export interface PreannotationItem {
  attachment_id: string;
  filename: string;
  sha256: string;
  frame: number;
  width: number;
  height: number;
  status: string;
  coverage: { x: number; y: number; width: number; height: number }[];
  annotations: PreannotationBox[];
}

export interface PreannotationProgress {
  id: string;
  issue_id: string;
  status: string;
  enabled: boolean;
  expected_items: number;
  counts: { detected: number; no_detection: number; needs_review: number; unread: number; processing: number; failed: number };
  total_units: number;
  finished_units: number;
  active_unit_id?: string;
  active_task_id?: string;
  next_attempt_at?: string;
  output_sha256?: string;
  can_control?: boolean;
  last_error?: string;
  import_request_id?: string;
  import_receipt?: unknown;
  items: PreannotationItem[];
}

export interface CreatePreannotationInput {
  workflow_id: string;
  agent_id: string;
  connection: string;
  cvat_task_id: string;
  instructions: string;
  labels: string[];
  items?: Omit<PreannotationItem, "status" | "coverage" | "annotations">[];
}
