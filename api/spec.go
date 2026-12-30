// Package api has the contract of the HTTP APIs, in openapi.yaml.
package api

import _ "embed"

// Spec is openapi.yaml.
//
//go:embed openapi.yaml
var Spec []byte
