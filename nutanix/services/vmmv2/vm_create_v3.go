package vmmv2

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sort"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	prismconfig "github.com/nutanix/ntnx-api-golang-clients/prism-go-client/v4/models/prism/v4/config"
	"github.com/nutanix/ntnx-api-golang-clients/prism-go-client/v4/models/prism/v4/request/categories"
	"github.com/nutanix/ntnx-api-golang-clients/vmm-go-client/v4/models/vmm/v4/ahv/config"
	vmmrequest "github.com/nutanix/ntnx-api-golang-clients/vmm-go-client/v4/models/vmm/v4/request/vm"
	conns "github.com/terraform-providers/terraform-provider-nutanix/nutanix"
	v3 "github.com/terraform-providers/terraform-provider-nutanix/nutanix/sdks/v3/prism"
	"github.com/terraform-providers/terraform-provider-nutanix/utils"
)

const bytesPerMiB = 1024 * 1024

// Keep this translation deliberately narrow. Extend the allowlist only when
// the corresponding v3 create semantics have been verified.
func vmV3CreateSpec(vm *config.Vm, fields map[string]interface{}, powerState string) (*v3.VMIntentInput, int64, error) {
	var unsupported []string
	for field := range fields {
		switch field {
		case "vm_create_api", "power_state", "wait_for_ip_timeout", "wait_for_ip_routable",
			"name", "description", "project", "cluster", "categories", "machine_type",
			"num_sockets", "num_cores_per_socket", "memory_size_bytes", "boot_config",
			"guest_customization", "disks", "nics":
		default:
			unsupported = append(unsupported, field)
		}
	}
	if len(unsupported) > 0 {
		sort.Strings(unsupported)
		return nil, 0, fmt.Errorf("vm_create_api=v3 does not support these VM settings: %v", unsupported)
	}
	if (powerState != "ON" && powerState != "OFF") || utils.StringValue(vm.Name) == "" ||
		vm.Project == nil || utils.StringValue(vm.Project.ExtId) == "" ||
		vm.Cluster == nil || utils.StringValue(vm.Cluster.ExtId) == "" ||
		vm.MachineType == nil || vm.MachineType.GetName() != "Q35" ||
		vm.NumSockets == nil || *vm.NumSockets < 1 || vm.NumCoresPerSocket == nil || *vm.NumCoresPerSocket < 1 ||
		vm.MemorySizeBytes == nil || *vm.MemorySizeBytes <= 0 || *vm.MemorySizeBytes%bytesPerMiB != 0 {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires a named Q35 VM with a project, cluster, CPU and whole-MiB memory sizing, and ON or OFF power state")
	}
	var boot config.UefiBoot
	var ok bool
	if vm.BootConfig != nil {
		boot, ok = vm.BootConfig.GetValue().(config.UefiBoot)
	}
	if !ok || boot.IsSecureBootEnabled == nil || !*boot.IsSecureBootEnabled || boot.BootDevice != nil || boot.NvramDevice != nil {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires standard UEFI Secure Boot")
	}
	if vm.GuestCustomization == nil || vm.GuestCustomization.Config == nil {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires PREPARED Sysprep with unattend XML")
	}
	sysprep, ok := vm.GuestCustomization.Config.GetValue().(config.Sysprep)
	if !ok || sysprep.InstallType == nil || sysprep.InstallType.GetName() != "PREPARED" || sysprep.SysprepScript == nil {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires PREPARED Sysprep with unattend XML")
	}
	xml, ok := sysprep.SysprepScript.GetValue().(config.Unattendxml)
	if !ok || utils.StringValue(xml.Value) == "" {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires PREPARED Sysprep with unattend XML")
	}

	if len(vm.Disks) != 1 || len(vm.Nics) != 1 {
		return nil, 0, fmt.Errorf("vm_create_api=v3 currently supports one image-backed boot disk and one NIC")
	}
	disk := vm.Disks[0]
	if disk.ExtId != nil || disk.BackingInfo == nil || disk.DiskAddress == nil || disk.DiskAddress.BusType == nil ||
		disk.DiskAddress.BusType.GetName() != "SCSI" || disk.DiskAddress.Index == nil || *disk.DiskAddress.Index != 0 {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires the boot disk at SCSI index 0")
	}
	diskBacking, ok := disk.BackingInfo.GetValue().(config.VmDisk)
	if !ok || diskBacking.DataSource == nil || diskBacking.DataSource.Reference == nil ||
		diskBacking.StorageContainer != nil || diskBacking.StorageConfig != nil ||
		diskBacking.DiskExtId != nil || diskBacking.DiskSizeBytes == nil ||
		*diskBacking.DiskSizeBytes <= 0 || *diskBacking.DiskSizeBytes%bytesPerMiB != 0 {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires an image-backed boot disk with default storage and whole-MiB sizing")
	}
	image, ok := diskBacking.DataSource.Reference.GetValue().(config.ImageReference)
	if !ok || utils.StringValue(image.ImageExtId) == "" {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires a boot image reference")
	}

	nic := vm.Nics[0]
	if nic.NicNetworkInfo == nil {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires virtual_ethernet_nic_network_info")
	}
	network, ok := nic.NicNetworkInfo.GetValue().(config.VirtualEthernetNicNetworkInfo)
	if !ok || nic.ExtId != nil || nic.NetworkInfo != nil || nic.NicBackingInfo != nil || nic.BackingInfo != nil ||
		network.NicType == nil || network.NicType.GetName() != "NORMAL_NIC" ||
		network.Subnet == nil || utils.StringValue(network.Subnet.ExtId) == "" ||
		network.NetworkFunctionChain != nil || network.NetworkFunctionNicType != nil ||
		network.Ipv4Info != nil || network.Ipv6Info != nil || network.VlanMode != nil ||
		len(network.TrunkedVlans) != 0 || (network.ShouldAllowUnknownMacs != nil && *network.ShouldAllowUnknownMacs) ||
		network.Ipv4Config == nil || network.Ipv4Config.IpAddress == nil || len(network.Ipv4Config.SecondaryIpAddressList) != 0 ||
		(network.Ipv4Config.ShouldAssignIp != nil && !*network.Ipv4Config.ShouldAssignIp) ||
		net.ParseIP(utils.StringValue(network.Ipv4Config.IpAddress.Value)).To4() == nil {
		return nil, 0, fmt.Errorf("vm_create_api=v3 requires a normal subnet NIC with a single explicitly assigned IPv4 address")
	}

	r := &v3.VMResources{
		PowerState:        utils.StringPtr("OFF"),
		MachineType:       utils.StringPtr("Q35"),
		MemorySizeMib:     utils.Int64Ptr(*vm.MemorySizeBytes / bytesPerMiB),
		NumSockets:        utils.Int64Ptr(int64(*vm.NumSockets)),
		NumVcpusPerSocket: utils.Int64Ptr(int64(*vm.NumCoresPerSocket)),
		BootConfig:        &v3.VMBootConfig{BootType: utils.StringPtr("SECURE_BOOT")},
		GuestCustomization: &v3.GuestCustomization{Sysprep: &v3.GuestCustomizationSysprep{
			InstallType: utils.StringPtr("PREPARED"), UnattendXML: xml.Value,
		}},
		DiskList: []*v3.VMDisk{{
			DataSourceReference: vmV3Reference("image", image.ImageExtId),
			DeviceProperties: &v3.VMDiskDeviceProperties{
				DeviceType:  utils.StringPtr("DISK"),
				DiskAddress: &v3.DiskAddress{AdapterType: utils.StringPtr("SCSI"), DeviceIndex: utils.Int64Ptr(0)},
			},
		}},
		NicList: []*v3.VMNic{{
			NicType:         utils.StringPtr("NORMAL_NIC"),
			SubnetReference: vmV3Reference("subnet", network.Subnet.ExtId),
			IPEndpointList:  []*v3.IPAddress{{IP: network.Ipv4Config.IpAddress.Value, Type: utils.StringPtr("ASSIGNED")}},
		}},
	}
	for _, device := range boot.BootOrder {
		r.BootConfig.BootDeviceOrderList = append(r.BootConfig.BootDeviceOrderList, utils.StringPtr(device.GetName()))
	}
	return &v3.VMIntentInput{
		Metadata: &v3.Metadata{Kind: utils.StringPtr("vm"), ProjectReference: vmV3Reference("project", vm.Project.ExtId)},
		Spec: &v3.VM{Name: vm.Name, Description: vm.Description, Resources: r,
			ClusterReference: vmV3Reference("cluster", vm.Cluster.ExtId)},
	}, *diskBacking.DiskSizeBytes, nil
}

