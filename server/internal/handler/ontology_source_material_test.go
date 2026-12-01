package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type ontologyMaterialTestScope struct{ ws, owner, member string }

func newOntologyMaterialTestScope(t *testing.T) ontologyMaterialTestScope {
	t.Helper()
	suffix := uuid.NewString()
	ws := dbfx.Workspace(t, "Ontology materials", "ontology-"+suffix)
	owner := dbfx.User(t, "Ontology owner", suffix+"-owner@example.test")
	member := dbfx.User(t, "Ontology member", suffix+"-member@example.test")
	dbfx.Member(t, ws, owner, "owner")
	dbfx.Member(t, ws, member, "member")
	dbfx.Cleanup(t, "DELETE FROM ontology_source_material WHERE workspace_id=$1", ws)
	dbfx.Cleanup(t, "DELETE FROM ontology_source_material_revision WHERE workspace_id=$1", ws)
	return ontologyMaterialTestScope{ws, owner, member}
}

func (s ontologyMaterialTestScope) request(method, path, user string, body any, params ...string) *http.Request {
	req := testutil.JSONRequest(method, path, body)
	testutil.WithHeaders(req, "X-User-ID", user, "X-Workspace-ID", s.ws)
	return testutil.WithURLParams(req, append([]string{"id", s.ws}, params...)...)
}

func ontologyMaterialInput() map[string]any {
	return map[string]any{
		"name": "Repair procedure", "material_type": "procedure",
		"original_source": "Maintainer handbook", "source_version": "2026-12",
		"code_nature": "not_code", "access_scope": "workspace",
		"content": "Assign an owner when a repair order opens.",
	}
}

func TestOntologyMaterialStaleRevisionCannotOverwriteAccess(t *testing.T) {
	s := newOntologyMaterialTestScope(t)
	var created struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.owner, ontologyMaterialInput())).Want(201).JSON(&created)
	input := ontologyMaterialInput()
	input["expected_revision"] = 1
	input["access_scope"] = "maintainers"
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/materials", s.owner, input, "materialId", created.Material.ID)).Want(200)
	input["access_scope"] = "workspace"
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/materials", s.owner, input, "materialId", created.Material.ID)).Want(409)
	var current struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.GetOntologySourceMaterial, s.request("GET", "/materials", s.owner, nil, "materialId", created.Material.ID)).Want(200).JSON(&current)
	if current.Material.LatestRevision != 2 || current.Material.AccessScope != "maintainers" {
		t.Fatalf("stale edit changed material: %+v", current.Material)
	}
}

func TestOntologyMaterialRestrictedHeadProtectsEarlierSnapshots(t *testing.T) {
	s := newOntologyMaterialTestScope(t)
	var created struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.owner, ontologyMaterialInput())).Want(201).JSON(&created)
	input := ontologyMaterialInput()
	input["expected_revision"] = 1
	input["access_scope"] = "maintainers"
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/materials", s.owner, input, "materialId", created.Material.ID)).Want(200)
	testutil.Call(t, testHandler.GetOntologySourceMaterialRevision, s.request("GET", "/materials/1", s.member, nil, "materialId", created.Material.ID, "revision", "1")).Want(404)
	testutil.Call(t, testHandler.GetOntologySourceMaterialRevision, s.request("GET", "/materials/1", s.owner, nil, "materialId", created.Material.ID, "revision", "1")).Want(200)
	input["expected_revision"] = 2
	input["access_scope"] = "workspace"
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/materials", s.owner, input, "materialId", created.Material.ID)).Want(200)
	testutil.Call(t, testHandler.GetOntologySourceMaterialRevision, s.request("GET", "/materials/2", s.member, nil, "materialId", created.Material.ID, "revision", "2")).Want(404)
	testutil.Call(t, testHandler.GetOntologySourceMaterialRevision, s.request("GET", "/materials/1", s.member, nil, "materialId", created.Material.ID, "revision", "1")).Want(200)
}

