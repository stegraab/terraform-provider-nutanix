package networkingv2

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	import1 "github.com/nutanix/ntnx-api-golang-clients/microseg-go-client/v4/models/microseg/v4/config"
)

func TestNetworkSecurityPolicyAllowSpecsAreConfigurationOnly(t *testing.T) {
	resourceSchema := ResourceNutanixNetworkSecurityPolicyV2().Schema
	ruleSchema := resourceSchema["rules"].Elem.(*schema.Resource).Schema
	specSchema := ruleSchema["spec"].Elem.(*schema.Resource).Schema
	applicationRuleSchema := specSchema["application_rule_spec"].Elem.(*schema.Resource).Schema

	for _, name := range []string{"src_allow_spec", "dest_allow_spec"} {
		field := applicationRuleSchema[name]
		if !field.Optional {
			t.Errorf("%s must remain optional", name)
		}
		if field.Computed {
			t.Errorf("%s must not be computed because prior positional list state can leak into a different rule", name)
		}
	}
}

func TestNetworkSecurityPolicyRuleReorderDoesNotReuseSelectors(t *testing.T) {
	resource := ResourceNutanixNetworkSecurityPolicyV2()
	rule := func(description string, selectors map[string]interface{}) map[string]interface{} {
		selectors["secured_group_entity_group_reference"] = "11111111-1111-4111-8111-111111111111"
		return map[string]interface{}{
			"description": description,
			"type":        "APPLICATION",
			"spec": []interface{}{map[string]interface{}{
				"application_rule_spec": []interface{}{selectors},
			}},
		}
	}
	subnetRule := rule("Allow subnet traffic", map[string]interface{}{
		"src_subnet":  []interface{}{map[string]interface{}{"value": "192.0.2.0", "prefix_length": 24}},
		"dest_subnet": []interface{}{map[string]interface{}{"value": "198.51.100.0", "prefix_length": 24}},
	})
	addressGroup := "22222222-2222-4222-8222-222222222222"
	addressGroupRule := rule("Allow address group traffic", map[string]interface{}{
		"src_address_group_references":  []interface{}{addressGroup},
		"dest_address_group_references": []interface{}{addressGroup},
	})
	policy := func(rules ...interface{}) map[string]interface{} {
		return map[string]interface{}{
			"name":  "test-policy",
			"type":  "APPLICATION",
			"state": "ENFORCE",
			"scope": "ALL_VLAN",
			"rules": rules,
		}
	}

	prior := schema.TestResourceDataRaw(t, resource.Schema, policy(subnetRule, addressGroupRule))
	prior.SetId("policy-id")
	config := terraform.NewResourceConfigRaw(policy(addressGroupRule, subnetRule))
	diff, err := resource.Diff(context.Background(), prior.State(), config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if diff == nil {
		t.Fatal("expected a diff for reordered rules")
	}

	planned, err := schema.InternalMap(resource.Schema).Data(prior.State(), diff)
	if err != nil {
		t.Fatal(err)
	}
	rules := expandNetworkSecurityPolicyRule(planned, planned.Get("rules").([]interface{}))
	groupSpec := rules[0].Spec.GetValue().(import1.ApplicationRuleSpec)
	if groupSpec.SrcSubnet != nil || groupSpec.DestSubnet != nil {
		t.Errorf("address group rule retained subnets from the previous list position: source %v, destination %v", groupSpec.SrcSubnet, groupSpec.DestSubnet)
	}
	if len(groupSpec.SrcAddressGroupReferences) != 1 || groupSpec.SrcAddressGroupReferences[0] != addressGroup ||
		len(groupSpec.DestAddressGroupReferences) != 1 || groupSpec.DestAddressGroupReferences[0] != addressGroup {
		t.Errorf("address group selectors did not follow their rule: source %v, destination %v", groupSpec.SrcAddressGroupReferences, groupSpec.DestAddressGroupReferences)
	}
	subnetSpec := rules[1].Spec.GetValue().(import1.ApplicationRuleSpec)
	if len(subnetSpec.SrcAddressGroupReferences) != 0 || len(subnetSpec.DestAddressGroupReferences) != 0 {
		t.Errorf("subnet rule retained address groups from the previous list position: source %v, destination %v", subnetSpec.SrcAddressGroupReferences, subnetSpec.DestAddressGroupReferences)
	}
	if subnetSpec.SrcSubnet == nil || *subnetSpec.SrcSubnet.Value != "192.0.2.0" || *subnetSpec.SrcSubnet.PrefixLength != 24 ||
		subnetSpec.DestSubnet == nil || *subnetSpec.DestSubnet.Value != "198.51.100.0" || *subnetSpec.DestSubnet.PrefixLength != 24 {
		t.Errorf("CIDR selectors did not follow their rule: source %v, destination %v", subnetSpec.SrcSubnet, subnetSpec.DestSubnet)
	}
}
