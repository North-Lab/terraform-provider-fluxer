package client

import _ "embed"

// AdminSpec is the Fluxer admin OpenAPI document this client was generated from. The
// provider also builds the instance configuration resources' schemas from it.
//
//go:embed openapi-admin.json
var AdminSpec []byte
