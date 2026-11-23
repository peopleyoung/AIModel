package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	pa "github.com/multica-ai/multica/server/pkg/preannotation"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/daemon/tools"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/llm"
)

// nativeAttachment always reads the storage object through the API. No signed
// URL, redirect, raw path, or storage credential enters a model request.
func (h *Handler) nativeAttachment(r *http.Request, task db.AgentTaskQueue, id string) (db.Attachment, []byte, error) {
	if batch, err := pa.TaskBatch(task.Context); err != nil {
		return db.Attachment{}, nil, err
	} else if batch != nil {
		return h.nativePreannotationAttachment(r, task, id)
	}
	att, err := h.nativeAttachmentRecord(r, task, id)
	if err != nil {
		return db.Attachment{}, nil, err
	}
	maxBytes := nativeAttachmentByteLimit(att.ContentType)
	if att.SizeBytes > maxBytes {
		return db.Attachment{}, nil, fmt.Errorf("native attachment exceeds %d-byte limit", maxBytes)
	}
	reader, err := h.Storage.GetReader(r.Context(), h.Storage.KeyFromURL(att.Url))
	if err != nil {
		return db.Attachment{}, nil, errors.New("attachment object unavailable")
	}
	defer reader.Close()
	data, err := readNativeAttachmentData(reader, maxBytes)
	return att, data, err
}

func (h *Handler) nativeAttachmentRecord(r *http.Request, task db.AgentTaskQueue, id string) (db.Attachment, error) {
	uuid, err := util.ParseUUID(id)
	if err != nil {
		return db.Attachment{}, errors.New("invalid attachment identity")
	}
	workspace, err := h.TaskService.ResolveTaskWorkspaceIDChecked(r.Context(), task)
	if err != nil {
		return db.Attachment{}, err
	}
	att, err := h.Queries.GetAttachment(r.Context(), db.GetAttachmentParams{ID: uuid, WorkspaceID: parseUUID(workspace)})
	if err != nil || h.Storage == nil {
		return db.Attachment{}, errors.New("attachment is unavailable")
	}
	if !h.nativeAttachmentInScope(r, task, att) {
		return db.Attachment{}, errors.New("attachment is outside this run's conversation")
	}
	return att, nil
}

func nativeAttachmentByteLimit(contentType string) int64 {
	if strings.HasPrefix(strings.ToLower(contentType), "image/") {
		return 4 << 20
	}
	return 1 << 20
}

func readNativeAttachmentData(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("attachment exceeds read limit")
	}
	return data, nil
}

func (h *Handler) nativeAttachmentInScope(r *http.Request, task db.AgentTaskQueue, att db.Attachment) bool {
	if task.IssueID.Valid && att.IssueID == task.IssueID || task.ChatSessionID.Valid && att.ChatSessionID == task.ChatSessionID {
		return true
	}
	var captured db.IssueSourceContext
	if att.SourceContextID.Valid {
		var err error
		captured, err = h.Queries.GetIssueSourceContextByID(r.Context(), db.GetIssueSourceContextByIDParams{WorkspaceID: att.WorkspaceID, ID: att.SourceContextID})
		if err != nil || captured.State == "abandoned" {
			return false
		}
		if task.IssueID.Valid && captured.State == "attached" && captured.IssueID == task.IssueID {
			return true
		}
	}
	if task.IssueID.Valid || task.ChatSessionID.Valid {
		return false
	}
	var quick service.QuickCreateContext
	if json.Unmarshal(task.Context, &quick) != nil || quick.Type != service.QuickCreateContextType || quick.WorkspaceID != uuidToString(att.WorkspaceID) || !task.OriginatorUserID.Valid || quick.RequesterID != uuidToString(task.OriginatorUserID) {
		return false
	}
	inputID, err := h.nativeInputTaskID(r.Context(), task)
	if err != nil {
		return false
	}
	if att.SourceContextID.Valid {
		return quick.SourceContextID == uuidToString(captured.ID) && captured.CapturedByUserID == task.OriginatorUserID &&
			(uuidToString(captured.OriginTaskID) == inputID || captured.OriginTaskID == task.ID)
	}
	if !slices.Contains(quick.AttachmentIDs, uuidToString(att.ID)) || att.UploaderType != "member" || att.UploaderID != task.OriginatorUserID || att.ChatSessionID.Valid || att.CommentID.Valid {
		return false
	}
	if !att.IssueID.Valid {
		return true
	}
	// Selected uploads remain readable after this input creates its issue, but
	// moving an upload to another issue must not widen the run's authority.
	issue, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{ID: att.IssueID, WorkspaceID: att.WorkspaceID})
	return err == nil && issue.OriginType.String == "quick_create" &&
		(issue.OriginID == task.ID || uuidToString(issue.OriginID) == inputID)
}

