package prism

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
)

// UpdateVMCategoryMapping preserves the complete VM spec and the current spec
// version. The typed v3 VM model cannot round-trip all fields returned by Prism.
func (c *Client) UpdateVMCategoryMapping(ctx context.Context, id string, previous, desired map[string][]string) (string, error) {
	path := "/vms/" + url.PathEscape(id)
	req, err := c.client.NewRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	var current map[string]json.RawMessage
	if err := c.client.Do(ctx, req, &current); err != nil {
		return "", err
	}
	body, err := vmCategoryUpdateBody(current, id, previous, desired)
	if err != nil {
		return "", err
	}
	req, err = c.client.NewRequest(ctx, http.MethodPut, path, body)
	if err != nil {
		return "", err
	}
	var result VMIntentResponse
	if err := c.client.Do(ctx, req, &result); err != nil {
		return "", err
	}
	if result.Status != nil && result.Status.ExecutionContext != nil {
		if task, ok := result.Status.ExecutionContext.TaskUUID.(string); ok && task != "" {
			return task, nil
		}
	}
	return "", fmt.Errorf("v3 VM update did not return a task ID")
}

func vmCategoryUpdateBody(current map[string]json.RawMessage, id string, previous, desired map[string][]string) (map[string]json.RawMessage, error) {
	var snapshot struct {
		UUID              string              `json:"uuid"`
		SpecVersion       *int                `json:"spec_version"`
		CategoriesMapping map[string][]string `json:"categories_mapping"`
	}
	if err := json.Unmarshal(current["metadata"], &snapshot); err != nil {
		return nil, fmt.Errorf("decode v3 VM category metadata: %w", err)
	}
	if snapshot.UUID != id || snapshot.SpecVersion == nil || len(current["spec"]) == 0 || string(current["spec"]) == "null" || len(current["api_version"]) == 0 {
		return nil, fmt.Errorf("v3 VM response is missing the matching VM ID, spec, spec version, or API version")
	}
	if !maps.EqualFunc(snapshot.CategoriesMapping, previous, func(a, b []string) bool {
		return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
	}) {
		return nil, fmt.Errorf("v3 VM category mapping does not match the previous v4 categories; refresh and review the VM before retrying")
	}

	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(current["metadata"], &metadata); err != nil {
		return nil, err
	}
	mapping, err := json.Marshal(desired)
	if err != nil {
		return nil, err
	}
	metadata["categories_mapping"] = mapping
	metadata["use_categories_mapping"] = json.RawMessage("true")
	// The flat representation cannot represent multiple values per key.
	delete(metadata, "categories")
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	return map[string]json.RawMessage{
		"api_version": current["api_version"],
		"metadata":    encoded,
		"spec":        current["spec"],
	}, nil
}
