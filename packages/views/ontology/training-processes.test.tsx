import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithI18n } from "../test/i18n";
import type { TrainingProcess, TrainingProcessReview } from "@multica/core/ontology";
import { TrainingProcesses } from "./training-processes";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
const mocks=vi.hoisted(()=>({list:vi.fn(),bindings:vi.fn(),members:vi.fn(),squads:vi.fn(),save:vi.fn(),get:vi.fn(),history:vi.fn(),reviews:vi.fn(),decide:vi.fn(),request:vi.fn(),link:vi.fn(),dataset:vi.fn(),datasetHistory:vi.fn(),authorization:vi.fn(),plan:vi.fn(),runs:vi.fn(),acceptance:vi.fn(),handoffs:vi.fn(),offer:vi.fn(),iterations:vi.fn(),confirmIteration:vi.fn(),publications:vi.fn(),previewMigration:vi.fn(),confirmMigration:vi.fn(),release:vi.fn(),decideRelease:vi.fn(), deployments:vi.fn(), observeDeployment:vi.fn()}));
vi.mock("@multica/core/api",async original=>({...await original<typeof import("@multica/core/api")>(),api:{listTrainingProcesses:mocks.list,listOntologyRoleBindings:mocks.bindings,listMembers:mocks.members,listSquads:mocks.squads,saveTrainingProcess:mocks.save,getTrainingProcess:mocks.get,listTrainingProcessHistory:mocks.history,listTrainingProcessReviews:mocks.reviews,decideTrainingProcessReview:mocks.decide,requestTrainingProcessReview:mocks.request,linkTrainingProcessTask:mocks.link,getTrainingDataset:mocks.dataset,listTrainingDatasetHistory:mocks.datasetHistory,trainingInputAuthorization:mocks.authorization,trainingPlan:mocks.plan,listProcessTrainingRuns:mocks.runs,trainingRunAcceptance:mocks.acceptance,listTrainingHandoffs:mocks.handoffs,createTrainingHandoff:mocks.offer,listTrainingIterations:mocks.iterations,confirmTrainingIteration:mocks.confirmIteration,listOntologyPublications:mocks.publications,previewTrainingMigration:mocks.previewMigration,confirmTrainingMigration:mocks.confirmMigration,trainingRelease:mocks.release,decideTrainingRelease:mocks.decideRelease,listTrainingDeployments:mocks.deployments,observeTrainingDeployment:mocks.observeDeployment}}));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "owner" } };
  return { useAuthStore: Object.assign((selector: (s: typeof state) => unknown) => selector(state), { getState: () => state }) };
});
vi.mock("@multica/core/paths", async original => {
  const paths = await original<typeof import("@multica/core/paths")>();
  return { ...paths, useWorkspacePaths: () => paths.paths.workspace("ml") };
});
beforeEach(()=>{
 mocks.deployments.mockResolvedValue({ items: [], canSubmit: false, canObserve: false });
 mocks.runs.mockResolvedValue({ items: [], nextCursor: "" });
 mocks.iterations.mockResolvedValue({ items: [], incoming: null, confirmed: null, nextBefore: "", canConfirm: false });
 mocks.handoffs.mockResolvedValue({ items: [], nextBefore: "" });
 mocks.plan.mockResolvedValue({workspaceId:"ws",processId:"process",current:null,revisions:[],reviews:[],runners:[],state:"waiting",blockedReason:"runner_unavailable",authorizationState:"inputs_required",dataset:null,canEdit:false,canRequest:false});
 mocks.authorization.mockResolvedValue({workspaceId:"ws",processId:"process",scope:null,scopeDigest:"",state:"inputs_required",g2State:"waiting",canAuthorize:false,canRevoke:false,approval:null,history:[]});
 mocks.dataset.mockResolvedValue({workspaceId:"ws",processId:"process",current:null,inputs:[],checks:[],reviews:[],state:"waiting",canEdit:false,canRequest:false,blockedReason:"g1_required"});mocks.datasetHistory.mockResolvedValue({items:[],nextBefore:0});mocks.reviews.mockResolvedValue({items:[],nextBefore:""});mocks.decide.mockRejectedValue(new Error("lost response"));mocks.list.mockResolvedValue({items:[],nextBefore:""});mocks.bindings.mockResolvedValue({items:[{id:"binding",squadId:"squad",usable:true,state:"active",agentId:"agent",consumer:{role:"Trainer",version:1}}]});mocks.members.mockResolvedValue([{user_id:"owner",name:"Business owner",email:"owner@example.test"}]);mocks.squads.mockResolvedValue([{id:"squad",name:"Training squad"}]);mocks.save.mockRejectedValue(new Error("lost response"));mocks.history.mockResolvedValue({items:[],nextBefore:0});
});
afterEach(()=>{cleanup();vi.resetAllMocks()});
function mount(locale: "en" | "zh-Hans" = "en"){const client=new QueryClient({defaultOptions:{queries:{retry:false},mutations:{retry:false}}});const nav:NavigationAdapter={push:vi.fn(),replace:vi.fn(),back:vi.fn(),pathname:"/ml/ontology",searchParams:new URLSearchParams(),hash:"",getShareableUrl:path=>path};renderWithI18n(<QueryClientProvider client={client}><NavigationProvider value={nav}><TrainingProcesses wsId="ws" /></NavigationProvider></QueryClientProvider>, { locale });return client;}
it("creates with an exact objective and preserves draft and operation identity after failure",async()=>{
 mount();const create=await screen.findByRole("button",{name:"Create training process"});await waitFor(()=>expect(create).toBeEnabled());fireEvent.click(create);
 await screen.findByRole("option",{name:"Training squad"});fireEvent.change(screen.getByLabelText("Squad"),{target:{value:"squad"}});
 fireEvent.change(screen.getByLabelText("Process name"),{target:{value:"Inspect parts"}});fireEvent.change(screen.getByLabelText("Responsible person"),{target:{value:"owner"}});
 for(const [label,value] of [["Training goal","Find defects"],["Business scope","Repair images"],["Success criteria","Recall >= 95%"],["Evaluation protocol","Fixed test split, evaluator v1, CPU"],["Revision reason","Initial objective"]] as const)fireEvent.change(screen.getByLabelText(label),{target:{value}});
 fireEvent.click(screen.getByRole("checkbox",{name:/Trainer/}));
 const save=screen.getByRole("button",{name:"Save training process"});fireEvent.click(save);await screen.findByRole("alert");
 await waitFor(()=>expect(save).toBeEnabled());fireEvent.click(save);await waitFor(()=>expect(mocks.save).toHaveBeenCalledTimes(2));
 expect(mocks.save.mock.calls[1]).toEqual(mocks.save.mock.calls[0]);expect(mocks.save.mock.calls[0]?.[2]).toMatchObject({bindingIds:["binding"],expectedRevision:0,objective:{goal:"Find defects",successCriteria:"Recall >= 95%"}});
 expect(screen.getByLabelText("Process name")).toHaveValue("Inspect parts");
});

