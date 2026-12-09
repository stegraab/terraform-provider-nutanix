package networkingv2

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	config "github.com/nutanix/ntnx-api-golang-clients/microseg-go-client/v4/models/common/v1/config"

	import1 "github.com/nutanix/ntnx-api-golang-clients/microseg-go-client/v4/models/microseg/v4/config"
	"github.com/terraform-providers/terraform-provider-nutanix/nutanix/common"
	"github.com/terraform-providers/terraform-provider-nutanix/utils"
)

func TestReconcileNetworkSecurityPolicyRulesKeepsExistingOrder(t *testing.T) {
	applicationType := common.ExpandEnum[import1.RuleType]("APPLICATION")
	kept := import1.NetworkSecurityPolicyRule{Description: utils.StringPtr("Existing rule"), Type: applicationType}
	removed := import1.NetworkSecurityPolicyRule{Description: utils.StringPtr("Removed rule"), Type: applicationType}
	added := import1.NetworkSecurityPolicyRule{Description: utils.StringPtr("Added rule"), Type: applicationType}

	ordered := reconcileNetworkSecurityPolicyRules(
		[]import1.NetworkSecurityPolicyRule{kept, removed},
		[]import1.NetworkSecurityPolicyRule{added, kept},
	)
	if len(ordered) != 2 || utils.StringValue(ordered[0].Description) != "Existing rule" ||
		utils.StringValue(ordered[1].Description) != "Added rule" {
		t.Fatalf("expected the surviving rule followed by the new rule, got %#v", ordered)
	}
}

func TestReadNetworkSecurityPolicyRulesRefreshesReorderedCIDRs(t *testing.T) {
	makeRule := func(cidr string) import1.NetworkSecurityPolicyRule {
		app := import1.NewApplicationRuleSpec()
		app.SrcSubnet = &config.IPv4Address{Value: utils.StringPtr(cidr), PrefixLength: utils.IntPtr(24)}
		spec := &import1.OneOfNetworkSecurityPolicyRuleSpec{}
		if err := spec.SetValue(*app); err != nil {
			t.Fatal(err)
		}
		return import1.NetworkSecurityPolicyRule{
			Description: utils.StringPtr("Allow HTTPS"),
			Type:        common.ExpandEnum[import1.RuleType]("APPLICATION"),
			Spec:        spec,
		}
	}

	prior := []import1.NetworkSecurityPolicyRule{makeRule("192.0.2.0"), makeRule("198.51.100.0")}
	d := schema.TestResourceDataRaw(t, ResourceNutanixNetworkSecurityPolicyV2().Schema, map[string]interface{}{})
	if err := d.Set("rules", flattenNetworkSecurityPolicyRule(prior)); err != nil {
		t.Fatal(err)
	}
	remote := []import1.NetworkSecurityPolicyRule{makeRule("203.0.113.0"), prior[0]}
	if err := readNetworkSecurityPolicyRules(d, remote); err != nil {
		t.Fatal(err)
	}

	rules := expandNetworkSecurityPolicyRule(d, d.Get("rules").([]interface{}))
	if len(rules) != 2 {
		t.Fatalf("expected two rules, got %d", len(rules))
	}
	for i, want := range []string{"192.0.2.0", "203.0.113.0"} {
		spec := rules[i].Spec.GetValue().(import1.ApplicationRuleSpec)
		if spec.SrcSubnet == nil || utils.StringValue(spec.SrcSubnet.Value) != want {
			t.Errorf("rule %d: expected refreshed subnet %s in state order, got %v", i, want, spec.SrcSubnet)
		}
	}
}

func TestManagedNetworkSecurityPolicyRulesDropsOnlyPrismGeneratedDefaults(t *testing.T) {
	applicationType := common.ExpandEnum[import1.RuleType]("APPLICATION")
	rules := []import1.NetworkSecurityPolicyRule{
		{Description: utils.StringPtr("Allow Prism Central IAM communication"), Type: applicationType},
		{Description: utils.StringPtr("Inbound default rule"), Type: applicationType},
		{Description: utils.StringPtr("Outbound default rule"), Type: applicationType},
	}

	managed := managedNetworkSecurityPolicyRules(rules)
	if len(managed) != 1 || utils.StringValue(managed[0].Description) != "Allow Prism Central IAM communication" {
		t.Fatalf("expected only Prism-generated defaults to be removed, got %#v", managed)
	}
}

func TestExpandNetworkSecurityPolicyRuleSpecUsesDeclaredRuleType(t *testing.T) {
	specWithComputedPlaceholder := []interface{}{
		map[string]interface{}{
			"application_rule_spec": []interface{}{map[string]interface{}{
				"secured_group_category_references": []interface{}{},
			}},
			"intra_entity_group_rule_spec": []interface{}{map[string]interface{}{
				"secured_group_category_references": []interface{}{},
			}},
		},
	}

	application := expandOneOfNetworkSecurityPolicyRuleSpec(nil, "rules.0.spec", specWithComputedPlaceholder, "APPLICATION")
	if _, ok := application.GetValue().(import1.ApplicationRuleSpec); !ok {
		t.Fatalf("expected APPLICATION rule to expand to ApplicationRuleSpec, got %T", application.GetValue())
	}

	intraGroup := expandOneOfNetworkSecurityPolicyRuleSpec(nil, "rules.0.spec", specWithComputedPlaceholder, "INTRA_GROUP")
	if _, ok := intraGroup.GetValue().(import1.IntraEntityGroupRuleSpec); !ok {
		t.Fatalf("expected INTRA_GROUP rule to expand to IntraEntityGroupRuleSpec, got %T", intraGroup.GetValue())
	}
}

func TestExpandNetworkSecurityPolicyRuleSpecKeepsFlexAndApplicationSeparate(t *testing.T) {
	spec := []interface{}{map[string]interface{}{
		"application_rule_spec": []interface{}{map[string]interface{}{"src_allow_spec": "ALL"}},
		"flex_rule_spec":        []interface{}{map[string]interface{}{"action": "DENY", "direction": "INBOUND"}},
	}}
	application := expandOneOfNetworkSecurityPolicyRuleSpec(nil, "rules.0.spec", spec, "APPLICATION")
	if _, ok := application.GetValue().(import1.ApplicationRuleSpec); !ok {
		t.Fatalf("computed FLEX placeholder replaced APPLICATION rule: %T", application.GetValue())
	}
	flex := expandOneOfNetworkSecurityPolicyRuleSpec(nil, "rules.0.spec", spec, "FLEX")
	value, ok := flex.GetValue().(import1.FlexRuleSpec)
	if !ok || common.FlattenPtrEnum(value.Action) != "DENY" {
		t.Fatalf("FLEX action was not preserved: %#v", flex.GetValue())
	}
}
