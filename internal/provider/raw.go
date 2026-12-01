package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/North-Lab/terraform-provider-fluxer/internal/client"
)

// rawClient sends JSON to the admin API without generated models. The instance
// configuration resources use it: their schemas come from the OpenAPI document at run
// time, so their bodies are plain maps.
type rawClient struct {
	server  string
	doer    client.HttpRequestDoer
	editors []client.RequestEditorFn
}

// do sends body (if not nil) as JSON and returns the status and the response body.
func (c *rawClient) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.server+path, r)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, edit := range c.editors {
		if err := edit(ctx, req); err != nil {
			return 0, nil, err
		}
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	return resp.StatusCode, out, err
}

// decodeJSON decodes a response, keeping numbers exact (json.Number).
func decodeJSON(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(v)
}

// configureRaw pulls the raw client out of the provider data.
func configureRaw(req resource.ConfigureRequest, resp *resource.ConfigureResponse) *rawClient {
	if req.ProviderData == nil {
		return nil
	}
	pd, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *providerData, got %T", req.ProviderData))
		return nil
	}
	return pd.raw
}