const evidence={revision:1,name:"Repair training",ownerId:"owner",squadId:"squad",extractionId:"ontology",version:1,ontologyDigest:"a".repeat(64),consumerContract:"multica-ontology-role/v1",contractDigest:"b".repeat(64),roles:[{bindingId:"binding",revision:1,agentId:"agent",role:"Trainer",consumerDigest:"c".repeat(64)}],objective:{goal:"Detect defects",scope:"Repair images",successCriteria:"Recall >= 95%",evaluationProtocol:"Fixed evaluation v1"},contentDigest:"d".repeat(64),reason:"Initial goal",changedBy:"owner",createdAt:"2026-12-02T00:00:00Z",compatible:true};
const review:TrainingProcessReview={id:"review",workspaceId:"ws",processId:"process",revision:1,contentDigest:evidence.contentDigest,state:"pending",canDecide:true,waitingForReviewer:false,expiresAt:"2026-12-20T00:00:00Z",evidence,events:[{sequence:1,operationId:"operation",actorId:"owner",origin:"human",state:"pending",reason:"Review requested",createdAt:evidence.createdAt}]};
const process:TrainingProcess={...evidence,id:"process",workspaceId:"ws",stage:"objectives",blockedReason:"g1_pending",canEdit:true,reviews:[review],tasks:[]};
function prepareReview(item=process){mocks.list.mockResolvedValue({items:[item],nextBefore:""});mocks.get.mockResolvedValue(item);mocks.reviews.mockResolvedValue({items:item.reviews,nextBefore:""});}
it("requires a reason and confirmation of the fixed G1 evidence and keeps retry identity",async()=>{
 prepareReview();mount();fireEvent.click(await screen.findByRole("button",{name:/Repair training/}));
 const approve=await screen.findByRole("button",{name:"Approve objectives"});expect(approve).toBeDisabled();
 expect(screen.queryByText("Approve and publish")).not.toBeInTheDocument();
 fireEvent.change(screen.getByLabelText("G1 decision reason"),{target:{value:"Checked exact objective"}});
 const confirm=screen.getByRole("checkbox",{name:/I confirm the exact objectives/});fireEvent.click(confirm);
 await waitFor(()=>expect(approve).toBeEnabled());fireEvent.click(approve);await screen.findByRole("alert");
 await waitFor(()=>expect(approve).toBeEnabled());fireEvent.click(approve);await waitFor(()=>expect(mocks.decide).toHaveBeenCalledTimes(2));
 expect(mocks.decide.mock.calls[1]).toEqual(mocks.decide.mock.calls[0]);
 expect(mocks.decide.mock.calls[0]?.[3]).toMatchObject({action:"approve",contentDigest:evidence.contentDigest,expectedEvent:1,confirmed:true});
 fireEvent.change(screen.getByLabelText("G1 decision reason"),{target:{value:"Changed reason"}});expect(confirm).not.toBeChecked();expect(approve).toBeDisabled();
});
it("keeps an unknown process stage read-only even if a future server sets approval flags",async()=>{
 prepareReview({...process,stage:"unknown",canEdit:false});mount();fireEvent.click(await screen.findByRole("button",{name:/Repair training/}));
 expect(await screen.findByRole("article",{name:"Repair training"})).toHaveTextContent("Unknown stage");await screen.findByText(/Review requested/);
 expect(screen.queryByRole("button",{name:"Approve objectives"})).not.toBeInTheDocument();expect(screen.queryByRole("button",{name:"Revise objectives"})).not.toBeInTheDocument();
});

