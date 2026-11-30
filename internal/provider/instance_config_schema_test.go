package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// TestInstanceSectionsBuild builds every section from the embedded OpenAPI document and
// checks that the schemas are valid. A spec update that removes a section or a computed
// field fails here; fields the provider can't express are logged.
func TestInstanceSectionsBuild(t *testing.T) {
	ctx := context.Background()
	for _, def := range instanceSections {
		fields, computed, dropped, err := buildSection(def)
		if err != nil {
			t.Fatalf("%s: %v", def.name, err)
		}
		names := make([]string, 0, len(fields))
		for _, f := range fields {
			names = append(names, f.name)
		}
		t.Logf("%-24s %2d fields %v computed=%d dropped=%v", def.name, len(fields), names, len(computed), dropped)

		r := newInstanceSectionResource(def)
		var resp resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s: %v", def.name, resp.Diagnostics)
		}
		if d := resp.Schema.ValidateImplementation(ctx); d.HasError() {
			t.Fatalf("%s: invalid schema: %v", def.name, d)
		}
		for name := range resp.Schema.Attributes {
			if strings.Contains(name, ".") {
				t.Errorf("%s: attribute name %q", def.name, name)
			}
		}
	}
}