func vmV3Reference(kind string, id *string) *v3.Reference {
	return &v3.Reference{Kind: utils.StringPtr(kind), UUID: id}
}

func createVMUsingV3(ctx context.Context, d *schema.ResourceData, conn *conns.Client, fields map[string]interface{}, vm *config.Vm) error {
	// GetOk omits false/zero values. Include explicitly configured top-level
	// fields so unsupported settings cannot silently be discarded.
	raw := d.GetRawConfig()
	if !raw.IsNull() && raw.IsKnown() {
		for name, value := range raw.AsValueMap() {
			if !value.IsNull() && !(value.IsKnown() && value.CanIterateElements() && !value.ElementIterator().Next()) {
				fields[name] = d.Get(name)
			}
		}
	}
	spec, diskBytes, err := vmV3CreateSpec(vm, fields, d.Get("power_state").(string))
	if err != nil {
		return err
	}
	if conn.API == nil {
		return fmt.Errorf("vm_create_api=v3 requires a Prism Central v3 client")
	}
	if err := setVMV3Categories(ctx, conn, spec.Metadata, vm.Categories); err != nil {
		return err
	}
	api, err := conn.API.VMProvisioning()
	if err != nil {
		return err
	}
	defer api.Close()
	response, err := api.VMRequest(ctx, http.MethodPost, "", spec)
	if err != nil {
		return fmt.Errorf("Prism v3 VM create request failed; check Prism before retrying: %w", err)
	}
	task, err := vmV3TaskID(response)
	if err != nil {
		return err
	}
	if err := waitVMV3Task(ctx, api, task, d.Timeout(schema.TimeoutCreate)); err != nil {
		return err
	}
	if response.Metadata == nil || utils.StringValue(response.Metadata.UUID) == "" {
		return fmt.Errorf("Prism v3 VM create task %s succeeded but did not return a VM UUID; check Prism before retrying", task)
	}
	// Preserve identity if post-create disk sizing or the v4 handoff fails.
	d.SetId(*response.Metadata.UUID)
	if err := sizeVMV3BootDisk(ctx, api, d.Id(), diskBytes, d.Timeout(schema.TimeoutCreate)); err != nil {
		return err
	}
	read, err := conn.VmmAPI.VMAPIInstance.GetVmById(ctx, &vmmrequest.GetVmByIdRequest{ExtId: response.Metadata.UUID})
	if err != nil {
		return fmt.Errorf("cannot verify v3-created VM %s through v4; check Prism before retrying", d.Id())
	}
	actual, ok := read.Data.GetValue().(config.Vm)
	if !ok {
		return fmt.Errorf("unexpected v4 response for v3-created VM %s", d.Id())
	}
	return verifyVMV3Handoff(&actual, spec, vm.Categories, diskBytes)
}