it("shows the fixed G1 confirmation and revision in Chinese",async()=>{
 prepareReview();mount("zh-Hans");fireEvent.click(await screen.findByRole("button",{name:/Repair training/}));
 expect(await screen.findByRole("region",{name:"G1 · 版本 1"})).toBeInTheDocument();
 expect(screen.getByRole("button",{name:"批准目标"})).toBeDisabled();
 expect(screen.getByRole("checkbox",{name:/我确认以上确切目标/})).toBeInTheDocument();
 expect(screen.getByRole("button",{name:"刷新流程"})).toBeInTheDocument();
});

it("uses the G2 panel for next steps after G1 instead of keeping a stale submission prompt",async()=>{
 prepareReview({...process,stage:"data_preparation",blockedReason:""});
 mocks.dataset.mockResolvedValue({workspaceId:"ws",processId:"process",current:null,inputs:[],checks:[],reviews:[],state:"frozen",canEdit:false,canRequest:false,blockedReason:""});
 mount();fireEvent.click(await screen.findByRole("button",{name:/Repair training/}));
 await screen.findByRole("heading",{name:"G2 dataset review and freeze · Frozen by G2"});
 expect(screen.queryByText("Next: prepare data and submit it for G2 review. G1 does not authorize training.")).not.toBeInTheDocument();
});

