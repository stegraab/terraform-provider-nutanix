package prism

import (
	"encoding/json"
	"testing"
)

func TestVMCategoryUpdateBody(t *testing.T) {
	var snapshot map[string]json.RawMessage
	err := json.Unmarshal([]byte(`{
		"api_version":"3.1",
		"metadata":{"uuid":"vm-id","spec_version":12,"categories":{"Role":"app"},
			"categories_mapping":{"Role":["app"],"Tier":["Silver","Gold"]},"project_reference":{"uuid":"project-id"}},
		"spec":{"name":"vm","resources":{"opaque_future_field":9007199254740993}},
		"status":{"state":"COMPLETE"}
	}`), &snapshot)
	if err != nil {
		t.Fatal(err)
	}

	old := map[string][]string{"Role": {"app"}, "Tier": {"Gold", "Silver"}}
	next := map[string][]string{"Tier": {"Gold", "Silver"}, "Disposition": {"Exclude"}}
	body, err := vmCategoryUpdateBody(snapshot, "vm-id", old, next)
	if err != nil {
		t.Fatal(err)
	}
	if string(body["spec"]) != string(snapshot["spec"]) || len(body) != 3 || len(body["status"]) != 0 {
		t.Fatal("VM spec must be preserved and status excluded")
	}
	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(body["metadata"], &metadata); err != nil {
		t.Fatal(err)
	}
	if string(metadata["spec_version"]) != "12" || string(metadata["project_reference"]) != `{"uuid":"project-id"}` {
		t.Fatal("spec version and project metadata must be preserved")
	}
	if string(metadata["categories_mapping"]) != `{"Disposition":["Exclude"],"Tier":["Gold","Silver"]}` ||
		string(metadata["use_categories_mapping"]) != "true" || len(metadata["categories"]) != 0 {
		t.Fatal("the intended add and remove must be applied to the category mapping only")
	}

	if _, err := vmCategoryUpdateBody(snapshot, "vm-id", map[string][]string{"Role": {"different"}}, next); err == nil {
		t.Fatal("stale category state must be rejected")
	}
	if _, err := vmCategoryUpdateBody(snapshot, "other-vm", old, next); err == nil {
		t.Fatal("a mismatched VM ID must be rejected")
	}
}
