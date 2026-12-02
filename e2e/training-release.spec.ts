import { randomUUID } from "node:crypto";
import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";
import artifacts from "./fixtures/ontology-candidate.json" with { type: "json" };

test("G4 acceptance in the training process leaves production waiting for G5", async ({ page }) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  const login = await api.login(`g5-${suffix}@example.test`, "Production release acceptance");
  await api.markUserOnboarded();
  const workspace = await api.createWorkspace("Production release acceptance", `g5-${suffix}`);
  try {
    const ontology = await api.prepareTrainingProcessOntology(login.user.id, artifacts);
    const fixture = await api.prepareReviewedTrainingDataset(login.user.id, ontology.squadId, "Defect detector release");
    const id = randomUUID();
    const version = randomUUID();
    const asset = randomUUID();
    const digest = "a".repeat(64);
    const created = new Date().toISOString();
    const actor = login.user.id;
    const route = `/api/workspaces/${workspace.id}/training-processes/${fixture.processId}`;
    const pin = {
      process_id: fixture.processId, plan_digest: digest, plan_review_id: id, g3_approver_id: actor,
      input_approval_id: id, input_approver_id: actor, input_scope_digest: digest,
      initiating_agent_id: ontology.agentId, initiating_task_id: id, initiating_operation_id: id,
      binding_id: id, binding_revision: 1, ontology_digest: digest, behavior_id: "training",
      connector_version: "fixture/v1", resources: { cpus: 2, memory_mib: 512, gpus: 0 },
      stop_conditions: "Stop after two epochs",
    };
    const dataset = { version_id: fixture.versionId, manifest_digest: fixture.manifestDigest };
    const protocol = "Fixed held-out test set, evaluator v1, CPU";
    const model = {
      asset_id: asset, model_version_id: version, manifest_digest: digest,
      files: [{ relative_path: "detector.bin", role: "weights", sha256: digest, size_bytes: 16 }],
    };
    const evaluation = {
      id, run_id: id, model_version_id: version, model_manifest: digest, dataset, split: "test", protocol,
      code_sha256: digest, environment_sha256: digest, device: "CPU", status: "completed",
      source: "executor_reported", recorded_at: created, metrics: { recall: 0.96 }, digest,
    };
    const accepted = {
      ...model, evaluation, objective: { goal: "Detect defects", scope: "Repair images", success_criteria: "Recall >= 95%", evaluation_protocol: protocol },
      objective_digest: digest, dataset_digest: digest, run: pin, training_run_id: id, training_spec_digest: digest,
    };
    // Substitute the training result and G4 read model at the browser boundary.
    // The release view and business API use the authenticated test workspace.
    await page.route(`**${route}/runs`, request => request.fulfill({ json: {
      workspace_id: workspace.id, process_id: fixture.processId,
      items: [{ id, actor_id: actor, runner_id: "fixture", state: "succeeded", created_at: created, finished_at: created,
        spec_digest: digest, config_sha256: digest, code_sha256: digest, environment_sha256: digest,
        inputs: [{ ...dataset, role: "dataset", asset_id: fixture.assetId }], output_asset_id: asset,
        output_version_id: version, process_context: pin, external_job_id: "fixture-job" }],
    } }));
    await page.route(`**${route}/runs/${id}/acceptance`, request => request.fulfill({ json: {
      workspace_id: workspace.id, process_id: fixture.processId, run_id: id, state: "approved", model, accepted,
      test_basis: { asset_id: fixture.assetId, dataset, split: "test", protocol }, evaluations: [evaluation],
      reviews: [{ id, content_digest: digest, state: "approved", evidence: accepted,
        events: [{ sequence: 1, actor_id: actor, origin: "human", state: "approved", reason: "Fixed recall passed", created_at: created }] }],
    } }));
    await page.addInitScript(token => { localStorage.setItem("multica_token", token); }, api.getToken());
    await page.goto(`/${workspace.slug}/ontology`);
    await page.getByRole("button", { name: /Defect detector release/ }).click();
    const g4 = page.getByRole("region", { name: "G4 model acceptance" });
    await expect(g4.getByRole("link", { name: "Open accepted model version" })).toBeVisible();
    const g5 = page.getByRole("region", { name: "G5 production release" });
    await expect(g5.getByRole("status")).toHaveText("Create a deployment plan to request G5.");
    await expect(g5.getByRole("button", { name: "Create deployment plan" })).toBeVisible();
    await expect(g5.getByRole("button", { name: "Approve deployment plan" })).toHaveCount(0);
  } finally {
    await api.deleteWorkspace();
    await api.cleanup();
  }
});
