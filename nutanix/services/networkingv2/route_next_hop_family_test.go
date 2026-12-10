package networkingv2

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestRouteNextHopAddressFamilies(t *testing.T) {
	address := func(value string) []interface{} {
		return []interface{}{map[string]interface{}{"value": value}}
	}
	for name, families := range map[string]map[string]interface{}{
		"IPv4": {"ipv4": address("192.0.2.1")},
		"IPv6": {"ipv6": address("2001:db8::1")},
		"both": {"ipv4": address("192.0.2.1"), "ipv6": address("2001:db8::1")},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := terraform.NewResourceConfigRaw(map[string]interface{}{
				"route_table_ext_id": "table",
				"route_type":         "STATIC",
				"next_hop": []interface{}{map[string]interface{}{
					"next_hop_type":       "IP_ADDRESS",
					"next_hop_ip_address": []interface{}{families},
				}},
			})
			if diags := ResourceNutanixRoutesV2().Validate(cfg); diags.HasError() {
				t.Fatalf("unexpected validation errors: %v", diags)
			}
		})
	}
}