func TestOntologyMaterialProjectResourceReferencesAreWorkspaceScoped(t *testing.T) {
	s := newOntologyMaterialTestScope(t)
	other := newOntologyMaterialTestScope(t)
	project := dbfx.Project(t, "Source project", testutil.Cols{"workspace_id": s.ws})
	resource := dbfx.Insert(t, "project_resource", testutil.Cols{
		"workspace_id": s.ws, "project_id": project, "resource_type": "github_repo",
		"resource_ref": `{"url":"https://example.test/source.git","ref":"fixed-revision"}`,
	})
	input := ontologyMaterialInput()
	input["project_resource_id"] = resource
	var created struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.member, input)).Want(201).JSON(&created)
	got := testutil.Call(t, testHandler.GetOntologySourceMaterialRevision, s.request("GET", "/materials/1", s.member, nil, "materialId", created.Material.ID, "revision", "1")).Want(200).Map()
	if got["project_resource_id"] != resource || got["content"] != input["content"] {
		t.Fatalf("snapshot lost source identity or content: %+v", got)
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, other.request("POST", "/materials", other.member, input)).Want(404)
	input["project_resource_id"] = "not-a-uuid"
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.member, input)).Want(400)
	req := testutil.JSONRequest("DELETE", "/projects/"+project+"/resources/"+resource, nil)
	testutil.WithHeaders(req, "X-User-ID", s.owner, "X-Workspace-ID", s.ws)
	req = testutil.WithURLParams(req, "id", project, "resourceId", resource)
	testutil.Call(t, testHandler.DeleteProjectResource, req).Want(204)
	testutil.Call(t, testHandler.GetOntologySourceMaterialRevision, s.request("GET", "/materials/1", s.member, nil, "materialId", created.Material.ID, "revision", "1")).Want(404)
}

func TestOntologyMaterialPreservesContentSummary(t *testing.T) {
	s := newOntologyMaterialTestScope(t)
	input := ontologyMaterialInput()
	input["content_summary"] = "Owner assignment rules for repair orders."
	got := testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.member, input)).Want(201).Map()
	revision, ok := got["revision"].(map[string]any)
	if !ok || revision["content_summary"] != input["content_summary"] {
		t.Fatalf("content summary not preserved: %+v", got)
	}
}

func TestOntologyMaterialScopeAuthorizationUsesNormalizedInput(t *testing.T) {
	s := newOntologyMaterialTestScope(t)
	var created struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.member, ontologyMaterialInput())).Want(201).JSON(&created)
	for _, scope := range []string{"maintainers", " maintainers ", "\tmaintainers\n"} {
		t.Run(scope, func(t *testing.T) {
			input := ontologyMaterialInput()
			input["access_scope"] = scope
			testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.member, input)).Want(403)
			input["expected_revision"] = 1
			testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, s.request("PUT", "/materials", s.member, input, "materialId", created.Material.ID)).Want(403)
		})
	}
}

func TestOntologyMaterialMachineCredentialsCannotReadMaintainerSnapshots(t *testing.T) {
	s := newOntologyMaterialTestScope(t)
	input := ontologyMaterialInput()
	input["access_scope"] = "maintainers"
	var created struct {
		Material service.OntologySourceMaterial `json:"material"`
	}
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.owner, input)).Want(201).JSON(&created)
	for _, source := range []string{"task_token", "cloud_pat"} {
		t.Run(source, func(t *testing.T) {
			req := s.request("GET", "/materials/1", s.owner, nil, "materialId", created.Material.ID, "revision", "1")
			req.Header.Set("X-Actor-Source", source)
			testutil.Call(t, testHandler.GetOntologySourceMaterialRevision, req).Want(404)
			req = s.request("GET", "/materials", s.owner, nil)
			req.Header.Set("X-Actor-Source", source)
			var page service.OntologySourceMaterialPage
			testutil.Call(t, testHandler.ListOntologySourceMaterials, req).Want(200).JSON(&page)
			if len(page.Items) != 0 {
				t.Fatalf("machine listed maintainer materials: %+v", page)
			}
		})
	}
}

