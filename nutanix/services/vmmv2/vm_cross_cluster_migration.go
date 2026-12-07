package vmmv2

import (
	"context"
	"fmt"
	"reflect"
	"sort"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	prismConfig "github.com/nutanix/ntnx-api-golang-clients/vmm-go-client/v4/models/prism/v4/config"
	"github.com/nutanix/ntnx-api-golang-clients/vmm-go-client/v4/models/vmm/v4/ahv/config"
	vmRequest "github.com/nutanix/ntnx-api-golang-clients/vmm-go-client/v4/models/vmm/v4/request/vm"
	conns "github.com/terraform-providers/terraform-provider-nutanix/nutanix"
	"github.com/terraform-providers/terraform-provider-nutanix/nutanix/common"
	"github.com/terraform-providers/terraform-provider-nutanix/utils"
)

func migrateVirtualMachine(ctx context.Context, d *schema.ResourceData, client *conns.Client) error {
	target := expandClusterReference(d.Get("cluster"))
	if target == nil || utils.StringValue(target.ExtId) == "" {
		return fmt.Errorf("cross-cluster migration requires a destination cluster UUID")
	}

	vmAPI := client.VmmAPI.VMAPIInstance
	get := &vmRequest.GetVmByIdRequest{ExtId: utils.StringPtr(d.Id())}
	response, err := vmAPI.GetVmById(ctx, get)
	if err != nil {
		return fmt.Errorf("read VM %s before migration: %w", d.Id(), err)
	}
	vm := response.Data.GetValue().(config.Vm)
	if vm.Cluster == nil || utils.StringValue(vm.Cluster.ExtId) == "" {
		return fmt.Errorf("Prism did not return the source cluster for VM %s", d.Id())
	}
	for _, field := range []string{"availability_zone", "host", "nics", "storage_config"} {
		if d.HasChange(field) {
			return fmt.Errorf("cannot change %s together with the VM cluster; apply placement and device changes separately", field)
		}
	}

	var mappings []config.StorageContainerMapping
	if d.HasChange("disks") {
		before, after := d.GetChange("disks")
		var err error
		mappings, err = migrationStorageMappings(expandDisk(before.([]interface{}), nil), expandDisk(after.([]interface{}), nil))
		if err != nil {
			return err
		}
	}
	if *vm.Cluster.ExtId == *target.ExtId {
		return nil
	}

	zone, err := client.API.LocalAvailabilityZoneID(ctx)
	if err != nil {
		return fmt.Errorf("resolve the local availability zone for VM %s: %w", d.Id(), err)
	}
	body, err := virtualMachineMigrationParams(vm, target, zone)
	if err != nil {
		return err
	}

	if len(mappings) > 0 {
		if body.Overrides == nil {
			body.Overrides = config.NewVmCrossClusterMigrateOverrides()
		}
		body.Overrides.StorageContainersMapping = mappings
	}

	for _, dryRun := range []bool{true, false} {
		operation := "migration"
		if dryRun {
			operation = "migration precheck"
		}
		// Read a fresh ETag before submitting either task. A VM changed
		// during prechecks must be planned again with its new NIC settings.
		fresh, err := vmAPI.GetVmById(ctx, get)
		if err != nil {
			return fmt.Errorf("read VM %s before %s: %w", d.Id(), operation, err)
		}
		etag := vmAPI.ApiClient.GetEtag(fresh)
		if etag == "" || etag != vmAPI.ApiClient.GetEtag(response) {
			return fmt.Errorf("VM %s changed or has no ETag before %s; refresh and plan again", d.Id(), operation)
		}
		result, err := vmAPI.CrossClusterMigrateVm(ctx, &vmRequest.CrossClusterMigrateVmRequest{
			ExtId: get.ExtId, Body: body, Dryrun_: utils.BoolPtr(dryRun),
		}, map[string]interface{}{"If-Match": &etag})
		if err != nil {
			return fmt.Errorf("submit VM %s %s: %w", d.Id(), operation, err)
		}
		task, ok := result.Data.GetValue().(prismConfig.TaskReference)
		if !ok || utils.StringValue(task.ExtId) == "" {
			return fmt.Errorf("Prism returned no task ID for VM %s %s", d.Id(), operation)
		}
		waiter := &resource.StateChangeConf{
			Pending:    []string{"PENDING", "QUEUED", "RUNNING"},
			Target:     []string{"SUCCEEDED"},
			Refresh:    common.TaskStateRefreshPrismTaskGroupFunc(ctx, client.PrismAPI, *task.ExtId),
			Timeout:    d.Timeout(schema.TimeoutUpdate),
			MinTimeout: delay,
		}
		if _, err := waiter.WaitForStateContext(ctx); err != nil {
			return fmt.Errorf("VM %s %s task %s: %w", d.Id(), operation, *task.ExtId, err)
		}
	}

	moved, err := vmAPI.GetVmById(ctx, get)
	if err != nil {
		return fmt.Errorf("migration completed but VM %s could not be read: %w", d.Id(), err)
	}
	current := moved.Data.GetValue().(config.Vm)
	if current.Cluster == nil || utils.StringValue(current.Cluster.ExtId) != *target.ExtId {
		return fmt.Errorf("migration completed but VM %s is not yet visible in cluster %s; refresh before retrying", d.Id(), *target.ExtId)
	}
	return nil
}

