package assetimport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/assetstore"
	"github.com/multica-ai/multica/server/internal/service"
)

type Client interface {
	GetJSON(context.Context, string, any) error
	PostJSON(context.Context, string, any, any) error
	PutJSON(context.Context, string, any, any) error
	PutAssetPart(context.Context, string, string, int64, io.Reader) error
}
type Target struct {
	ServerURL   string `json:"server_url"`
	WorkspaceID string `json:"workspace_id"`
	AssetID     string `json:"asset_id"`
	VersionID   string `json:"version_id"`
}
type Plan struct {
	Version           int                       `json:"version"`
	Target            Target                    `json:"target"`
	NodeID            string                    `json:"node_id"`
	Root              string                    `json:"root"`
	RelativeDirectory string                    `json:"relative_directory"`
	Role              string                    `json:"role"`
	Files             []service.AssetFileInput  `json:"files"`
	Declaration       service.AssetVersionInput `json:"declaration"`
	Digest            string                    `json:"digest"`
}
type Result struct {
	Files       int    `json:"files"`
	Bytes       int64  `json:"bytes"`
	Publication string `json:"publication_status"`
	HumanReview string `json:"human_review"`
}

func (t Target) validate() error {
	u, err := url.Parse(t.ServerURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return service.ErrAssetInvalid
	}
	for _, s := range []string{t.WorkspaceID, t.AssetID, t.VersionID} {
		id, err := uuid.Parse(s)
		if err != nil || id.String() != s {
			return service.ErrAssetInvalid
		}
	}
	return nil
}
func (t Target) base() string    { return "/api/workspaces/" + t.WorkspaceID }
func (t Target) asset() string   { return t.base() + "/assets/" + t.AssetID }
func (t Target) version() string { return t.asset() + "/versions/" + t.VersionID }
func planDigest(p Plan) string {
	p.Digest = ""
	raw, _ := json.Marshal(p)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func readTarget(ctx context.Context, c Client, t Target) (service.AssetDetail, service.AssetVersionInput, []service.AssetFileResponse, error) {
	var detail service.AssetDetail
	var declaration service.AssetVersionInput
	if err := t.validate(); err != nil {
		return detail, declaration, nil, err
	}
	if err := c.GetJSON(ctx, t.version(), &detail); err != nil {
		return detail, declaration, nil, err
	}
	if detail.Asset.ID.String() != t.AssetID || detail.Asset.WorkspaceID.String() != t.WorkspaceID || detail.Version.ID.String() != t.VersionID || detail.Version.AssetID.String() != t.AssetID || detail.Version.WorkspaceID.String() != t.WorkspaceID || detail.Version.PublicationStatus != "draft" || detail.Asset.ArchivedAt.Valid {
		return detail, declaration, nil, service.ErrAssetConflict
	}
	declaration = service.AssetVersionInput{Revision: detail.Version.Revision, Label: detail.Version.Label, SourceSummary: detail.Version.SourceSummary}
	if err := service.DecodeAssetInput(strings.NewReader(string(detail.Version.Metadata)), &declaration.Metadata); err != nil {
		return detail, declaration, nil, err
	}
	var files []service.AssetFileResponse
	cursor := ""
	seen := map[string]bool{}
	for {
		if seen[cursor] {
			return detail, declaration, nil, service.ErrAssetInvalid
		}
		seen[cursor] = true
		var page service.AssetPage[service.AssetFileResponse]
		if err := c.GetJSON(ctx, t.version()+"/files?limit=100&cursor="+url.QueryEscape(cursor), &page); err != nil {
			return detail, declaration, nil, err
		}
		files = append(files, page.Items...)
		if len(files) > 1000 || len(seen) > 1000 {
			return detail, declaration, nil, service.ErrAssetQuota
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	for _, f := range files {
		var size *int64
		if f.SizeBytes.Valid {
			v := f.SizeBytes.Int64
			size = &v
		}
		declaration.Files = append(declaration.Files, service.AssetFileInput{RelativePath: f.RelativePath, Role: f.Role, SizeBytes: size, SHA256: f.Sha256.String, ContentType: f.ContentType})
	}
	for _, l := range detail.Locations {
		ref := ""
		if l.ReferenceID.Valid {
			ref = l.ReferenceID.String()
		}
		declaration.Locations = append(declaration.Locations, service.AssetLocationInput{Kind: l.Kind, ReferenceID: ref, Node: l.Node, Path: l.Path, Description: l.Description})
	}
	for _, r := range detail.Relations {
		declaration.Relations = append(declaration.Relations, service.AssetRelationInput{Kind: r.Kind, SourceVersionID: r.SourceVersionID.String()})
	}
	return detail, declaration, files, nil
}
func storageLimit(ctx context.Context, c Client, t Target) (int64, error) {
	var limits struct {
		Enabled bool  `json:"enabled"`
		Max     int64 `json:"max_file_bytes"`
	}
	if err := c.GetJSON(ctx, t.base()+"/asset-storage", &limits); err != nil {
		return 0, err
	}
	if !limits.Enabled {
		return 0, service.ErrAssetStorageDisabled
	}
	if limits.Max < 0 || limits.Max > assetstore.MaxPartSize*assetstore.MaxParts {
		return 0, service.ErrAssetInvalid
	}
	return limits.Max, nil
}

// Preview reads metadata and hashes local files. It performs no remote writes.
func Preview(ctx context.Context, c Client, t Target, policy Policy, root, relative, role string) (Plan, error) {
	p := Plan{Version: 1, Target: t, NodeID: policy.NodeID, Root: root, RelativeDirectory: relative, Role: role}
	if err := t.validate(); err != nil {
		return p, err
	}
	if policy.WorkspaceID != t.WorkspaceID {
		return p, ErrPolicy
	}
	limit, err := storageLimit(ctx, c, t)
	if err != nil {
		return p, err
	}
	d, err := OpenDirectory(policy, root, relative)
	if err != nil {
		return p, err
	}
	defer d.Close()
	p.Files, err = d.Scan(ctx, role, limit)
	if err != nil {
		return p, err
	}
	_, p.Declaration, _, err = readTarget(ctx, c, t)
	if err != nil {
		return p, err
	}
	byPath := map[string]service.AssetFileInput{}
	for _, f := range p.Declaration.Files {
		byPath[f.RelativePath] = f
	}
	for _, f := range p.Files {
		byPath[f.RelativePath] = f
	}
	p.Declaration.Files = nil
	for _, f := range byPath {
		p.Declaration.Files = append(p.Declaration.Files, f)
	}
	if len(p.Declaration.Files) > 1000 {
		return p, service.ErrAssetQuota
	}
	sort.Slice(p.Declaration.Files, func(i, j int) bool { return p.Declaration.Files[i].RelativePath < p.Declaration.Files[j].RelativePath })
	raw, _ := json.Marshal(p.Files)
	sourceHash := sha256.Sum256(raw)
	location := service.AssetLocationInput{Kind: "external", Node: policy.NodeID, Path: root + "/" + relative, Description: "Node-local directory import; source manifest SHA-256 " + hex.EncodeToString(sourceHash[:]) + "; source retained"}
	found := false
	for _, l := range p.Declaration.Locations {
		if l == location {
			found = true
		}
	}
	if !found {
		p.Declaration.Locations = append(p.Declaration.Locations, location)
	}
	p.Digest = planDigest(p)
	return p, nil
}
func canonicalDeclaration(in service.AssetVersionInput) string {
	in.Revision = 0
	in.Files = append([]service.AssetFileInput(nil), in.Files...)
	in.Locations = append([]service.AssetLocationInput(nil), in.Locations...)
	in.Relations = append([]service.AssetRelationInput(nil), in.Relations...)
	sort.Slice(in.Files, func(i, j int) bool { return in.Files[i].RelativePath < in.Files[j].RelativePath })
	sort.Slice(in.Locations, func(i, j int) bool {
		a, _ := json.Marshal(in.Locations[i])
		b, _ := json.Marshal(in.Locations[j])
		return string(a) < string(b)
	})
	sort.Slice(in.Relations, func(i, j int) bool { return in.Relations[i].SourceVersionID < in.Relations[j].SourceVersionID })
	raw, _ := json.Marshal(in)
	return string(raw)
}
func sameFiles(a, b []service.AssetFileInput) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// Commit reuses a durable server upload per planned file. Restarting with the
// same private plan recovers server parts without persisting credentials or
// provider keys. A changed declaration or source requires a new preview.
func Commit(ctx context.Context, c Client, t Target, policy Policy, p Plan, progress func(string, int64, int64)) (Result, error) {
	result := Result{Publication: "draft", HumanReview: "unknown"}
	if p.Version != 1 || p.Target != t || p.Digest != planDigest(p) || p.Declaration.Revision < 1 || len(p.Files) == 0 || len(p.Files) > 1000 {
		return result, service.ErrAssetInvalid
	}
	if err := t.validate(); err != nil {
		return result, err
	}
	if policy.WorkspaceID != t.WorkspaceID || policy.NodeID != p.NodeID {
		return result, ErrPolicy
	}
	limit, err := storageLimit(ctx, c, t)
	if err != nil {
		return result, err
	}
	d, err := OpenDirectory(policy, p.Root, p.RelativeDirectory)
	if err != nil {
		return result, err
	}
	defer d.Close()
	source, err := d.Scan(ctx, p.Role, limit)
	if err != nil {
		return result, err
	}
	if !sameFiles(source, p.Files) {
		return result, ErrSourceChanged
	}
	_, current, files, err := readTarget(ctx, c, t)
	if err != nil {
		return result, err
	}
	if current.Revision == p.Declaration.Revision {
		var saved service.AssetVersionResponse
		if err = c.PutJSON(ctx, t.version(), p.Declaration, &saved); err != nil {
			return result, err
		}
		if saved.Revision != p.Declaration.Revision+1 {
			return result, service.ErrAssetConflict
		}
		_, current, files, err = readTarget(ctx, c, t)
		if err != nil {
			return result, err
		}
	}
	if current.Revision != p.Declaration.Revision+1 || canonicalDeclaration(current) != canonicalDeclaration(p.Declaration) {
		return result, service.ErrAssetConflict
	}
	byPath := map[string]service.AssetFileResponse{}
	for _, f := range files {
		byPath[f.RelativePath] = f
	}
	for _, f := range p.Files {
		declared, ok := byPath[f.RelativePath]
		if !ok || f.SizeBytes == nil || declared.Sha256.String != f.SHA256 || declared.SizeBytes.Int64 != *f.SizeBytes {
			return result, service.ErrAssetConflict
		}
		if !declared.Managed {
			token := uuid.NewSHA1(uuid.NameSpaceOID, []byte(p.Digest+"\x00"+f.RelativePath)).String()
			var upload service.AssetUploadState
			if err = c.PostJSON(ctx, t.version()+"/uploads", service.AssetUploadInput{FileID: declared.ID.String(), Revision: current.Revision, ClientToken: token}, &upload); err != nil {
				return result, err
			}
			if err = uploadFile(ctx, c, t, d, f, declared.ID.String(), upload, progress); err != nil {
				return result, fmt.Errorf("import %s: %w", f.RelativePath, err)
			}
		}
		result.Files++
		result.Bytes += *f.SizeBytes
	}
	final, err := d.Scan(ctx, p.Role, limit)
	if err != nil {
		return result, err
	}
	if !sameFiles(final, p.Files) {
		return result, ErrSourceChanged
	}
	return result, nil
}

func uploadFile(ctx context.Context, c Client, t Target, d *Directory, file service.AssetFileInput, fileID string, u service.AssetUploadState, progress func(string, int64, int64)) error {
	if u.AssetID.String() != t.AssetID || u.VersionID.String() != t.VersionID || u.FileID.String() != fileID || u.SizeBytes != *file.SizeBytes || u.SHA256 != file.SHA256 || u.SourceKind != "" {
		return service.ErrAssetConflict
	}
	f, err := d.OpenFile(file.RelativePath)
	if err != nil {
		return err
	}
	defer f.Close()
	hash, n, err := Digest(ctx, io.LimitReader(f, *file.SizeBytes+1))
	if err != nil {
		return err
	}
	if hash != file.SHA256 || n != *file.SizeBytes {
		return ErrSourceChanged
	}
	base := t.base() + "/asset-uploads/" + u.ID.String()
	if err = c.GetJSON(ctx, base, &u); err != nil {
		return err
	}
	if u.State == "complete" {
		return nil
	}
	if u.State == "initializing" {
		if err = c.PostJSON(ctx, base+"/start", nil, &u); err != nil {
			return err
		}
	}
	if u.State != "uploading" && u.State != "sealing" {
		return service.ErrAssetConflict
	}
	if u.PartSize < assetstore.MinPartSize || u.PartSize > assetstore.MaxPartSize || u.PartCount < 1 || u.PartCount > assetstore.MaxParts || int64(u.PartCount) != max(int64(1), (u.SizeBytes+u.PartSize-1)/u.PartSize) {
		return service.ErrAssetInvalid
	}
	done := map[int32]bool{}
	for _, part := range u.CompletedParts {
		if part < 1 || part > u.PartCount {
			return service.ErrAssetInvalid
		}
		done[part] = true
	}
	if u.State == "uploading" {
		for number := int32(1); number <= u.PartCount; number++ {
			if err = ctx.Err(); err != nil {
				return err
			}
			if done[number] {
				continue
			}
			offset := int64(number-1) * u.PartSize
			size := min(u.PartSize, u.SizeBytes-offset)
			digest, _, err := Digest(ctx, io.NewSectionReader(f, offset, size))
			if err != nil {
				return err
			}
			if err = c.PutAssetPart(ctx, base+"/parts/"+fmt.Sprint(number), digest, size, io.NewSectionReader(f, offset, size)); err != nil {
				return err
			}
			if progress != nil {
				progress(file.RelativePath, offset+size, u.SizeBytes)
			}
		}
	}
	if err = c.PostJSON(ctx, base+"/complete", nil, &u); err != nil {
		return err
	}
	if u.State != "complete" {
		return service.ErrAssetConflict
	}
	return nil
}
