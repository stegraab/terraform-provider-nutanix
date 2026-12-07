package vmmv2

import (
	"encoding/json"
	"testing"

	"github.com/nutanix/ntnx-api-golang-clients/vmm-go-client/v4/models/vmm/v4/ahv/config"
	"github.com/terraform-providers/terraform-provider-nutanix/utils"
)

func TestVirtualMachineMigrationParams(t *testing.T) {
	for _, test := range []struct {
		name  string
		power config.PowerState
		live  bool
	}{
		{"running VM", config.POWERSTATE_ON, true},
		{"stopped VM", config.POWERSTATE_OFF, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			vm := config.Vm{PowerState: &test.power, Nics: []config.Nic{{ExtId: utils.StringPtr("existing-nic")}}}
			target := &config.ClusterReference{ExtId: utils.StringPtr("destination")}
			params, err := virtualMachineMigrationParams(vm, target, "local-zone")
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(params)
			if err != nil {
				t.Fatal(err)
			}
			var wire struct {
				IsLiveMigration        bool
				ShouldMigrateStorage   bool
				TargetCluster          struct{ ExtID string }
				TargetAvailabilityZone struct{ ExtID string }
				Overrides              struct{ OverrideNicList []struct{ ExtID string } }
			}
			if err := json.Unmarshal(encoded, &wire); err != nil {
				t.Fatal(err)
			}
			if wire.IsLiveMigration != test.live || !wire.ShouldMigrateStorage ||
				wire.TargetCluster.ExtID != "destination" || wire.TargetAvailabilityZone.ExtID != "local-zone" ||
				len(wire.Overrides.OverrideNicList) != 1 || wire.Overrides.OverrideNicList[0].ExtID != "existing-nic" {
				t.Fatalf("unexpected migration request: %s", encoded)
			}
		})
	}
	if _, err := virtualMachineMigrationParams(config.Vm{}, nil, "local-zone"); err == nil {
		t.Fatal("expected an error for an unknown VM power state")
	}
}