func virtualMachineMigrationParams(vm config.Vm, target *config.ClusterReference, zone string) (*config.VmCrossClusterMigrateParams, error) {
	power := common.FlattenPtrEnum(vm.PowerState)
	if power != "ON" && power != "OFF" {
		return nil, fmt.Errorf("VM %s must have a stable ON or OFF power state before migration (got %q)", utils.StringValue(vm.ExtId), power)
	}
	body := config.NewVmCrossClusterMigrateParams()
	body.TargetCluster = target
	body.TargetAvailabilityZone = &config.AvailabilityZoneReference{ExtId: utils.StringPtr(zone)}
	body.IsLiveMigration = utils.BoolPtr(power == "ON")
	// This field was added to the typed model in a later VMM SDK.
	body.UnknownFields_ = map[string]interface{}{"shouldMigrateStorage": true}
	if len(vm.Nics) > 0 {
		body.Overrides = config.NewVmCrossClusterMigrateOverrides()
		body.Overrides.OverrideNicList = vm.Nics
	}
	return body, nil
}

// migrationStorageMappings accepts only edits to the containers of existing disks.
// Nutanix moves all disks in a source container to the same target container.
func migrationStorageMappings(before, after []config.Disk) ([]config.StorageContainerMapping, error) {
	separate := fmt.Errorf("only disk storage container mappings can change together with the VM cluster; apply other disk changes separately")
	if len(before) != len(after) {
		return nil, separate
	}
	targetBySource := make(map[string]string)
	for i := range before {
		source, target := takeMigrationContainer(&before[i]), takeMigrationContainer(&after[i])
		if !reflect.DeepEqual(before[i], after[i]) {
			return nil, separate
		}
		if source == target || target == "" {
			continue
		}
		if source == "" {
			return nil, fmt.Errorf("cannot map destination container %s without a source container", target)
		}
		if existing := targetBySource[source]; existing != "" && existing != target {
			return nil, fmt.Errorf("source container %s maps to multiple destinations", source)
		}
		targetBySource[source] = target
	}
	sources := make([]string, 0, len(targetBySource))
	for source := range targetBySource {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	mappings := make([]config.StorageContainerMapping, 0, len(sources))
	for _, source := range sources {
		mappings = append(mappings, config.StorageContainerMapping{
			SourceStorageContainer: &config.VmDiskContainerReference{ExtId: utils.StringPtr(source)},
			TargetStorageContainer: &config.VmDiskContainerReference{ExtId: utils.StringPtr(targetBySource[source])},
		})
	}
	return mappings, nil
}

func takeMigrationContainer(disk *config.Disk) string {
	if disk.BackingInfo == nil {
		return ""
	}
	backing, ok := disk.BackingInfo.GetValue().(config.VmDisk)
	if !ok || backing.StorageContainer == nil {
		return ""
	}
	id := utils.StringValue(backing.StorageContainer.ExtId)
	backing.StorageContainer = nil
	_ = disk.BackingInfo.SetValue(backing)
	return id
}