it("links the verified candidate to the process run and its submission evidence", async () => {
  prepareReview({ ...process, stage: "data_preparation", blockedReason: "" });
  mocks.runs.mockResolvedValue({ items: [{
    id: "run", actorId: "owner", runnerId: "test-executor", state: "succeeded",
    specDigest: evidence.contentDigest, configSHA256: evidence.contentDigest,
    codeSHA256: evidence.contentDigest, environmentSHA256: evidence.contentDigest,
    inputs: [], outputAssetId: "candidate", outputVersionId: "candidate-v1", errorCode: "", cancelReason: "",
    createdAt: evidence.createdAt, finishedAt: evidence.createdAt, externalJobId: "external-job-1",
    processContext: { processId: "process", initiatingOperationId: "training-intent", planDigest: evidence.contentDigest,
      g3ApproverId: "plan-reviewer", planReviewId: "plan-review", inputApproverId: "data-owner", inputApprovalId: "input-approval",
      resources: { cpus: 2, memoryMiB: 2048, gpus: 0 }, stopConditions: "Stop after two epochs." },
  }], nextCursor: "" });
  const evaluation = {
    id: "evaluation-1", runId: "run", modelVersionId: "candidate-v1", modelManifest: evidence.contentDigest,
    dataset: { versionId: "test-v1", manifestDigest: evidence.contentDigest }, split: "test", protocol: "Fixed evaluation v1",
    codeSHA256: evidence.contentDigest, environmentSHA256: evidence.contentDigest, device: "CPU", status: "completed",
    source: "executor_reported", recordedAt: evidence.createdAt, recordedBy: "", metrics: { recall: 0.95 },
    reference: "external-job-1", limitations: "", errors: [], comparisonDigest: "same-context", digest: "report-1",
  };
  mocks.acceptance.mockResolvedValue({
    workspaceId: "ws", processId: "process", runId: "run", state: "ready", blockedReason: "", accepted: null,
    evaluations: [evaluation, { ...evaluation, id: "compatible", digest: "report-2", metrics: { recall: 0.96 } },
      { ...evaluation, id: "incompatible", device: "GPU", comparisonDigest: "different-context", digest: "report-3" }],
    reviews: [], canRequest: false, canRecord: false,
  });
  mount();
  fireEvent.click(await screen.findByRole("button", { name: /Repair training/ }));
  expect(await screen.findByRole("link", { name: "Open candidate model" })).toHaveAttribute("href", "/ml/assets/candidate?version=candidate-v1");
  fireEvent.click(screen.getByText("Fixed input and execution digests"));
  expect(screen.getAllByText("external-job-1")[0]).toBeVisible();
  expect(screen.getByText("plan-reviewer · plan-review")).toBeVisible();
  expect(screen.getByText("data-owner · input-approval")).toBeVisible();
  expect(mocks.runs).toHaveBeenCalledWith("ws", "process", "");
  expect(await screen.findByRole("heading", { name: "G4 model acceptance" })).toBeVisible();
  fireEvent.change(await screen.findByLabelText("Compare with run"), { target: { value: "run" } });
  expect(screen.getByRole("table", { name: "Metrics under matching conditions" })).toBeVisible();
  const [, other] = screen.getAllByLabelText("Evaluation report");
  fireEvent.change(other!, { target: { value: "incompatible" } });
  expect(screen.getByText("These evaluations use different conditions or lack comparable metrics.")).toBeVisible();
  expect(screen.queryByRole("table")).not.toBeInTheDocument();

});

it("offers work to an existing linked task at the current revision", async () => {
  prepareReview({
    ...process, stage: "data_preparation", blockedReason: "", revision: 2,
    tasks: [{ taskId: "queued-task", agentId: "agent", issueId: "issue", status: "queued", attempt: 0, linkedBy: "owner" }],
  });
  mocks.offer.mockResolvedValue({ id: "handoff" });
  mount();
  fireEvent.click(await screen.findByRole("button", { name: /Repair training/ }));
  fireEvent.click(await screen.findByRole("button", { name: "Offer handoff" }));
  fireEvent.change(screen.getByLabelText("Recipient task"), { target: { value: "queued-task" } });
  fireEvent.change(screen.getByLabelText("Next work"), { target: { value: "Verify the reviewed dataset delivery." } });
  fireEvent.click(screen.getByRole("button", { name: "Save handoff" }));
  await waitFor(() => expect(mocks.offer).toHaveBeenCalledWith("ws", "process", expect.objectContaining({
    taskId: "queued-task", expectedRevision: 2, nextWork: "Verify the reviewed dataset delivery.",
  })));
});

