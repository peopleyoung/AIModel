package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/cli"
)

func inlineHarnessText(a harnessAttachmentData) bool {
	return len(a.Data) <= 65536 && utf8.Valid(a.Data) && !strings.ContainsRune(string(a.Data), '\x00') && (strings.HasPrefix(a.ContentType, "text/") || a.ContentType == "application/json" || a.ContentType == "application/xml")
}

// os.Root confines product file transfer to the work directory, including
// symlink resolution. These operations do not execute code or replay writes.
func downloadHarnessAttachment(ctx context.Context, run *Client, task Task, workDir string, raw []byte) ([]byte, error) {
	var args struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &args) != nil || !filepath.IsLocal(args.Path) {
		return nil, errors.New("invalid download path")
	}
	a, err := run.harnessAttachment(ctx, task, args.ID)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(args.Path), 0700); err != nil {
		return nil, err
	}
	file, err := root.OpenFile(args.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	_, err = file.Write(a.Data)
	err = errors.Join(err, file.Close())
	if err != nil {
		_ = root.Remove(args.Path)
		return nil, err
	}
	return json.Marshal(map[string]any{"path": args.Path, "bytes": len(a.Data), "content_type": a.ContentType})
}

func uploadHarnessArtifact(ctx context.Context, run *Client, base string, task Task, env map[string]string, workDir string, raw []byte) ([]byte, error) {
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &args) != nil || !filepath.IsLocal(args.Path) || !strings.HasPrefix(env["MULTICA_TOKEN"], "mat_") {
		return nil, errors.New("invalid artifact request")
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(args.Path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 20<<20 {
		return nil, errors.New("artifact is not a supported regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, (20<<20)+1))
	if err != nil || len(data) > 20<<20 {
		return nil, errors.New("artifact exceeds upload limit")
	}
	client := &cli.APIClient{BaseURL: strings.TrimRight(base, "/"), WorkspaceID: task.WorkspaceID, Token: env["MULTICA_TOKEN"], AgentID: task.AgentID, TaskID: task.ID, HTTPClient: run.client}
	var result cli.AttachmentResponse
	if task.ChatSessionID != "" {
		result, err = client.UploadChatAttachment(ctx, data, filepath.Base(args.Path), task.ID)
	} else {
		result, err = client.UploadIssueAttachment(ctx, data, filepath.Base(args.Path), task.IssueID)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}
