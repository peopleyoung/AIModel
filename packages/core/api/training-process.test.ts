// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
const ws = "00000000-0000-4000-8000-000000000001";
afterEach(() => vi.unstubAllGlobals());
it("rejects malformed training process responses at the API boundary", async () => {
 vi.stubGlobal("fetch",vi.fn().mockResolvedValue(new Response(JSON.stringify({items:[{id:"bad",stage:"data_preparation",can_edit:true}]}),{status:200})));
 expect(await new ApiClient("https://example.test").listTrainingProcesses(ws)).toBeNull();
});

const processId="00000000-0000-4000-8000-000000000002";
const revision={revision:1,name:"Repair training",owner_id:ws,squad_id:ws,extraction_id:ws,version:1,ontology_digest:"a".repeat(64),consumer_contract:"multica-ontology-role/v1",contract_digest:"b".repeat(64),roles:[{binding_id:ws,revision:1,agent_id:ws,role:"Trainer",consumer_digest:"c".repeat(64)}],objective:{goal:"Detect defects",scope:"Repair images",success_criteria:"Recall >= 95%",evaluation_protocol:"Fixed evaluation v1"},content_digest:"d".repeat(64),reason:"Initial goal",changed_by:ws,created_at:"2026-12-02T00:00:00Z"};
const process={...revision,id:processId,workspace_id:ws,stage:"objectives",blocked_reason:"g1_not_requested",can_edit:true,reviews:[],tasks:[]};
function respond(value:unknown){const fetch=vi.fn().mockImplementation(()=>Promise.resolve(new Response(JSON.stringify(value),{status:200})));vi.stubGlobal("fetch",fetch);return fetch;}
it("preserves fixed identities and uses the exact request contract",async()=>{
 const fetch=respond(process);const client=new ApiClient("https://example.test");
 const input={name:revision.name,ownerId:ws,squadId:ws,bindingIds:[ws],objective:{goal:"Detect defects",scope:"Repair images",successCriteria:"Recall >= 95%",evaluationProtocol:"Fixed evaluation v1"},expectedRevision:0,clientToken:processId,reason:"Initial goal"};
 const saved=await client.saveTrainingProcess(ws,null,input);
 expect(saved).toMatchObject({workspaceId:ws,id:processId,contentDigest:revision.content_digest,objective:input.objective});
 expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toEqual({name:revision.name,owner_id:ws,squad_id:ws,binding_ids:[ws],objective:revision.objective,expected_revision:0,client_token:processId,reason:"Initial goal"});
 respond({...process,workspace_id:processId});expect(await client.getTrainingProcess(ws,processId)).toBeNull();
 respond({...process,id:ws});expect(await client.getTrainingProcess(ws,processId)).toBeNull();
});
it("keeps unknown stages and consumer contracts read-only",async()=>{
 const client=new ApiClient("https://example.test");respond({...process,stage:"production_ready"});expect(await client.getTrainingProcess(ws,processId)).toMatchObject({stage:"unknown",canEdit:false});
 respond({...process,consumer_contract:"future/v2"});expect(await client.getTrainingProcess(ws,processId)).toMatchObject({compatible:false,canEdit:false});
});
it("validates G1 identity, fixed evidence and unknown decision state",async()=>{
 const client=new ApiClient("https://example.test");
 const review={id:processId,workspace_id:ws,process_id:processId,revision:1,content_digest:revision.content_digest,state:"future_state",can_decide:true,waiting_for_reviewer:false,expires_at:"2026-12-20T00:00:00Z",evidence:revision,events:[{sequence:1,operation_id:ws,actor_id:ws,origin:"human",state:"future_state",reason:"External future state",created_at:revision.created_at}]};
 const request={expectedRevision:1,contentDigest:revision.content_digest,clientToken:ws};
 respond({...process,reviews:[{...review,workspace_id:processId}]});expect(await client.getTrainingProcess(ws,processId)).toBeNull();
 respond(review);expect(await client.requestTrainingProcessReview(ws,processId,request)).toMatchObject({state:"unknown",canDecide:false});
 respond({...review,evidence:{...revision,content_digest:"e".repeat(64)}});expect(await client.requestTrainingProcessReview(ws,processId,request)).toBeNull();
 respond({...review,process_id:ws});expect(await client.requestTrainingProcessReview(ws,processId,request)).toBeNull();
 respond({items:[review],next_before:"cursor"});expect(await client.listTrainingProcessReviews(ws,processId)).toMatchObject({nextBefore:"cursor",items:[{processId}]});
 respond({items:[revision],next_before:0});expect(await client.listTrainingProcessHistory(ws,processId)).toMatchObject({items:[{contentDigest:revision.content_digest}]});
});
it("binds run links and decisions to their endpoint identity",async()=>{
 const fetch=respond(process);const client=new ApiClient("https://example.test");
 await client.linkTrainingProcessTask(ws,processId,{taskId:ws,expectedRevision:1,clientToken:processId});
 expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toEqual({task_id:ws,expected_revision:1,client_token:processId});
 respond({wrong:true});expect(await client.listTrainingProcessReviews(ws,processId)).toBeNull();expect(await client.listTrainingProcessHistory(ws,processId)).toBeNull();
});

it("validates migration preview and receipt identities independently of the live revision", async () => {
  const client = new ApiClient("https://example.test");
  const source = { version: 1, content_digest: revision.ontology_digest, contract_digest: revision.contract_digest };
  const target = { ...source, version: 2, content_digest: "e".repeat(64) };
  const input = { expectedRevision: 1, targetVersion: 2, targetDigest: target.content_digest };
  const preview = {
    workspace_id: ws, process_id: processId, extraction_id: ws, revision: 1, source, target,
    changes: [], roles: [{
      binding_id: ws, agent_id: ws, role: "Trainer", revision: 1, before_digest: revision.content_digest,
      after_digest: revision.content_digest, before_mappings: [], after_mappings: [], definition_changes: [], compatible: true,
    }], blockers: [], digest: "f".repeat(64), compatible: true, can_confirm: true,
  };
  respond(preview);
  await expect(client.previewTrainingMigration(ws, processId, input)).resolves.toMatchObject({ canConfirm: true });
  respond({ ...preview, roles: [] });
  await expect(client.previewTrainingMigration(ws, processId, input)).resolves.toMatchObject({ canConfirm: false });
  respond({ ...preview, target: { ...target, content_digest: source.content_digest } });
  await expect(client.previewTrainingMigration(ws, processId, input)).rejects.toThrow("Invalid training migration preview");
  respond({ ...preview, blockers: null });
  await expect(client.previewTrainingMigration(ws, processId, input)).rejects.toThrow("Invalid training migration preview");

  const confirmation = { ...input, previewDigest: preview.digest, clientToken: ws, reason: "Reviewed versions" };
  const receipt = { source_revision: 1, source, target, preview_digest: preview.digest, operation_id: ws };
  const latest = { ...process, version: 3, revision: 3 };
  respond({ process: latest, receipt });
  await expect(client.confirmTrainingMigration(ws, processId, confirmation)).resolves.toMatchObject({
    process: { revision: 3 }, receipt: { target: { version: 2 }, operationId: ws },
  });
  respond({ process: latest, receipt: { ...receipt, operation_id: processId } });
  await expect(client.confirmTrainingMigration(ws, processId, confirmation)).rejects.toThrow("Invalid training migration receipt");
  respond({ process: latest, receipt: { ...receipt, source_revision: "1" } });
  await expect(client.confirmTrainingMigration(ws, processId, confirmation)).rejects.toThrow("Invalid training migration receipt");
});
