package prism

import (
	"context"
	"fmt"
	"net/http"
)

// LocalAvailabilityZoneID returns the local AZ identifier used by VM migration.
// The Prism Central cluster identifier is a different identifier.
func (c *Client) LocalAvailabilityZoneID(ctx context.Context) (string, error) {
	req, err := c.client.NewRequest(ctx, http.MethodPost, "/availability_zones/list", map[string]string{"kind": "availability_zone"})
	if err != nil {
		return "", err
	}
	var result struct {
		Entities []struct {
			Metadata struct {
				UUID string
			}
			Status struct {
				Resources struct {
					ManagementPlaneType string `json:"management_plane_type"`
				}
			}
		}
	}
	if err := c.client.Do(ctx, req, &result); err != nil {
		return "", err
	}
	var local string
	for _, zone := range result.Entities {
		if zone.Status.Resources.ManagementPlaneType != "Local" || zone.Metadata.UUID == "" {
			continue
		}
		if local != "" {
			return "", fmt.Errorf("Prism returned multiple local availability zones")
		}
		local = zone.Metadata.UUID
	}
	if local == "" {
		return "", fmt.Errorf("Prism did not return a local availability zone")
	}
	return local, nil
}