func verifyVMV3Handoff(vm *config.Vm, spec *v3.VMIntentInput, refs []config.CategoryReference, diskBytes int64) error {
	if utils.StringValue(vm.Name) != utils.StringValue(spec.Spec.Name) || vm.Project == nil || vm.Cluster == nil ||
		utils.StringValue(vm.Project.ExtId) != utils.StringValue(spec.Metadata.ProjectReference.UUID) ||
		utils.StringValue(vm.Cluster.ExtId) != utils.StringValue(spec.Spec.ClusterReference.UUID) ||
		len(vm.Nics) != 1 || vm.Nics[0].NicNetworkInfo == nil || len(vm.Disks) != 1 ||
		vm.Disks[0].BackingInfo == nil || vm.BootConfig == nil {
		return fmt.Errorf("v4 did not report the expected identity, placement, or devices for v3-created VM %s", utils.StringValue(vm.ExtId))
	}
	boot, bootOK := vm.BootConfig.GetValue().(config.UefiBoot)
	disk, diskOK := vm.Disks[0].BackingInfo.GetValue().(config.VmDisk)
	nic, nicOK := vm.Nics[0].NicNetworkInfo.GetValue().(config.VirtualEthernetNicNetworkInfo)
	if !bootOK || boot.IsSecureBootEnabled == nil || !*boot.IsSecureBootEnabled ||
		!diskOK || utils.Int64Value(disk.DiskSizeBytes) != diskBytes ||
		!nicOK || nic.Subnet == nil || utils.StringValue(nic.Subnet.ExtId) != utils.StringValue(spec.Spec.Resources.NicList[0].SubnetReference.UUID) {
		return fmt.Errorf("v4 did not report the expected Secure Boot, disk size, or subnet for v3-created VM %s", utils.StringValue(vm.ExtId))
	}
	actualRefs := make(map[string]bool, len(vm.Categories))
	for _, ref := range vm.Categories {
		actualRefs[utils.StringValue(ref.ExtId)] = true
	}
	for _, ref := range refs {
		if !actualRefs[utils.StringValue(ref.ExtId)] {
			return fmt.Errorf("v4 did not report category %s for v3-created VM %s", utils.StringValue(ref.ExtId), utils.StringValue(vm.ExtId))
		}
	}
	return nil
}

