package vmmv2

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/require"
	"github.com/terraform-providers/terraform-provider-nutanix/nutanix/client"
	v3 "github.com/terraform-providers/terraform-provider-nutanix/nutanix/sdks/v3/prism"
	"github.com/terraform-providers/terraform-provider-nutanix/utils"
)

func TestUnitVMV3CreateSpec(t *testing.T) {
	block := func(fields map[string]interface{}) []interface{} { return []interface{}{fields} }
	ref := func(id string) []interface{} { return block(map[string]interface{}{"ext_id": id}) }
	d := schema.TestResourceDataRaw(t, ResourceNutanixVirtualMachineV2().Schema, map[string]interface{}{
		"name": "test-vm", "vm_create_api": "v3", "machine_type": "Q35", "power_state": "OFF",
		"num_sockets": 1, "num_cores_per_socket": 2, "memory_size_bytes": 8192 * bytesPerMiB,
		"project": ref("dcb83d8c-c42d-4c04-aa34-b2e64b8207f6"),
		"cluster": ref("f21bf2af-5f86-4361-9123-86147240743a"),
		"boot_config": block(map[string]interface{}{"uefi_boot": block(map[string]interface{}{
			"is_secure_boot_enabled": true, "boot_order": []interface{}{"CDROM", "DISK"},
		})}),
		"guest_customization": block(map[string]interface{}{"config": block(map[string]interface{}{
			"sysprep": block(map[string]interface{}{
				"install_type": "PREPARED",
				"sysprep_script": block(map[string]interface{}{
					"unattend_xml": block(map[string]interface{}{"value": "PHVuYXR0ZW5kLz4="}),
				}),
			}),
		})}),
		"disks": block(map[string]interface{}{
			"disk_address": block(map[string]interface{}{"bus_type": "SCSI", "index": 0}),
			"backing_info": block(map[string]interface{}{"vm_disk": block(map[string]interface{}{
				"disk_size_bytes": 102400 * bytesPerMiB,
				"data_source": block(map[string]interface{}{"reference": block(map[string]interface{}{
					"image_reference": block(map[string]interface{}{"image_ext_id": "11111111-2222-4333-8444-555555555555"}),
				})}),
			})}),
		}),
		"nics": block(map[string]interface{}{"nic_network_info": block(map[string]interface{}{
			"virtual_ethernet_nic_network_info": block(map[string]interface{}{
				"nic_type": "NORMAL_NIC", "subnet": ref("aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"),
				"ipv4_config": block(map[string]interface{}{"should_assign_ip": true,
					"ip_address": block(map[string]interface{}{"value": "192.0.2.10"})}),
			}),
		})}),
	})
	fields := resourceDataToMap(d, ResourceNutanixVirtualMachineV2().Schema)
	vm := prepareVMConfigFromMap(fields)
	spec, diskBytes, err := vmV3CreateSpec(vm, fields, "OFF")
	require.NoError(t, err)
	require.EqualValues(t, 102400*bytesPerMiB, diskBytes)
	require.Equal(t, "dcb83d8c-c42d-4c04-aa34-b2e64b8207f6", *spec.Metadata.ProjectReference.UUID)
	require.Equal(t, "f21bf2af-5f86-4361-9123-86147240743a", *spec.Spec.ClusterReference.UUID)
	r := spec.Spec.Resources
	require.Equal(t, "SECURE_BOOT", *r.BootConfig.BootType)
	require.Equal(t, "DISK", *r.BootConfig.BootDeviceOrderList[1])
	require.Equal(t, "OFF", *r.PowerState)
	require.Equal(t, "PHVuYXR0ZW5kLz4=", *r.GuestCustomization.Sysprep.UnattendXML)
	require.Equal(t, "11111111-2222-4333-8444-555555555555", *r.DiskList[0].DataSourceReference.UUID)
	require.Nil(t, r.DiskList[0].DiskSizeBytes, "clone at source size before the in-place resize")
	require.Equal(t, "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee", *r.NicList[0].SubnetReference.UUID)
	require.Equal(t, "192.0.2.10", *r.NicList[0].IPEndpointList[0].IP)
	require.NoError(t, verifyVMV3Handoff(vm, spec, nil, diskBytes))
	require.ErrorContains(t, verifyVMV3Handoff(vm, spec, nil, diskBytes+bytesPerMiB), "disk size")

	fields["vtpm_config"] = true
	_, _, err = vmV3CreateSpec(vm, fields, "OFF")
	require.ErrorContains(t, err, "vtpm_config")
	delete(fields, "vtpm_config")
	vm.BootConfig = nil
	_, _, err = vmV3CreateSpec(vm, fields, "OFF")
	require.ErrorContains(t, err, "Secure Boot")
}

func TestUnitVMV3BootDiskResize(t *testing.T) {
	for _, tt := range []struct {
		name        string
		target      int64
		expectWrite bool
		expectError bool
	}{
		{"grow existing disk", 100 * bytesPerMiB, true, false},
		{"leave exact size alone", 50 * bytesPerMiB, false, false},
		{"reject shrink", 40 * bytesPerMiB, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const vmPath = "/api/nutanix/v3/vms/test-vm"
			size := int64(50 * bytesPerMiB)
			writes := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == vmPath:
					fmt.Fprintf(w, `{"metadata":{"kind":"vm","spec_version":2},"spec":{"name":"vm","resources":{"power_state":"OFF","guest_customization":{"sysprep":{"unattend_xml":"test"}}}},"status":{"resources":{"disk_list":[{"uuid":"disk","disk_size_bytes":%d,"storage_config":{"storage_container_reference":{"uuid":"container","name":"read-only"}},"device_properties":{"disk_address":{"adapter_type":"SCSI","device_index":0}}}]}}}`, size)
				case r.Method == http.MethodPut && r.URL.Path == vmPath:
					writes++
					var req v3.VMIntentInput
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						http.Error(w, "bad request", http.StatusBadRequest)
						return
					}
					resources := req.Spec.Resources
					if resources.GuestCustomization != nil || len(resources.DiskList) != 1 ||
						utils.StringValue(resources.DiskList[0].UUID) != "disk" ||
						resources.DiskList[0].StorageConfig.StorageContainerReference.Name != "" ||
						utils.Int64Value(req.Metadata.SpecVersion) != 2 {
						t.Error("resize changed disk identity or resubmitted Sysprep")
						http.Error(w, "unexpected update", http.StatusBadRequest)
						return
					}
					size = utils.Int64Value(resources.DiskList[0].DiskSizeBytes)
					fmt.Fprint(w, `{"status":{"execution_context":{"task_uuid":"resize-task"}}}`)
				case r.Method == http.MethodGet && r.URL.Path == "/api/nutanix/v3/tasks/resize-task":
					fmt.Fprint(w, `{"status":"SUCCEEDED"}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			u, err := url.Parse(server.URL)
			require.NoError(t, err)
			conn, err := v3.NewV3Client(client.Credentials{URL: u.Host, Endpoint: u.Hostname(), Port: u.Port(), Username: "test", Password: "test", Insecure: true})
			require.NoError(t, err)
			api, err := conn.VMProvisioning()
			require.NoError(t, err)
			defer api.Close()
			err = sizeVMV3BootDisk(context.Background(), api, "test-vm", tt.target, 5*time.Second)
			if tt.expectError {
				require.ErrorContains(t, err, "cannot safely resize")
			} else {
				require.NoError(t, err)
				require.Equal(t, tt.target, size)
			}
			require.Equal(t, tt.expectWrite, writes == 1)
		})
	}
}
