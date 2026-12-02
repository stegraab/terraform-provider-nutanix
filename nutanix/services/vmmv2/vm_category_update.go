package vmmv2

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	prismconfig "github.com/nutanix/ntnx-api-golang-clients/prism-go-client/v4/models/prism/v4/config"
	prismrequest "github.com/nutanix/ntnx-api-golang-clients/prism-go-client/v4/models/prism/v4/request/categories"
	vmmconfig "github.com/nutanix/ntnx-api-golang-clients/vmm-go-client/v4/models/vmm/v4/ahv/config"
	vmmrequest "github.com/nutanix/ntnx-api-golang-clients/vmm-go-client/v4/models/vmm/v4/request/vm"
	conns "github.com/terraform-providers/terraform-provider-nutanix/nutanix"
	"github.com/terraform-providers/terraform-provider-nutanix/nutanix/common"
	"github.com/terraform-providers/terraform-provider-nutanix/utils"
)

func updateVMCategoriesV3(ctx context.Context, d *schema.ResourceData, client *conns.Client) error {
	old, desired := d.GetChange("categories")
	oldIDs := vmCategoryIDs(expandCategoryReference(common.InterfaceToSlice(old)))
	desiredIDs := vmCategoryIDs(expandCategoryReference(common.InterfaceToSlice(desired)))
	vmIDs := func() (map[string]bool, error) {
		resp, err := client.VmmAPI.VMAPIInstance.GetVmById(ctx, &vmmrequest.GetVmByIdRequest{ExtId: utils.StringPtr(d.Id())})
		if err != nil {
			return nil, err
		}
		vm, ok := resp.Data.GetValue().(vmmconfig.Vm)
		if !ok {
			return nil, fmt.Errorf("unexpected v4 VM response while verifying categories")
		}
		return vmCategoryIDs(vm.Categories), nil
	}
	liveIDs, err := vmIDs()
	if err != nil {
		return err
	}
	if maps.Equal(liveIDs, desiredIDs) {
		return nil
	}
	if !maps.Equal(liveIDs, oldIDs) {
		return fmt.Errorf("VM categories changed since planning; refresh and review the plan before retrying")
	}

	seen := make(map[[2]string]string)
	categoryMapping := func(ids map[string]bool) (map[string][]string, error) {
		result := make(map[string][]string)
		for id := range ids {
			resp, err := client.PrismAPI.CategoriesAPIInstance.GetCategoryById(ctx, &prismrequest.GetCategoryByIdRequest{ExtId: utils.StringPtr(id)})
			if err != nil {
				return nil, fmt.Errorf("resolve category %q for v3 VM update: %w", id, err)
			}
			category, ok := resp.Data.GetValue().(prismconfig.Category)
			if !ok || utils.StringValue(category.Key) == "" || utils.StringValue(category.Value) == "" {
				return nil, fmt.Errorf("category %q has no usable key and value", id)
			}
			pair := [2]string{*category.Key, *category.Value}
			if other, ok := seen[pair]; ok && other != id {
				return nil, fmt.Errorf("v3 cannot distinguish category IDs %q and %q with the same key and value", other, id)
			}
			seen[pair] = id
			result[pair[0]] = append(result[pair[0]], pair[1])
		}
		return result, nil
	}
	oldMapping, err := categoryMapping(oldIDs)
	if err != nil {
		return err
	}
	desiredMapping, err := categoryMapping(desiredIDs)
	if err != nil {
		return err
	}
	// v3 sends key/value pairs, not IDs. Do not let Prism resolve an added
	// category to a different visible category with the same pair.
	for pair, id := range seen {
		if oldIDs[id] || !desiredIDs[id] {
			continue
		}
		filter := fmt.Sprintf("key eq '%s' and value eq '%s'",
			strings.ReplaceAll(pair[0], "'", "''"), strings.ReplaceAll(pair[1], "'", "''"))
		limit := 2
		resp, err := client.PrismAPI.CategoriesAPIInstance.ListCategories(ctx, &prismrequest.ListCategoriesRequest{Filter_: &filter, Limit_: &limit})
		if err != nil {
			return fmt.Errorf("check category %q is unambiguous for v3: %w", id, err)
		}
		matches, ok := resp.Data.GetValue().([]prismconfig.Category)
		if !ok || len(matches) != 1 || utils.StringValue(matches[0].ExtId) != id {
			return fmt.Errorf("category %q is not a unique visible key/value pair for the v3 API", id)
		}
	}

	taskID, err := client.API.UpdateVMCategoryMapping(ctx, d.Id(), oldMapping, desiredMapping)
	if err != nil {
		return fmt.Errorf("submit v3 VM category update: %w", err)
	}
	wait := resource.StateChangeConf{
		Pending: []string{"PENDING", "RUNNING", "QUEUED"},
		Target:  []string{"SUCCEEDED"},
		Timeout: d.Timeout(schema.TimeoutUpdate),
		Refresh: func() (interface{}, string, error) {
			task, err := client.API.V3.GetTask(taskID)
			if err != nil {
				return nil, "", err
			}
			status := utils.StringValue(task.Status)
			if status == "FAILED" {
				return task, status, fmt.Errorf("%s", utils.StringValue(task.ErrorDetail))
			}
			return task, status, nil
		},
	}
	if _, err := wait.WaitForStateContext(ctx); err != nil {
		return fmt.Errorf("wait for v3 VM category update %s: %w", taskID, err)
	}
	verifiedIDs, err := vmIDs()
	if err != nil {
		return err
	}
	if !maps.Equal(verifiedIDs, desiredIDs) {
		return fmt.Errorf("v3 VM category update succeeded but v4 read-back did not return the planned category IDs")
	}
	return nil
}

func vmCategoryIDs(categories []vmmconfig.CategoryReference) map[string]bool {
	ids := make(map[string]bool, len(categories))
	for _, category := range categories {
		ids[utils.StringValue(category.ExtId)] = true
	}
	return ids
}
