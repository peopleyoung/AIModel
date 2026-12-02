package handler

import (
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestTrainingInputAuthorizationIsScopedAndIndependentOfG2(t *testing.T) {
	scope, process := trainingDatasetReadyProcess(t)
	id := process["id"].(string)
	params := []string{"processId", id}
	dbfx.Cleanup(t, "DELETE FROM asset_training_approval WHERE workspace_id=$1", scope.ws)
	record := managedTrainingDataset(t, scope, reviewedDatasetManifest(), false)
	in := trainingDatasetInput(record)
	testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, in, params...)).Want(201)

	get := func() map[string]any {
		return testutil.Call(t, testHandler.GetTrainingInputAuthorization, scope.request("GET", "/", scope.owner, nil, params...)).Want(200).Map()
	}
	before := get()
	if before["state"] != "awaiting_authorization" || before["g2_state"] != "ready" || before["can_authorize"] != true {
		t.Fatalf("authorization should be available independently of G2: %v", before)
	}
	approve := map[string]any{"scope_digest": before["scope_digest"], "client_token": uuid.NewString(), "action": "authorize", "reason": "Verified exact contents for the current managed training process", "confirmed": true}
	testutil.Call(t, testHandler.SetTrainingInputAuthorization, scope.request("POST", "/", scope.member, approve, params...)).Want(403)
	asAgent := scope.request("POST", "/", scope.owner, approve, params...)
	asAgent.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.SetTrainingInputAuthorization, asAgent).Want(403)
	other := newOntologyMaterialTestScope(t)
	testutil.Call(t, testHandler.GetTrainingInputAuthorization, other.request("GET", "/", other.owner, nil, params...)).Want(404)
	bad := approve["scope_digest"]
	approve["scope_digest"] = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testutil.Call(t, testHandler.SetTrainingInputAuthorization, scope.request("POST", "/", scope.owner, approve, params...)).Want(409)
	approve["scope_digest"] = bad
	approved := testutil.Call(t, testHandler.SetTrainingInputAuthorization, scope.request("POST", "/", scope.owner, approve, params...)).Want(200).Map()
	if approved["state"] != "authorized" || approved["g2_state"] != "ready" {
		t.Fatalf("authorization altered review state: %v", approved)
	}
	a := approved["approval"].(map[string]any)
	revoke := map[string]any{"scope_digest": bad, "client_token": uuid.NewString(), "action": "revoke", "reason": "Withdraw this permission before scheduling", "confirmed": true}
	revoked := testutil.Call(t, testHandler.SetTrainingInputAuthorization, scope.request("POST", "/", scope.owner, revoke, params...)).Want(200).Map()
	if revoked["state"] != "revoked" || revoked["approval"].(map[string]any)["id"] != a["id"] {
		t.Fatalf("revocation did not preserve the decision: %v", revoked)
	}
	replay := testutil.Call(t, testHandler.SetTrainingInputAuthorization, scope.request("POST", "/", scope.owner, approve, params...)).Want(200).Map()
	if replay["state"] != "revoked" {
		t.Fatalf("replayed approval revived permission: %v", replay)
	}

	replacement := managedTrainingDataset(t, scope, reviewedDatasetManifest(), false)
	next := trainingDatasetInput(replacement)
	next.ExpectedRevision = 1
	testutil.Call(t, testHandler.SaveTrainingDataset, scope.request("POST", "/", scope.owner, next, params...)).Want(201)
	after := get()
	if after["state"] != "awaiting_authorization" || after["scope_digest"] == bad {
		t.Fatalf("new input version inherited the old authorization: %v", after)
	}
	approve["scope_digest"], approve["client_token"] = after["scope_digest"], uuid.NewString()
	dbfx.Exec(t, "UPDATE member SET role='admin' WHERE workspace_id=$1 AND user_id=$2", scope.ws, scope.member)
	testutil.Call(t, testHandler.SetTrainingInputAuthorization, scope.request("POST", "/", scope.member, approve, params...)).Want(200)
	dbfx.Exec(t, "UPDATE member SET role='member' WHERE workspace_id=$1 AND user_id=$2", scope.ws, scope.member)
	dbfx.Exec(t, "UPDATE member SET role='admin' WHERE workspace_id=$1 AND user_id=$2", scope.ws, scope.member)
	if invalidated := get(); invalidated["state"] != "invalidated" || invalidated["can_authorize"] != true {
		t.Fatalf("regaining privileges revived the old authorization: %v", invalidated)
	}
}
