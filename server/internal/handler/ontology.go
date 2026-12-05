package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/harness"
	"github.com/multica-ai/multica/server/pkg/llm"
	"github.com/multica-ai/multica/server/pkg/nuwa"
)

type ontologyCommand struct {
	Action    string                      `json:"action"`
	Domain    string                      `json:"domain,omitempty"`
	Revision  int32                       `json:"revision,omitempty"`
	Materials []ontologyMaterialSelection `json:"materials,omitempty"`
	Arguments json.RawMessage             `json:"arguments,omitempty"`
}

type ontologyMaterialSelection struct {
	AttachmentID string `json:"attachment_id"`
	StartLine    int    `json:"start_line,omitempty"`
	EndLine      int    `json:"end_line,omitempty"`
}

type ontologyMaterial struct {
	ontologyMaterialSelection
	MessageID string `json:"message_id"`
	Filename  string `json:"filename"`
	Digest    string `json:"sha256"`
	InputName string `json:"input_name"`
}

type ontologySummary struct {
	ID         string          `json:"id"`
	Domain     string          `json:"domain"`
	Stage      string          `json:"stage"`
	Revision   int32           `json:"revision"`
	Dimensions int32           `json:"dimensions"`
	Materials  json.RawMessage `json:"materials"`
	Result     json.RawMessage `json:"result"`
	Candidate  json.RawMessage `json:"candidate,omitempty"`
}

func summarizeOntology(row db.NuwaExtraction) ontologySummary {
	return ontologySummary{
		ID: uuidToString(row.ID), Domain: row.Domain, Stage: row.Stage, Revision: row.Revision,
		Dimensions: row.Dimensions, Materials: row.Materials, Result: row.Result, Candidate: row.Candidate,
	}
}

func (h *Handler) chatOntology(w http.ResponseWriter, r *http.Request) (db.ChatSession, bool) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return db.ChatSession{}, false
	}
	workspaceID := ctxWorkspaceID(r.Context())
	session, ok := h.gatePublicChatSessionForUser(w, r, userID, workspaceID, chi.URLParam(r, "sessionId"))
	if !ok {
		return db.ChatSession{}, false
	}
	if actor, _ := h.resolveActor(r, userID, workspaceID); actor == "agent" || isMachineCredentialActor(r) {
		writeError(w, 403, "extraction reviews require a human chat participant")
		return db.ChatSession{}, false
	}
	return session, true
}

func (h *Handler) GetChatOntology(w http.ResponseWriter, r *http.Request) {
	chat, ok := h.chatOntology(w, r)
	if !ok {
		return
	}
	row, err := h.Queries.GetLatestOntologyExtraction(r.Context(), db.GetLatestOntologyExtractionParams{
		WorkspaceID: chat.WorkspaceID, ChatSessionID: chat.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 200, nil)
		return
	}
	if err != nil {
		writeError(w, 500, "cannot read ontology extraction")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, summarizeOntology(row))
}

func (h *Handler) UpdateChatOntology(w http.ResponseWriter, r *http.Request) {
	chat, ok := h.chatOntology(w, r)
	if !ok {
		return
	}
	var req ontologyCommand
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	h.runOntologyCommand(w, r, chat, req, true)
}