func setVMV3Categories(ctx context.Context, conn *conns.Client, metadata *v3.Metadata, refs []config.CategoryReference) error {
	if len(refs) == 0 {
		return nil
	}
	metadata.Categories = make(map[string]string, len(refs))
	for _, ref := range refs {
		if utils.StringValue(ref.ExtId) == "" {
			return fmt.Errorf("vm_create_api=v3 requires a UUID for each category")
		}
		response, err := conn.PrismAPI.CategoriesAPIInstance.GetCategoryById(ctx, &categories.GetCategoryByIdRequest{ExtId: ref.ExtId})
		if err != nil {
			return fmt.Errorf("cannot read category %s for v3 VM create: %w", *ref.ExtId, err)
		}
		category, ok := response.Data.GetValue().(prismconfig.Category)
		key, value := utils.StringValue(category.Key), utils.StringValue(category.Value)
		if !ok || key == "" || value == "" {
			return fmt.Errorf("category %s has no usable key/value for v3 VM create", *ref.ExtId)
		}
		if _, exists := metadata.Categories[key]; exists {
			return fmt.Errorf("vm_create_api=v3 supports only one category reference per key: %q", key)
		}
		metadata.Categories[key] = value
	}
	return nil
}

func vmV3TaskID(response *v3.VMIntentResponse) (string, error) {
	if response != nil && response.Status != nil && response.Status.ExecutionContext != nil {
		if task, ok := response.Status.ExecutionContext.TaskUUID.(string); ok && task != "" {
			return task, nil
		}
	}
	return "", fmt.Errorf("Prism v3 did not return a VM task ID; check Prism before retrying")
}

