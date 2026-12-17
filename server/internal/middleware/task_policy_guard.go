package middleware

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/agentpolicy"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type taskPolicyCtxKey struct{}

// TaskCapabilityPolicyFromContext returns the active task's pinned capability
// policy snapshot when the request authenticated via a mat_ task token.
func TaskCapabilityPolicyFromContext(ctx context.Context) (agentpolicy.Snapshot, bool) {
	snap, ok := ctx.Value(taskPolicyCtxKey{}).(agentpolicy.Snapshot)
	return snap, ok
}

// TaskPolicyGuard enforces Layer-4 fail-closed API isolation for mat_ task
// tokens bound to a strict_allowlist capability policy. Human JWT/PAT sessions
// and standard-mode agents pass through untouched.
func TaskPolicyGuard(queries *db.Queries) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Actor-Source") != "task_token" || queries == nil {
				next.ServeHTTP(w, r)
				return
			}
			taskIDStr := r.Header.Get("X-Task-ID")
			taskUUID, err := uuid.Parse(taskIDStr)
			if err != nil {
				http.Error(w, `{"error":"invalid task identity"}`, http.StatusForbidden)
				return
			}
			row, err := queries.GetTaskCapabilityPolicySnapshot(r.Context(), pgtype.UUID{Bytes: taskUUID, Valid: true})
			if err != nil {
				http.Error(w, `{"error":"task capability policy unavailable"}`, http.StatusForbidden)
				return
			}
			if len(row.CapabilityPolicySnapshot) == 0 {
				next.ServeHTTP(w, r)
				return
			}
			var snap agentpolicy.Snapshot
			if err := json.Unmarshal(row.CapabilityPolicySnapshot, &snap); err != nil {
				http.Error(w, `{"error":"invalid task capability policy snapshot"}`, http.StatusForbidden)
				return
			}
			if snap.IsStrict() {
				taskIssueID := ""
				if row.IssueID.Valid {
					taskIssueID = uuid.UUID(row.IssueID.Bytes).String()
				}
				if !snap.AllowsRouteForTask(r.Method, r.URL.Path, taskIssueID) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"error":"operation forbidden by agent capability policy"}`))
					return
				}
			}
			ctx := context.WithValue(r.Context(), taskPolicyCtxKey{}, snap)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
