package agent

// BuiltinRuntime retains historical runtime metadata used by API responses and
// workspace context paths. It does not select an execution backend.
type BuiltinRuntime struct {
	ID             string
	ProtocolFamily string
	SkillsDir      string
	LaunchHeader   string
}

var BuiltinRuntimes = []BuiltinRuntime{{
	ID: "omp", ProtocolFamily: "pi", SkillsDir: ".omp/skills", LaunchHeader: "omp (json mode)",
}}

func BuiltinRuntimeByID(id string) (BuiltinRuntime, bool) {
	for _, r := range BuiltinRuntimes {
		if r.ID == id {
			return r, true
		}
	}
	return BuiltinRuntime{}, false
}

// ProfileRuntimeType preserves the API identity of previously stored profiles.
func ProfileRuntimeType(runtimeType, protocolFamily string) string {
	if runtimeType != "" {
		return runtimeType
	}
	return protocolFamily
}