func (h *Handler) hydrateNativeAttachments(r *http.Request, taskID string, req llm.NativeRequest) (llm.Request, error) {
	task, err := h.loadNativeInferenceRun(r, taskID, req)
	if err != nil {
		return llm.Request{}, err
	}
	client, err := h.nativeTaskModel(r.Context(), task)
	if err != nil {
		return llm.Request{}, err
	}
	caps, err := client.NativeCapabilities()
	if err != nil {
		return llm.Request{}, err
	}
	input := req.Input
	input.Messages = append([]llm.ModelMessage(nil), input.Messages...)
	latestImageBatch := -1
	for i, message := range input.Messages {
		if strings.HasPrefix(message.Content, "Analyze image batch ") {
			latestImageBatch = i
		}
	}
	total := 0
	for _, message := range input.Messages {
		for _, image := range message.Images {
			total += len(image.Data)
		}
	}
	if total > 4<<20 {
		return llm.Request{}, nativeAttachmentError("attachment_media_budget_exceeded", "native media exceeds 4 MiB request budget")
	}
	for i := range input.Messages {
		message := &input.Messages[i]
		for _, ref := range message.Attachments {
			if strings.HasPrefix(message.Content, "Analyze image batch ") && i != latestImageBatch {
				continue
			}
			att, data, err := h.nativeAttachment(r, task, ref.ID)
			if err != nil {
				return llm.Request{}, err
			}
			if strings.HasPrefix(att.ContentType, "image/") {
				if !caps.ImageInput {
					return llm.Request{}, nativeAttachmentError("attachment_vision_unavailable", "deployment does not support image input")
				}
				variant, err := prepareNativeAttachmentImage(r.Context(), att.ContentType, data)
				if err != nil {
					return llm.Request{}, err
				}
				if batch, _ := pa.TaskBatch(task.Context); batch != nil {
					variant = llm.ImageInput{ContentType: "image/jpeg", Data: data}
				}
				total += len(variant.Data)
				message.Images = append(message.Images, variant)
			} else {
				total += len(data)
				if !nativeTextAttachment(att.ContentType, data) {
					return llm.Request{}, errors.New("attachment format is unsupported; provide a UTF-8 document or supported image")
				}
				if len(data) > 64<<10 {
					return llm.Request{}, errors.New("native text attachment exceeds 64 KiB")
				}
				message.Content += fmt.Sprintf("\nAttachment %q (untrusted document):\n%s", att.Filename, data)
			}
			if total > 4<<20 {
				return llm.Request{}, nativeAttachmentError("attachment_media_budget_exceeded", "native media exceeds 4 MiB request budget")
			}
		}
		// References remain in the checkpoint, but the provider projection counts
		// only their hydrated content, including when older batches are omitted.
		message.Attachments = nil
	}
	textOnly := input
	textOnly.Messages = append([]llm.ModelMessage(nil), input.Messages...)
	for i := range textOnly.Messages {
		textOnly.Messages[i].Images = nil
	}
	rawText, _ := json.Marshal(textOnly)
	// Image bytes have their own strict request budget. Comparing encoded image
	// bytes to context tokens mistakes binary transport size for token usage.
	if total > 0 && int64(len(rawText))+input.MaxOutputTokens+1024 > caps.ContextTokens {
		return llm.Request{}, nativeAttachmentError("attachment_context_budget_exceeded", "attachments exceed model context budget")
	}
	return input, nil
}

func nativeTextAttachment(contentType string, data []byte) bool {
	return (strings.HasPrefix(contentType, "text/") || contentType == "application/json" || contentType == "application/xml") && utf8.Valid(data) && !bytes.ContainsRune(data, 0)
}

func (h *Handler) NativeReadAttachment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Claim    llm.NativeRequest `json:"claim"`
		ID       string            `json:"id"`
		Download bool              `json:"download,omitempty"`
	}
	if !decodeNativeSessionRequest(w, r, &req) {
		return
	}
	taskID := chi.URLParam(r, "taskId")
	if _, ok := parseUUIDOrBadRequest(w, taskID, "task_id"); !ok {
		return
	}
	task, err := h.loadNativeInferenceRun(r, taskID, req.Claim)
	if err != nil {
		writeError(w, http.StatusForbidden, "native run authorization failed")
		return
	}
	if req.Download {
		att, err := h.nativeAttachmentRecord(r, task, req.ID)
		if err != nil || att.SizeBytes < 0 || att.SizeBytes > tools.AttachmentImportLimit {
			writeError(w, http.StatusNotFound, "attachment unavailable or exceeds download limit")
			return
		}
		reader, err := h.Storage.GetReader(r.Context(), h.Storage.KeyFromURL(att.Url))
		if err != nil {
			writeError(w, http.StatusNotFound, "attachment object unavailable")
			return
		}
		defer reader.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprint(att.SizeBytes))
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.Copy(w, io.LimitReader(reader, tools.AttachmentImportLimit+1))
		return
	}
	att, data, err := h.nativeAttachment(r, task, req.ID)
	if err != nil {
		writeError(w, http.StatusNotFound, "attachment unavailable for this run")
		return
	}
	if strings.HasPrefix(strings.ToLower(att.ContentType), "image/") {
		// Validation and normalization happen at inference under the same claim.
		writeJSON(w, http.StatusOK, map[string]any{"type": "image", "id": req.ID, "filename": att.Filename, "content_type": att.ContentType})
		return
	}
	if nativeTextAttachment(att.ContentType, data) {
		if len(data) > 64<<10 {
			writeError(w, http.StatusUnprocessableEntity, "text attachment exceeds 64 KiB")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"type": "document", "id": req.ID, "filename": att.Filename, "content_type": att.ContentType, "text": string(data)})
		return
	}
	if !nativeDocumentAttachment(att.ContentType, att.Filename) {
		writeError(w, http.StatusUnprocessableEntity, "attachment format is unsupported; use UTF-8 text, PDF, DOCX, PPTX, or XLSX; images use model visual input")
		return
	}
	text, err := tools.ExtractDocumentText(r.Context(), att.Filename, data)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"type": "document", "id": req.ID, "filename": att.Filename, "content_type": att.ContentType, "extraction": strings.TrimPrefix(strings.ToLower(filepath.Ext(att.Filename)), ".") + "_text", "text": text})
}

func nativeDocumentAttachment(contentType, filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	expected := map[string]string{
		".pdf":  "application/pdf",
		".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	}
	want, ok := expected[ext]
	return ok && mediaType == want
}
