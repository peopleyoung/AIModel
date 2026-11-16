package daemon

import (
	"encoding/json"
	"errors"
)

// Page only the native tool projection. The public issue response and stored
// attachment inventory retain their existing contract and authorization.
func nativeIssuePage(raw []byte, offset, limit int) ([]byte, error) {
	var issue map[string]json.RawMessage
	if json.Unmarshal(raw, &issue) != nil || issue == nil {
		return nil, errors.New("invalid issue response")
	}
	var attachments []json.RawMessage
	if value, exists := issue["attachments"]; exists && string(value) != "null" {
		if json.Unmarshal(value, &attachments) != nil {
			return nil, errors.New("invalid issue attachments")
		}
	}
	total := len(attachments)
	start := min(offset, total)
	end := min(start+limit, total)
	page := attachments[start:end]
	if page == nil {
		page = []json.RawMessage{}
	}
	issue["attachments"], _ = json.Marshal(page)
	issue["attachment_count"], _ = json.Marshal(total)
	issue["attachment_offset"], _ = json.Marshal(offset)
	issue["next_attachment_offset"] = json.RawMessage("null")
	if end < total {
		issue["next_attachment_offset"], _ = json.Marshal(end)
	}
	return json.Marshal(issue)
}