it("creates a successor only after the user confirms the proposal and displays the recorded link", async () => {
  prepareReview({ ...process, stage: "data_preparation", blockedReason: "" });
  const testBasis = { assetId: "test", dataset: { versionId: "test-v1" }, split: "test" };
  const draft = {
    id: "proposal", processId: "process", name: "Repair detector follow-up",
    rationale: "Inspect the returned example", returnEvent: { reason: "Review the false positive" },
    successorId: null, areas: ["data"], objective: evidence.objective, proposalDigest: evidence.contentDigest,
    originalTest: testBasis, testBasis, evidence: { assetId: "candidate", modelVersionId: "candidate-v1" },
  };
  mocks.iterations.mockResolvedValue({ items: [draft], incoming: null, confirmed: null, nextBefore: "", canConfirm: true });
  mocks.confirmIteration.mockImplementation(async () => {
    const confirmed = { ...draft, successorId: "successor" };
    mocks.iterations.mockResolvedValue({ items: [confirmed], confirmed, incoming: null, nextBefore: "", canConfirm: false });
    return confirmed;
  });
  mount();
  fireEvent.click(await screen.findByRole("button", { name: /Repair training/ }));
  const confirm = await screen.findByRole("button", { name: "Create next round" });
  expect(confirm).toBeDisabled();
  expect(screen.getByText("Review the false positive")).toBeVisible();
  fireEvent.click(screen.getByRole("checkbox", { name: /I confirm these changes/ }));
  fireEvent.click(confirm);
  expect(await screen.findByRole("button", { name: "Open next round" })).toBeVisible();
  expect(mocks.confirmIteration).toHaveBeenCalledWith("ws", "process", "proposal", expect.objectContaining({
    proposalDigest: evidence.contentDigest,
  }));
});

