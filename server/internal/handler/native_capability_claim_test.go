package handler

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestNativeClaimRequirements(t *testing.T) {
	for _, test := range []struct {
		name    string
		context string
		want    []string
		wantErr bool
	}{
		{name: "legacy context", context: `{"type":"quick_create"}`},
		{name: "empty declared", context: `{"required_capabilities":[]}`, want: []string{}},
		{name: "sorted and unique", context: `{"required_capabilities":["workspace.write","model.image_input","workspace.write"]}`, want: []string{"model.image_input", "workspace.write"}},
		{name: "wrong type", context: `{"required_capabilities":"model.image_input"}`, wantErr: true},
		{name: "null", context: `{"required_capabilities":null}`, wantErr: true},
		{name: "blank", context: `{"required_capabilities":[""]}`, wantErr: true},
		{name: "padded", context: `{"required_capabilities":[" model.image_input"]}`, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := nativeClaimRequirements(json.RawMessage(test.context))
			if (err != nil) != test.wantErr {
				t.Fatalf("requirements=%v error=%v", got, err)
			}
			if err == nil && !reflect.DeepEqual(got, test.want) {
				t.Fatalf("requirements=%v, want %v", got, test.want)
			}
		})
	}
}
