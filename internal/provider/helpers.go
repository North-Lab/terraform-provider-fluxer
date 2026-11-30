package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/North-Lab/terraform-provider-fluxer/internal/client"
)

// configureResource pulls the shared client out of the provider data.
func configureResource(req resource.ConfigureRequest, resp *resource.ConfigureResponse) *client.ClientWithResponses {
	if req.ProviderData == nil {
		return nil // the provider isn't configured yet (validation)
	}
	pd, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *providerData, got %T", req.ProviderData))
		return nil
	}
	return pd.client
}

// apiError describes a failed call. It includes the status and Fluxer's error body, never
// the request: a request may carry a voice server's API secret.
func apiError(op string, status int, body []byte) string {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 2000 {
		msg = msg[:2000] + "..."
	}
	return fmt.Sprintf("%s: Fluxer API returned HTTP %d: %s", op, status, msg)
}

// stringSet turns API strings into a set, empty rather than null so it matches the
// attribute's default.
func stringSet(values []string) types.Set {
	elems := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elems = append(elems, types.StringValue(v))
	}
	return types.SetValueMust(types.StringType, elems)
}

// setStrings reads a set attribute into sorted strings.
func setStrings(ctx context.Context, s types.Set, diags *diag.Diagnostics) []string {
	if s.IsNull() || s.IsUnknown() {
		return []string{}
	}
	out := []string{}
	diags.Append(s.ElementsAs(ctx, &out, false)...)
	sort.Strings(out)
	return out
}

// snowflakes converts IDs to the API's snowflake type (a string or an integer).
func snowflakes(ids []string, diags *diag.Diagnostics) []client.SnowflakeType {
	out := make([]client.SnowflakeType, 0, len(ids))
	for _, id := range ids {
		var s client.SnowflakeType
		if err := s.FromSnowflakeType0(id); err != nil {
			diags.AddError("Invalid snowflake ID", fmt.Sprintf("%q: %s", id, err))
			continue
		}
		out = append(out, s)
	}
	return out
}