it("compares the target version before confirming the exact migration", async () => {
  prepareReview();
  const source = { version: 1, contentDigest: evidence.ontologyDigest, contractDigest: evidence.contractDigest };
  const target = { ...source, version: 2, contentDigest: "e".repeat(64) };
  const preview = {
    workspaceId: "ws", processId: "process", extractionId: "ontology", revision: 1, source, target,
    changes: [], roles: [], blockers: [], digest: "f".repeat(64), compatible: true, canConfirm: true,
  };
  mocks.publications.mockResolvedValue({ items: [{ ...target, reviewState: "approved" }], nextBefore: 0 });
  mocks.previewMigration.mockResolvedValue(preview);
  mocks.confirmMigration.mockRejectedValue(new Error("lost response"));

  mount();
  fireEvent.click(await screen.findByRole("button", { name: /Repair training/ }));
  fireEvent.click(await screen.findByRole("button", { name: "Migrate ontology version" }));
  await screen.findByRole("option", { name: /Published version 2/ });
  fireEvent.change(screen.getByLabelText("Target version"), { target: { value: "2" } });
  expect(screen.queryByRole("button", { name: "Apply migration" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Compare versions" }));
  expect(await screen.findByText(target.contentDigest)).toBeVisible();
  expect(mocks.previewMigration).toHaveBeenCalledWith("ws", "process", {
    expectedRevision: 1, targetVersion: 2, targetDigest: target.contentDigest,
  });
  const apply = screen.getByRole("button", { name: "Apply migration" });
  expect(apply).toBeDisabled();
  const checkbox = screen.getByRole("checkbox", { name: /I confirm this version/ });
  const reason = screen.getByLabelText("Migration reason");
  fireEvent.change(reason, { target: { value: "Equivalent role contracts" } });
  fireEvent.click(checkbox);
  fireEvent.click(apply);
  await waitFor(() => expect(mocks.confirmMigration).toHaveBeenCalledTimes(1));
  await waitFor(() => expect(apply).toBeEnabled());
  fireEvent.click(apply);
  await waitFor(() => expect(mocks.confirmMigration).toHaveBeenCalledTimes(2));
  expect(mocks.confirmMigration.mock.calls[1]).toEqual(mocks.confirmMigration.mock.calls[0]);
  expect(mocks.confirmMigration).toHaveBeenCalledWith("ws", "process", expect.objectContaining({
    expectedRevision: 1, targetVersion: 2, targetDigest: target.contentDigest,
    previewDigest: preview.digest, reason: "Equivalent role contracts",
  }));
  fireEvent.change(reason, { target: { value: "Updated reason" } });
  expect(checkbox).not.toBeChecked();
});

it("requires independent production review and confirms the fixed rollout", async () => {
  prepareReview({ ...process, stage: "data_preparation", blockedReason: "" });
  const run = { id: "run", state: "succeeded", outputAssetId: "asset", outputVersionId: "model", inputs: [], actorId: "owner",
    runnerId: "executor", createdAt: evidence.createdAt };
  mocks.runs.mockResolvedValue({ items: [run], nextCursor: "" });
  const accepted = {
    assetId: "asset", modelVersionId: "model", trainingRunId: run.id, objective: evidence.objective, files: [],
    run: { planReviewId: "g3" }, evaluation: {
      source: "independent_verification", status: "completed", dataset: { versionId: "test" }, errors: [], metrics: { recall: 0.96 },
    },
  };
  mocks.acceptance.mockResolvedValue({
    workspaceId: "ws", processId: "process", runId: run.id, accepted, state: "approved", evaluations: [],
    reviews: [{ id: "g4", state: "approved", evidence: accepted, events: [] }], canRequest: false, canRecord: false,
  });
  const plan = {
    id: "release", workspaceId: "ws", processId: "process", revision: 1, contentDigest: evidence.contentDigest,
    modelAssetId: "asset", modelVersionId: "model", modelManifest: "manifest", acceptanceReviewId: "g4", acceptanceDigest: "report",
    ontologyDigest: evidence.ontologyDigest, ontologyVersion: 1, reason: "First release",
    target: { environment: "production", service: "defects", connectorVersion: "test/v1", policyDigest: "policy", validationCriteria: "5 minutes healthy" },
    spec: { target: "defects", programDigest: "sha", configurationDigest: "config", batches: [10, 100], validationPolicy: "health",
      rollbackDeployment: "previous", impact: "Begin at 10%", rollbackPlan: "Restore previous deployment" },
  };
  mocks.release.mockResolvedValue({ state: "pending", blockedReason: "g5_required", current: plan, previous: null,
    reviews: [{ id: "g5", state: "pending", canDecide: true, evidence: plan, expiresAt: evidence.createdAt,
      events: [{ sequence: 1, actorId: "owner", operationId: "requested-g5", createdAt: evidence.createdAt, state: "pending", reason: "Review requested" }] }],
    canEdit: true, canRequest: false,
  });
  mocks.decideRelease.mockRejectedValue(new Error("lost response"));
  mount();
  fireEvent.click(await screen.findByRole("button", { name: /Repair training/ }));
  const approve = await screen.findByRole("button", { name: "Approve deployment plan" });
  expect(screen.getByText(/Production deployment requires G5 approval/)).toBeVisible();
  expect(screen.getByText("10% → 100%")).toBeVisible();
  expect(screen.getByText("Restore previous deployment")).toBeVisible();
  expect(approve).toBeDisabled();
  fireEvent.change(screen.getByLabelText("G5 decision reason", { exact: true }), { target: { value: "Checked target and rollback" } });
  fireEvent.click(screen.getByRole("checkbox", { name: /I confirm the target/ }));
  fireEvent.click(approve);
  await waitFor(() => expect(mocks.decideRelease).toHaveBeenCalledWith("ws", "process", "g5", expect.objectContaining({
    action: "approve", contentDigest: plan.contentDigest, expectedEvent: 1, reason: "Checked target and rollback", confirmed: true,
  })));
});
