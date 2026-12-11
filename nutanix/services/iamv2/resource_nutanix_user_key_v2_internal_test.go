package iamv2

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov5"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func TestShouldPreserveExistingKeySecret(t *testing.T) {
	tests := []struct {
		name     string
		read     interface{}
		existing interface{}
		want     bool
	}{
		{
			name:     "preserves API key omitted by read",
			read:     apiKeyDetails(""),
			existing: apiKeyDetails("api-secret"),
			want:     true,
		},
		{
			name:     "uses API key returned by read",
			read:     apiKeyDetails("replacement"),
			existing: apiKeyDetails("api-secret"),
			want:     false,
		},
		{
			name:     "preserves object key omitted by read",
			read:     objectKeyDetails(""),
			existing: objectKeyDetails("object-secret"),
			want:     true,
		},
		{
			name:     "does not invent a missing secret",
			read:     nil,
			existing: nil,
			want:     false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := shouldPreserveExistingKeySecret(test.read, test.existing); got != test.want {
				t.Fatalf("shouldPreserveExistingKeySecret() = %v, want %v", got, test.want)
			}
		})
	}
}

func apiKeyDetails(secret string) interface{} {
	return []interface{}{map[string]interface{}{
		"api_key_details": []interface{}{map[string]interface{}{
			"api_key": secret,
		}},
	}}
}

func objectKeyDetails(secret string) interface{} {
	return []interface{}{map[string]interface{}{
		"object_key_details": []interface{}{map[string]interface{}{
			"secret_key": secret,
		}},
	}}
}

func TestUserKeyCredentialsSensitiveInProviderProtocol(t *testing.T) {
	provider := &schema.Provider{
		ResourcesMap: map[string]*schema.Resource{"nutanix_user_key_v2": ResourceNutanixUserKeyV2()},
		DataSourcesMap: map[string]*schema.Resource{
			"nutanix_user_key_v2":  DatasourceNutanixUserKeyV2(),
			"nutanix_user_keys_v2": DatasourceNutanixUserKeysV2(),
		},
	}
	response, err := provider.GRPCProvider().GetProviderSchema(t.Context(), &tfprotov5.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		schema    *tfprotov5.Schema
		attribute string
	}{
		{"resource", response.ResourceSchemas["nutanix_user_key_v2"], "key_details"},
		{"single data source", response.DataSourceSchemas["nutanix_user_key_v2"], "key_details"},
		{"list data source", response.DataSourceSchemas["nutanix_user_keys_v2"], "keys"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, attribute := range tc.schema.Block.Attributes {
				if attribute.Name == tc.attribute {
					if !attribute.Sensitive {
						t.Errorf("%s is visible to Terraform as a non-sensitive attribute", tc.attribute)
					}
					return
				}
			}
			t.Fatalf("missing protocol attribute %s", tc.attribute)
		})
	}
}