func (h *Handler) HarnessOntology(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Claim   harness.Claim   `json:"claim"`
		Command ontologyCommand `json:"command"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	task, err := h.loadHarnessRun(r, chi.URLParam(r, "taskId"), req.Claim)
	if err != nil || !task.ChatSessionID.Valid {
		writeError(w, 403, "extraction requires an active chat run")
		return
	}
	ctx := r.Context()
	agent, err := h.Queries.GetAgent(ctx, task.AgentID)
	if err != nil {
		writeError(w, 403, "extraction agent is unavailable")
		return
	}
	chat, err := h.Queries.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{
		WorkspaceID: agent.WorkspaceID, ID: task.ChatSessionID,
	})
	if err != nil || chat.AgentID != task.AgentID {
		writeError(w, 403, "extraction conversation is unavailable")
		return
	}
	if _, err = h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID: chat.CreatorID, WorkspaceID: chat.WorkspaceID,
	}); err != nil {
		writeError(w, 403, "chat creator is no longer a workspace member")
		return
	}
	if !h.canAccessPrivateAgent(ctx, agent, "member", uuidToString(chat.CreatorID), uuidToString(chat.WorkspaceID)) {
		writeError(w, 403, "chat creator can no longer use this agent")
		return
	}
	ctx = llm.WithCallScope(ctx, llm.CallScope{WorkspaceID: uuidToString(chat.WorkspaceID), TaskID: uuidToString(task.ID), SessionID: uuidToString(chat.ID), Purpose: "ontology_embedding"})
	h.runOntologyCommand(w, r.WithContext(ctx), chat, req.Command, false)
}

func (h *Handler) runOntologyCommand(w http.ResponseWriter, r *http.Request, chat db.ChatSession, req ontologyCommand, human bool) {
	ctx := r.Context()
	humanDecision := false
	switch req.Action {
	case "confirm_materials", "confirm_words", "confirm_elements", "correct_element", "human_answer", "publish":
		if !human {
			writeError(w, 403, "this decision requires the authenticated chat participant")
			return
		}
		humanDecision = true
	case "restart_embedding":
		if !human {
			writeError(w, 403, "changing the embedding model requires the authenticated chat participant")
			return
		}
	case "start", "status", "evidence", "tasks", "answer", "prepare", "build", "transcribe":
	default:
		writeError(w, 400, "unknown ontology action")
		return
	}
	config, err := h.Queries.GetAgentOntologyConfig(ctx, db.GetAgentOntologyConfigParams{
		AgentID: chat.AgentID, WorkspaceID: chat.WorkspaceID,
	})
	if err != nil || !config.ExtractionEnabled {
		writeError(w, 403, "Nuwa is disabled for this agent")
		return
	}
	runtime, err := nuwa.FromEnvironment()
	if err != nil {
		writeError(w, 503, err.Error())
		return
	}
	if h.ModelSecretBox == nil {
		writeError(w, 503, "model encryption is not configured")
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "cannot open ontology extraction")
		return
	}
	defer tx.Rollback(context.Background())
	q := h.Queries.WithTx(tx)
	if _, err := q.LockWorkspaceForChatSessionCreate(ctx, chat.WorkspaceID); err != nil {
		writeError(w, 404, "workspace is unavailable")
		return
	}
	// The chat lock also serializes the first extraction before a draft exists.
	var chatID pgtype.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM chat_session WHERE workspace_id=$1 AND id=$2 FOR NO KEY UPDATE NOWAIT`,
		chat.WorkspaceID, chat.ID).Scan(&chatID); err != nil {
		writeError(w, 409, "extraction is busy or the chat was removed")
		return
	}
	row, err := q.LockLatestOntologyExtraction(ctx, db.LockLatestOntologyExtractionParams{
		WorkspaceID: chat.WorkspaceID, ChatSessionID: chat.ID,
	})
	if req.Action == "start" {
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 500, "cannot load the current extraction")
			return
		}
		h.startOntology(w, r, tx, q, chat, runtime, req, row)
		return
	}
	if err != nil {
		writeError(w, 404, "start an extraction from chat attachments first")
		return
	}
	if row.EngineVersion != nuwa.Version {
		writeError(w, 409, "the extraction requires a different Nuwa release")
		return
	}
	read := req.Action == "status" || req.Action == "tasks" || req.Action == "evidence"
	if !read && (row.PublishedAt.Valid || req.Revision != row.Revision) {
		writeError(w, 409, "reload the current extraction before changing it")
		return
	}
	if req.Action == "restart_embedding" {
		var materials []ontologyMaterial
		if json.Unmarshal(row.Materials, &materials) != nil {
			writeError(w, 500, "cannot read the material snapshot")
			return
		}
		req.Domain = row.Domain
		req.Materials = make([]ontologyMaterialSelection, 0, len(materials))
		for _, material := range materials {
			req.Materials = append(req.Materials, material.ontologyMaterialSelection)
		}
		h.startOntology(w, r, tx, q, chat, runtime, req, row)
		return
	}
	if !validOntologyArguments(req) {
		message := "invalid extraction arguments"
		if req.Action == "answer" || req.Action == "human_answer" {
			message += ". Submit one card with arguments.task_id, arguments.result as non-null JSON matching the card's expect, and a non-empty arguments.reason."
		}
		writeError(w, 400, message)
		return
	}
	if (req.Action == "build" || req.Action == "transcribe") && row.Stage != "building" {
		writeError(w, 409, "confirm materials before building")
		return
	}
	if req.Action == "confirm_materials" && row.Stage != "materials_review" {
		writeError(w, 409, "prepare materials before confirming them")
		return
	}
	if req.Action == "prepare" && row.Stage != "preparing" && row.Stage != "materials_review" {
		writeError(w, 409, "prepare a new material revision before rebuilding")
		return
	}
	command := nuwa.Request{Action: req.Action, Domain: row.Domain, Arguments: req.Arguments}
	if req.Action == "build" {
		prior, err := q.GetPreviousOntologyExtraction(ctx, db.GetPreviousOntologyExtractionParams{
			WorkspaceID: row.WorkspaceID, ChatSessionID: row.ChatSessionID, Domain: row.Domain,
			CreatedAt: row.CreatedAt, ID: row.ID,
		})
		if err == nil {
			command.Prior = filepath.Join(runtime.State, uuidToString(chat.WorkspaceID), uuidToString(prior))
		}
	}
	if req.Action == "publish" {
		if row.Stage != "candidate" || json.Unmarshal(row.Candidate, &command.Files) != nil || len(command.Files) != 9 {
			writeError(w, 409, "review a complete candidate before publishing")
			return
		}
	}
	var embedding *nuwa.Embedding
	if req.Action == "prepare" {
		var pinned taskModelSnapshot
		plain, err := h.ModelSecretBox.Open(row.EmbeddingConfig)
		if err != nil || json.Unmarshal(plain, &pinned) != nil {
			writeError(w, 503, "cannot read the pinned embedding configuration")
			return
		}
		pinned.Model.ApiKeyEncrypted = pinned.Credential
		client, err := h.modelRowClient(pinned.Model)
		if err != nil {
			writeError(w, 503, "cannot open the pinned embedding model")
			return
		}
		embedding = &nuwa.Embedding{Client: client, Model: pinned.Model.UpstreamModel, Dimensions: int(row.Dimensions)}
		if human {
			ctx = llm.WithCallScope(ctx, llm.CallScope{WorkspaceID: uuidToString(chat.WorkspaceID), SessionID: uuidToString(chat.ID), Purpose: "ontology_embedding"})
		}
	}
	dir := filepath.Join(runtime.State, uuidToString(chat.WorkspaceID), uuidToString(row.ID))
	raw, err := runtime.Run(ctx, dir, command, embedding)
	if err != nil {
		writeError(w, 503, "Nuwa did not finish this action. Reopen the extraction to resume.")
		return
	}
	var output struct {
		OK      bool              `json:"ok"`
		Stage   string            `json:"stage"`
		Files   map[string]string `json:"files"`
		Catalog json.RawMessage   `json:"catalog"`
	}
	if json.Unmarshal(raw, &output) != nil {
		writeError(w, 502, "invalid extraction result")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if read {
		if req.Action == "evidence" && output.OK {
			raw = locateOntologyEvidence(dir, row.Materials, raw)
		}
		writeJSON(w, 200, map[string]any{"extraction": summarizeOntology(row), "result": json.RawMessage(raw)})
		return
	}
	if humanDecision && output.OK {
		inputDigest := sha256.Sum256(row.Candidate)
		resultDigest := sha256.Sum256(raw)
		decision, _ := json.Marshal([]map[string]any{{
			"actor_id": uuidToString(chat.CreatorID), "action": req.Action, "revision": row.Revision,
			"arguments": req.Arguments, "candidate_sha256": hex.EncodeToString(inputDigest[:]),
			"result_sha256": hex.EncodeToString(resultDigest[:]), "recorded_at": time.Now().UTC(),
		}})
		if err := q.AppendOntologyDecision(ctx, db.AppendOntologyDecisionParams{
			WorkspaceID: row.WorkspaceID, ID: row.ID, Decision: decision,
		}); err != nil {
			writeError(w, 500, "cannot record the ontology decision")
			return
		}
	}
	if output.OK && req.Action == "publish" {
		row, err = q.PublishOntologyExtraction(ctx, db.PublishOntologyExtractionParams{
			ID: row.ID, WorkspaceID: row.WorkspaceID, PublishedBy: chat.CreatorID, Catalog: output.Catalog,
		})
	} else {
		stage := row.Stage
		var candidate []byte
		if embedding != nil {
			row.Dimensions = int32(embedding.Dimensions)
			stage = "preparing"
		}
		if output.OK {
			switch req.Action {
			case "prepare":
				stage = "materials_review"
			case "confirm_materials":
				stage = "building"
			case "transcribe":
				if completeOntology(output.Files) {
					stage = "candidate"
					candidate, _ = json.Marshal(output.Files)
				}
			default:
				if stage == "candidate" {
					stage = "building"
				}
			}
		}
		if !output.OK {
			candidate = row.Candidate
		}
		row, err = q.UpdateOntologyExtraction(ctx, db.UpdateOntologyExtractionParams{
			ID: row.ID, WorkspaceID: row.WorkspaceID, Stage: stage, Dimensions: row.Dimensions,
			Result: raw, Candidate: candidate,
		})
	}
	if err != nil || tx.Commit(ctx) != nil {
		writeError(w, 500, "cannot save extraction progress")
		return
	}
	writeJSON(w, 200, map[string]any{"extraction": summarizeOntology(row), "result": json.RawMessage(raw)})
}

var domainPattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_-]{0,47}$`)

func removeOntologyStorage(workspaceID string, ids ...string) {
	root := os.Getenv("MULTICA_NUWA_STATE")
	if !filepath.IsAbs(root) || workspaceID == "" {
		return
	}
	dir := filepath.Join(append([]string{root, workspaceID}, ids...)...)
	if err := os.RemoveAll(dir); err != nil {
		slog.Warn("remove Nuwa work directory failed", "workspace_id", workspaceID, "error", err)
	}
}

func (h *Handler) startOntology(w http.ResponseWriter, r *http.Request, tx pgx.Tx, q *db.Queries, chat db.ChatSession, runtime nuwa.Runtime, req ontologyCommand, previous db.NuwaExtraction) {
	ctx := r.Context()
	if !domainPattern.MatchString(req.Domain) || len(req.Materials) == 0 || len(req.Materials) > 16 {
		writeError(w, 400, "provide a domain identifier and 1–16 chat attachments")
		return
	}
	if previous.ID.Valid {
		var prior []ontologyMaterial
		if json.Unmarshal(previous.Materials, &prior) == nil && previous.Domain == req.Domain && len(prior) == len(req.Materials) {
			same := true
			for i, material := range prior {
				same = same && material.ontologyMaterialSelection == req.Materials[i]
			}
			if same && req.Action != "restart_embedding" {
				writeJSON(w, 200, map[string]any{"extraction": summarizeOntology(previous)})
				return
			}
		}
		if req.Revision != previous.Revision {
			writeError(w, 409, "reload the current material revision")
			return
		}
	}
	model, err := q.GetDefaultWorkspaceModel(ctx, db.GetDefaultWorkspaceModelParams{
		WorkspaceID: chat.WorkspaceID, Purpose: modelPurposeEmbedding,
	})
	if err != nil {
		writeError(w, 409, "configure a default embedding model in workspace settings")
		return
	}
	plain, err := json.Marshal(taskModelSnapshot{Model: model, Credential: model.ApiKeyEncrypted})
	if err != nil {
		writeError(w, 500, "cannot pin the embedding configuration")
		return
	}
	sealed, err := h.ModelSecretBox.Seal(plain)
	if err != nil {
		writeError(w, 500, "cannot pin the embedding configuration")
		return
	}
	id := uuid.New()
	dir := filepath.Join(runtime.State, uuidToString(chat.WorkspaceID), id.String())
	input := filepath.Join(dir, "input")
	if os.MkdirAll(input, 0700) != nil {
		writeError(w, 503, "extraction storage is unavailable")
		return
	}
	saved := false
	defer func() {
		if !saved {
			_ = os.RemoveAll(dir)
		}
	}()
	materials := make([]ontologyMaterial, 0, len(req.Materials))
	for _, item := range req.Materials {
		material, data, err := h.snapshotOntologyMaterial(r, chat, item)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		material.InputName = fmt.Sprintf("%02d%s", len(materials)+1, strings.ToLower(filepath.Ext(material.Filename)))
		if os.WriteFile(filepath.Join(input, material.InputName), data, 0600) != nil {
			writeError(w, 503, "cannot write the material snapshot")
			return
		}
		materials = append(materials, material)
	}
	raw, _ := json.Marshal(materials)
	row, err := q.CreateOntologyExtraction(ctx, db.CreateOntologyExtractionParams{
		ID: pgtype.UUID{Bytes: id, Valid: true}, WorkspaceID: chat.WorkspaceID, ChatSessionID: chat.ID,
		CreatorID: chat.CreatorID, ProjectID: chat.ProjectID, Domain: req.Domain, EngineVersion: nuwa.Version,
		EmbeddingConfig: sealed, Materials: raw,
	})
	if err != nil || tx.Commit(ctx) != nil {
		writeError(w, 500, "cannot save the material snapshot")
		return
	}
	saved = true
	writeJSON(w, 201, map[string]any{"extraction": summarizeOntology(row)})
}

func (h *Handler) snapshotOntologyMaterial(r *http.Request, chat db.ChatSession, item ontologyMaterialSelection) (ontologyMaterial, []byte, error) {
	var material ontologyMaterial
	id, err := uuid.Parse(item.AttachmentID)
	if err != nil || h.Storage == nil {
		return material, nil, errors.New("chat attachment is unavailable")
	}
	attachment, err := h.Queries.GetAttachment(r.Context(), db.GetAttachmentParams{
		WorkspaceID: chat.WorkspaceID, ID: pgtype.UUID{Bytes: id, Valid: true},
	})
	if err != nil || attachment.ChatSessionID != chat.ID || !attachment.ChatMessageID.Valid || attachment.UploaderType != "member" {
		return material, nil, errors.New("select an attachment from a member message in this chat")
	}
	switch strings.ToLower(filepath.Ext(attachment.Filename)) {
	case ".md", ".txt", ".csv", ".json", ".sql":
	default:
		return material, nil, errors.New("select a Markdown, text, CSV, JSON or SQL attachment")
	}
	reader, err := h.Storage.GetReader(r.Context(), h.Storage.KeyFromURL(attachment.Url))
	if err != nil {
		return material, nil, errors.New("cannot read the attachment")
	}
	defer reader.Close()
	const maxSize = 2 << 20
	data, err := io.ReadAll(io.LimitReader(reader, maxSize+1))
	if err != nil || len(data) > maxSize || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return material, nil, errors.New("material must be a UTF-8 text file of at most 2 MiB")
	}
	digest := sha256.Sum256(data)
	material = ontologyMaterial{
		ontologyMaterialSelection: item, MessageID: uuidToString(attachment.ChatMessageID),
		Filename: attachment.Filename, Digest: hex.EncodeToString(digest[:]),
	}
	if item.StartLine != 0 || item.EndLine != 0 {
		lines := strings.Split(string(data), "\n")
		if item.StartLine < 1 || item.EndLine < item.StartLine || item.EndLine > len(lines) {
			return material, nil, errors.New("material line range is outside the attachment")
		}
		data = []byte(strings.Join(lines[item.StartLine-1:item.EndLine], "\n"))
	}
	return material, data, nil
}

func validOntologyArguments(command ontologyCommand) bool {
	if len(command.Arguments) > 256<<10 {
		return false
	}
	var args map[string]json.RawMessage
	if len(command.Arguments) > 0 && json.Unmarshal(command.Arguments, &args) != nil {
		return false
	}
	switch command.Action {
	case "build":
		var phase int
		return json.Unmarshal(args["phase"], &phase) == nil && phase >= 1 && phase <= 4
	case "answer", "human_answer":
		var taskID, reason string
		return json.Unmarshal(args["task_id"], &taskID) == nil && taskID != "" &&
			json.Unmarshal(args["reason"], &reason) == nil && strings.TrimSpace(reason) != "" &&
			len(args["result"]) > 0 && string(args["result"]) != "null"
	default:
		return true
	}
}

func completeOntology(files map[string]string) bool {
	if len(files) != 9 {
		return false
	}
	var manifest struct {
		Incomplete bool `json:"incomplete"`
	}
	return json.Unmarshal([]byte(files["manifest.json"]), &manifest) == nil && !manifest.Incomplete
}

func locateOntologyEvidence(dir string, materials, raw []byte) json.RawMessage {
	var item struct {
		InputName string `json:"input_name"`
		Text      string `json:"text"`
	}
	var records []ontologyMaterial
	if json.Unmarshal(raw, &item) != nil || json.Unmarshal(materials, &records) != nil || item.Text == "" {
		return raw
	}
	for _, material := range records {
		if material.InputName != item.InputName {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "input", material.InputName))
		if err != nil {
			return raw
		}
		offset := strings.Index(string(data), item.Text)
		if offset < 0 {
			return raw
		}
		start := strings.Count(string(data[:offset]), "\n") + max(1, material.StartLine)
		located, _ := json.Marshal(map[string]any{
			"ok": true, "text": item.Text, "attachment_id": material.AttachmentID, "message_id": material.MessageID,
			"filename": material.Filename, "sha256": material.Digest, "start_line": start, "end_line": start + strings.Count(item.Text, "\n"),
		})
		return located
	}
	return raw
}