func TestOntologyMaterialPaginationAndWorkspaceIsolation(t *testing.T) {
	s := newOntologyMaterialTestScope(t)
	other := newOntologyMaterialTestScope(t)
	ids := make([]string, 0, 3)
	for _, scope := range []string{"workspace", "workspace", "maintainers"} {
		input := ontologyMaterialInput()
		input["access_scope"] = scope
		var created struct {
			Material service.OntologySourceMaterial `json:"material"`
		}
		testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.owner, input)).Want(201).JSON(&created)
		ids = append(ids, created.Material.ID)
	}
	var first, second service.OntologySourceMaterialPage
	testutil.Call(t, testHandler.ListOntologySourceMaterials, s.request("GET", "/materials?limit=1", s.member, nil)).Want(200).JSON(&first)
	if len(first.Items) != 1 || first.NextCursor == "" || first.Items[0].AccessScope != "workspace" {
		t.Fatalf("invalid first page: %+v", first)
	}
	testutil.Call(t, testHandler.ListOntologySourceMaterials, s.request("GET", "/materials?limit=1&cursor="+first.NextCursor, s.member, nil)).Want(200).JSON(&second)
	if len(second.Items) != 1 || second.NextCursor != "" || first.Items[0].ID == second.Items[0].ID {
		t.Fatalf("pagination duplicated or lost records: first=%+v second=%+v", first, second)
	}
	testutil.Call(t, testHandler.ListOntologySourceMaterials, other.request("GET", "/materials?cursor="+first.NextCursor, other.member, nil)).Want(400)
	testutil.Call(t, testHandler.ListOntologySourceMaterials, s.request("GET", "/materials?cursor="+first.NextCursor, s.owner, nil)).Want(400)
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=1&limit=2", "?path=/etc/passwd", "?cursor=invalid"} {
		testutil.Call(t, testHandler.ListOntologySourceMaterials, s.request("GET", "/materials"+query, s.member, nil)).Want(400)
	}
	testutil.Call(t, testHandler.GetOntologySourceMaterial, other.request("GET", "/materials", other.owner, nil, "materialId", ids[0])).Want(404)
	testutil.Call(t, testHandler.GetOntologySourceMaterialRevision, other.request("GET", "/materials", other.owner, nil, "materialId", ids[0], "revision", "1")).Want(404)
	testutil.Call(t, testHandler.GetOntologySourceMaterial, s.request("GET", "/materials", other.owner, nil, "materialId", ids[0])).Want(404)
	input := ontologyMaterialInput()
	input["expected_revision"] = 1
	testutil.Call(t, testHandler.AddOntologySourceMaterialRevision, other.request("PUT", "/materials", other.owner, input, "materialId", ids[0])).Want(404)
	for _, source := range []string{"task_token", "cloud_pat"} {
		req := s.request("POST", "/materials", s.owner, ontologyMaterialInput())
		req.Header.Set("X-Actor-Source", source)
		testutil.Call(t, testHandler.CreateOntologySourceMaterial, req).Want(403)
	}
	req := s.request("GET", "/materials", s.owner, nil)
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Workspace-ID", other.ws)
	testutil.Call(t, testHandler.ListOntologySourceMaterials, req).Want(403)
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.member, map[string]any{"path": "/etc/passwd"})).Want(400)
}

func TestOntologyMaterialContentLimitAppliesToDecodedUTF8(t *testing.T) {
	s := newOntologyMaterialTestScope(t)
	input := ontologyMaterialInput()
	input["content"] = strings.Repeat("<", 1<<20)
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.member, input)).Want(201)
	input["content"] = strings.Repeat("界", (1<<20)/3+1)
	testutil.Call(t, testHandler.CreateOntologySourceMaterial, s.request("POST", "/materials", s.member, input)).Want(400)
}
