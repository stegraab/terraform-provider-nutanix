package prism

import (
	"context"
	"net/http"
	"net/url"

	"github.com/terraform-providers/terraform-provider-nutanix/nutanix/client"
)

// VMProvisioningService avoids logging request and response bodies containing
// guest customization secrets.
type VMProvisioningService struct{ client *client.Client }

func (c *Client) VMProvisioning() (*VMProvisioningService, error) {
	api, err := c.client.SensitiveAPIClient(absolutePath)
	if err != nil {
		return nil, err
	}
	return &VMProvisioningService{client: api}, nil
}

func (s *VMProvisioningService) VMRequest(ctx context.Context, method, uuid string, input *VMIntentInput) (*VMIntentResponse, error) {
	path := "/vms"
	if uuid != "" {
		path += "/" + url.PathEscape(uuid)
	}
	req, err := s.client.NewRequest(ctx, method, path, input)
	if err != nil {
		return nil, err
	}
	var response VMIntentResponse
	return &response, s.client.DoSensitive(ctx, req, &response)
}

func (s *VMProvisioningService) VMTask(ctx context.Context, uuid string) (*TasksResponse, error) {
	req, err := s.client.NewRequest(ctx, http.MethodGet, "/tasks/"+url.PathEscape(uuid), nil)
	if err != nil {
		return nil, err
	}
	var response TasksResponse
	return &response, s.client.DoSensitive(ctx, req, &response)
}

func (s *VMProvisioningService) Close() { s.client.CloseIdleConnections() }
