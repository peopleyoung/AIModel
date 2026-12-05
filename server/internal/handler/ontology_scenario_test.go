package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/nuwa"
	"gopkg.in/yaml.v3"
)

func TestOntologyScenarioSixEndToEnd(t *testing.T) {
	path := os.Getenv("MULTICA_NUWA_SCENARIO_DOCUMENT")
	if path == "" {
		t.Skip("set MULTICA_NUWA_SCENARIO_DOCUMENT to the scenario-six acceptance attachment")
	}
	if _, err := nuwa.FromEnvironment(); err != nil {
		t.Fatal(err)
	}
	document, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	testAnnotationSubsetScenarioSix(t, func(t *testing.T, project string) string {
		return publishScenarioSix(t, project, filepath.Base(path), document)
	})
}

func publishScenarioSix(t *testing.T, project, filename string, document []byte) string {
	t.Helper()
	h := modelTestHandler(t)
	h.Bus = testHandler.Bus
	h.Storage = &mockStorage{}
	t.Setenv("MULTICA_NUWA_STATE", t.TempDir())
	var fail atomic.Bool
	var batches atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string
			Input []string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "scenario-embedding" ||
			r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer example-key" {
			t.Error("unexpected embedding model request")
			w.WriteHeader(400)
			return
		}
		batches.Add(1)
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		data := make([]map[string]any, len(req.Input))
		for i, value := range req.Input {
			digest := sha256.Sum256([]byte(value))
			vector := make([]float64, len(digest))
			for j, byteValue := range digest {
				vector[j] = float64(int(byteValue)-128) / 128
			}
			data[i] = map[string]any{"index": i, "embedding": vector}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer upstream.Close()
	saveModelForTest(t, h, map[string]any{
		"name": "Scenario six vectors", "base_url": upstream.URL + "/v1", "model": "scenario-embedding",
		"api_key": "example-key", "purpose": "embedding", "enabled": true, "is_default": true,
	}, "", 201)
	machine := uuid.NewString()
	runtime := dbfx.Runtime(t, "Scenario six extraction runtime", testutil.Cols{"daemon_id": machine})
	agent := dbfx.Agent(t, "Scenario six extraction agent", runtime)
	session := createHandlerTestChatSession(t, agent)
	dbfx.Exec(t, "UPDATE chat_session SET project_id=$1 WHERE id=$2", project, session)
	dbfx.Cleanup(t, "DELETE FROM nuwa_extraction WHERE chat_session_id=$1", session)
	enableOntologyExtraction(t, h, agent)
	attachment, run := sendOntologyAttachment(t, h, session, filename, document)
	claim, daemonRequest := ontologyRunRequests(t, machine)
	stopHeartbeat := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()
		for {
			select {
			case <-stopHeartbeat:
				return
			case <-heartbeat.C:
				request := daemonRequest(run, DaemonHeartbeatRequest{RuntimeID: runtime})
				response := httptest.NewRecorder()
				ctx, cancel := context.WithTimeout(request.Context(), 5*time.Second)
				testHandler.DaemonHeartbeat(response, request.WithContext(ctx))
				cancel()
				if response.Code != http.StatusOK {
					t.Errorf("fixture runtime heartbeat failed: %d %s", response.Code, response.Body.String())
					return
				}
			}
		}
	}()
	defer func() {
		close(stopHeartbeat)
		<-heartbeatDone
	}()
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running',runtime_id=$2,attempt=$3,dispatched_at=$4 WHERE id=$1",
		run, runtime, claim.Attempt, claim.DispatchedAt)
	var tools []nuwa.Tool
	testutil.Call(t, h.HarnessOntologyTools, daemonRequest(run, claim)).Want(200).JSON(&tools)
	if len(tools) != 1 || tools[0].Name != nuwa.ExtractionTool {
		t.Fatalf("extraction was not available to the chat run: %v", tools)
	}
	var row ontologySummary
	invoke := func(human bool, command ontologyCommand, status int) json.RawMessage {
		t.Helper()
		command.Revision = row.Revision
		var response *testutil.Response
		if human {
			req := withURLParam(newRequest(http.MethodPost, "/ontology", command), "sessionId", session)
			response = testutil.Call(t, h.UpdateChatOntology, withChatTestWorkspaceCtx(t, req))
		} else {
			response = testutil.Call(t, h.HarnessOntology, daemonRequest(run, map[string]any{"claim": claim, "command": command}))
		}
		var result struct {
			Extraction ontologySummary
			Result     json.RawMessage
		}
		if response.Code != status {
			t.Fatalf("%s: expected HTTP %d, got %d: %s", command.Action, status, response.Code, response.Text())
		}
		response.JSON(&result)
		if status < 300 {
			row = result.Extraction
		}
		return result.Result
	}
	runAction := func(human bool, action string, args map[string]any) json.RawMessage {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		result := invoke(human, ontologyCommand{Action: action, Arguments: raw}, 200)
		var outcome struct{ OK bool }
		if json.Unmarshal(result, &outcome) != nil || !outcome.OK {
			t.Fatalf("%s failed: %s", action, result)
		}
		return result
	}
	invoke(false, ontologyCommand{Action: "start", Domain: "标注", Materials: []ontologyMaterialSelection{
		{AttachmentID: attachment, StartLine: 863, EndLine: 1030},
	}}, 201)
	id := row.ID
	fail.Store(true)
	result := invoke(false, ontologyCommand{Action: "prepare"}, 200)
	if !strings.Contains(string(result), `"ok":false`) && !strings.Contains(string(result), `"ok": false`) {
		t.Fatalf("embedding outage was not reported: %s", result)
	}
	var resumed ontologySummary
	request := withURLParam(newRequest(http.MethodGet, "/ontology", nil), "sessionId", session)
	testutil.Call(t, h.GetChatOntology, withChatTestWorkspaceCtx(t, request)).Want(200).JSON(&resumed)
	if resumed.ID != id || resumed.Stage != "preparing" || batches.Load() == 0 {
		t.Fatalf("embedding failure did not preserve a recoverable extraction: %+v", resumed)
	}
	fail.Store(false)
	runAction(false, "prepare", nil)
	if row.Stage != "materials_review" || row.Dimensions != sha256.Size {
		t.Fatalf("embedding recovery did not record the working vector space: %+v", row)
	}
	invoke(false, ontologyCommand{Action: "confirm_materials"}, 403)
	runAction(true, "confirm_materials", map[string]any{"gaps": []string{"table", "contract", "sample"}})
	runAction(false, "build", map[string]any{"phase": 1})

	var cards struct {
		Tasks []struct {
			ID     string `json:"task_id"`
			Kind   string
			Prompt string
		}
	}
	if err := json.Unmarshal(runAction(false, "tasks", nil), &cards); err != nil || len(cards.Tasks) == 0 {
		t.Fatalf("no model task cards: %v", err)
	}
	entry := regexp.MustCompile(`(?m)^([0-9]+)\. (.+)$`)
	for _, card := range cards.Tasks {
		if card.Kind != "C2定类三问" {
			continue
		}
		answers := []map[string]any{}
		for _, match := range entry.FindAllStringSubmatch(card.Prompt, -1) {
			index, _ := strconv.Atoi(match[1])
			independent := "否"
			switch match[2] {
			case "图片", "任务", "数据", "用户", "标签体系":
				independent = "是"
			}
			answers = append(answers, map[string]any{"index": index, "q1": independent, "q2": "否", "q3": "否", "parent": "无"})
		}
		runAction(false, "answer", map[string]any{"task_id": card.ID, "result": map[string]any{"answers": answers}, "reason": "场景六验收固定答复，按材料里的独立业务对象分类。"})
	}
	for phase := 1; phase <= 4; phase++ {
		runAction(false, "build", map[string]any{"phase": phase})
	}
	correct := func(kind, name, identifier, paragraph string, fields map[string]any) {
		t.Helper()
		fields["source"] = "MAT-标注-001#P" + paragraph
		runAction(true, "correct_element", map[string]any{"kind": kind, "name": name, "create": true, "fields": fields})
		runAction(true, "correct_element", map[string]any{"kind": "en:" + kind, "name": name, "fields": map[string]string{"en_name": identifier}})
	}
	objects := []struct{ name, id, attribute, field, paragraph string }{
		{"数据集", "Dataset", "父数据集编号", "dataset_id", "35"},
		{"图片", "Image", "原始文件名", "original_filename", "18"},
		{"子集任务", "SubsetTask", "子任务编号", "task_id", "36"},
		{"标注版本", "AnnotationRevision", "正式标注版本号", "annotation_version", "75"},
		{"审核记录", "ReviewRecord", "审核结论", "review_outcome", "68"},
	}
	for _, obj := range objects {
		correct("object", obj.name, obj.id, obj.paragraph, map[string]any{"category": "读写对象"})
	}
	for _, behavior := range []struct{ name, id, object, paragraph, kind, argument, output string }{
		{"列出标注数据集", "ListDatasets", "数据集", "04", "查询", "projectId", "数据集清单"},
		{"预览可选图片", "PreviewSubset", "数据集", "22", "查询", "imageIds", "候选图片范围"},
		{"创建子集任务", "CreateSubset", "子集任务", "22", "命令", "previewId", "任务编号"},
		{"提交子集审核", "SubmitSubset", "子集任务", "62", "命令", "taskId", "当前送审版本"},
		{"回写正式标注", "WriteBack", "数据集", "72", "命令", "taskId", "回写收据"},
		{"查询子集任务", "ReadTask", "子集任务", "72", "查询", "taskId", "当前任务信息"},
		{"生成子集预标注", "PreannotateSubset", "子集任务", "44", "命令", "taskId", "初始标注结果"},
	} {
		correct("behavior", behavior.name, behavior.id, behavior.paragraph, map[string]any{
			"type": behavior.kind, "object": behavior.object,
			"params":  []map[string]any{{"name": behavior.argument, "type": "string", "required": true}},
			"returns": []string{behavior.output}, "note": "前置=满足对应标注规则；失败=返回缺项或冲突",
		})
	}
	rules := []struct{ name, id, object, paragraph, expression, behavior, objectID, behaviorID string }{
		{"仅选择有效未标注图片", "RuleEligibleImage", "图片", "22", "只有有效未标注的图片可以建单", "创建子集任务", "Image", "CreateSubset"},
		{"完成全量子集标注才可送审", "RuleCompleteSubset", "子集任务", "64", "漏标须指出具体图片并补齐后才能送审", "提交子集审核", "SubsetTask", "SubmitSubset"},
		{"审核通过才可回写", "RuleApprovedWriteback", "标注版本", "72", "审核通过后才能正式回写", "回写正式标注", "AnnotationRevision", "WriteBack"},
	}
	for _, rule := range rules {
		correct("rule", rule.name, rule.id, rule.paragraph, map[string]any{
			"type": "校验", "attribution": "M3", "object": rule.object, "expr": rule.expression,
			"message": rule.expression, "used_by": []string{rule.behavior},
		})
		var evidence struct {
			AttachmentID string `json:"attachment_id"`
			StartLine    int    `json:"start_line"`
		}
		raw := runAction(false, "evidence", map[string]any{"segment_id": "MAT-标注-001#P" + rule.paragraph})
		if err := json.Unmarshal(raw, &evidence); err != nil || evidence.AttachmentID != attachment || evidence.StartLine < 863 {
			t.Fatalf("rule %s lost its original attachment: %s", rule.id, raw)
		}
	}
	invalid := invoke(false, ontologyCommand{Action: "transcribe"}, 200)
	var rejection struct {
		OK     bool
		Errors []string `json:"validation_errors"`
	}
	if err := json.Unmarshal(invalid, &rejection); err != nil || rejection.OK || len(rejection.Errors) == 0 || row.Stage != "building" {
		t.Fatalf("candidate with missing M1 object references was accepted: %s", invalid)
	}
	for _, obj := range objects {
		runAction(true, "correct_element", map[string]any{"kind": "attr", "name": obj.name + "." + obj.attribute, "create": true,
			"fields": map[string]any{"name": obj.attribute, "object": obj.name, "type": "string", "source": "MAT-标注-001#P" + obj.paragraph}})
		runAction(true, "correct_element", map[string]any{"kind": "en:attribute", "name": obj.attribute, "fields": map[string]string{"en_name": obj.field}})
	}
	correct("scene", "部分图片标注", "AnnotateSubset", "01", map[string]any{
		"entry": "预览可选图片", "goal": "仅回写本次选中且经审核通过的图片",
		"steps": []map[string]string{
			{"type": "action", "ref": "预览可选图片"},
			{"type": "check", "ref": "仅选择有效未标注图片"},
			{"type": "confirm", "ref": "确认本次图片范围"},
			{"type": "action", "ref": "创建子集任务"},
			{"type": "confirm", "ref": "标注员完成本次选中图片的标注"},
			{"type": "check", "ref": "完成全量子集标注才可送审"},
			{"type": "action", "ref": "提交子集审核"},
			{"type": "confirm", "ref": "审核员审核该提交版本"},
			{"type": "check", "ref": "审核通过才可回写"},
			{"type": "action", "ref": "回写正式标注"},
		},
	})
	correct("flow", "子集标注回写流程", "SubsetAnnotationFlow", "01", map[string]any{
		"objects": []string{"数据集", "图片", "子集任务", "标注版本", "审核记录"},
		"activities": []map[string]string{
			{"name": "开始", "type": "开始", "next": "部分图片标注"},
			{"type": "场景调用", "use_case": "部分图片标注", "next": "结束"},
			{"name": "结束", "type": "结束"},
		},
	})
	runAction(false, "transcribe", nil)
	var files map[string]string
	if row.Stage != "candidate" || json.Unmarshal(row.Candidate, &files) != nil || !completeOntology(files) {
		t.Fatal("transcription did not produce a complete nine-file candidate")
	}
	m1 := scenarioModelRows(t, files, "m1-object-model.yaml", "aggregates")
	for _, obj := range objects {
		attrs, _ := m1[obj.id]["attributes"].([]any)
		if len(attrs) != 1 {
			t.Fatalf("object %s lost its evidence-backed attribute: %v", obj.id, m1[obj.id])
		}
		field, _ := attrs[0].(map[string]any)
		if field["name"] != obj.field || field["source"] != "MAT-标注-001#P"+obj.paragraph {
			t.Fatalf("unexpected attribute for %s: %v", obj.id, field)
		}
	}
	m2 := scenarioModelRows(t, files, "m2-behavior-model.yaml", "behaviors")
	m3 := scenarioModelRows(t, files, "m3-rule-model.yaml", "rules")
	for _, rule := range rules {
		item := m3[rule.id]
		usedBy, _ := item["used_by"].([]any)
		if item["object"] != rule.objectID || item["source"] != "MAT-标注-001#P"+rule.paragraph ||
			len(usedBy) != 1 || usedBy[0] != rule.behaviorID || m2[rule.behaviorID] == nil {
			t.Fatalf("rule %s lost its object, behavior or evidence: %v", rule.id, item)
		}
	}
	scene := scenarioModelRows(t, files, "m4-scene-model.yaml", "use_cases")["AnnotateSubset"]
	flow := scenarioModelRows(t, files, "m6-flow-model.yaml", "flows")["SubsetAnnotationFlow"]
	steps, _ := scene["steps"].([]any)
	activities, _ := flow["activities"].([]any)
	if scene["entry"] != "PreviewSubset" || len(steps) != 10 || len(activities) != 3 {
		t.Fatalf("candidate lost the scene or flow: %v / %v", scene, flow)
	}
	invoke(false, ontologyCommand{Action: "publish"}, 403)
	publication := runAction(true, "publish", nil)
	if row.Stage != "published" || row.ID != id {
		t.Fatal("the reviewed candidate was not published as the same version")
	}
	var published struct {
		Catalog struct {
			Manual []struct{ Element string }
		}
	}
	if err := json.Unmarshal(publication, &published); err != nil {
		t.Fatal(err)
	}
	preannotationGap := false
	for _, gap := range published.Catalog.Manual {
		if strings.Contains(gap.Element, "PreannotateSubset") {
			preannotationGap = true
			break
		}
	}
	if !preannotationGap {
		t.Fatalf("the published catalog lost the preannotation implementation gap: %v", published.Catalog.Manual)
	}
	t.Logf("published %d reviewed ontology files with %d-dimensional embeddings", len(files), row.Dimensions)
	return id
}

func scenarioModelRows(t *testing.T, files map[string]string, name, key string) map[string]map[string]any {
	t.Helper()
	var model map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(files[name]), &model); err != nil {
		t.Fatalf("invalid %s: %v", name, err)
	}
	var rows []map[string]any
	node := model[key]
	if err := node.Decode(&rows); err != nil {
		t.Fatalf("invalid %s in %s: %v", key, name, err)
	}
	byName := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		id, _ := row["name"].(string)
		byName[id] = row
	}
	return byName
}