func waitVMV3Task(ctx context.Context, api *v3.VMProvisioningService, task string, timeout time.Duration) error {
	conf := &resource.StateChangeConf{
		Pending:    []string{"QUEUED", "RUNNING", "PENDING"},
		Target:     []string{"SUCCEEDED"},
		Timeout:    timeout,
		MinTimeout: time.Second,
		Refresh: func() (interface{}, string, error) {
			resp, err := api.VMTask(ctx, task)
			if err != nil {
				return nil, "", fmt.Errorf("cannot read Prism task status")
			}
			return resp, utils.StringValue(resp.Status), nil
		},
	}
	if _, err := conf.WaitForStateContext(ctx); err != nil {
		return fmt.Errorf("Prism v3 VM task %s did not succeed: %w; check Prism before retrying", task, err)
	}
	return nil
}

// The v3 create clones at the image size. Grow that same disk before handing
// the VM to v4; never shrink or replace it.
func sizeVMV3BootDisk(ctx context.Context, api *v3.VMProvisioningService, id string, size int64, timeout time.Duration) error {
	read := func() (*v3.VMIntentResponse, *v3.VMDisk, error) {
		vm, err := api.VMRequest(ctx, http.MethodGet, id, nil)
		if err != nil || vm.Spec == nil || vm.Spec.Resources == nil || vm.Status == nil || vm.Status.Resources == nil {
			return nil, nil, fmt.Errorf("cannot read the boot disk of VM %s after v3 creation", id)
		}
		for _, disk := range vm.Status.Resources.DiskList {
			if disk != nil && disk.DeviceProperties != nil && disk.DeviceProperties.DiskAddress != nil {
				address := disk.DeviceProperties.DiskAddress
				if utils.StringValue(address.AdapterType) == "SCSI" && address.DeviceIndex != nil && *address.DeviceIndex == 0 &&
					disk.DiskSizeBytes != nil && *disk.DiskSizeBytes > 0 && utils.StringValue(disk.UUID) != "" {
					return vm, disk, nil
				}
			}
		}
		return nil, nil, fmt.Errorf("cannot identify the SCSI boot disk of VM %s after v3 creation", id)
	}
	vm, disk, err := read()
	if err != nil {
		return err
	}
	if *disk.DiskSizeBytes == size {
		return nil
	}
	if *disk.DiskSizeBytes > size || vm.Metadata == nil || vm.Metadata.SpecVersion == nil {
		return fmt.Errorf("cannot safely resize the boot disk of VM %s to %d bytes", id, size)
	}
	r := *vm.Spec.Resources
	r.GuestCustomization = nil // Sysprep is creation-only; do not resubmit it.
	r.DiskList = append([]*v3.VMDisk(nil), vm.Status.Resources.DiskList...)
	for i, entry := range r.DiskList {
		if entry == disk {
			resized := *disk
			resized.DiskSizeBytes, resized.DiskSizeMib = utils.Int64Ptr(size), utils.Int64Ptr(size/bytesPerMiB)
			if resized.StorageConfig != nil && resized.StorageConfig.StorageContainerReference != nil {
				storage, container := *resized.StorageConfig, *resized.StorageConfig.StorageContainerReference
				container.Name = "" // v3 expects the container UUID, not its read-only name.
				storage.StorageContainerReference = &container
				resized.StorageConfig = &storage
			}
			r.DiskList[i] = &resized
		}
	}
	spec := *vm.Spec
	spec.Resources = &r
	response, err := api.VMRequest(ctx, http.MethodPut, id, &v3.VMIntentInput{Metadata: vm.Metadata, Spec: &spec})
	if err != nil {
		return fmt.Errorf("Prism v3 rejected boot disk resize for VM %s", id)
	}
	task, err := vmV3TaskID(response)
	if err != nil {
		return err
	}
	if err := waitVMV3Task(ctx, api, task, timeout); err != nil {
		return err
	}
	_, resized, err := read()
	if err != nil {
		return err
	}
	if *resized.DiskSizeBytes != size || utils.StringValue(resized.UUID) != utils.StringValue(disk.UUID) {
		return fmt.Errorf("Prism v3 did not return the expected boot disk identity and size for VM %s", id)
	}
	return nil
}
