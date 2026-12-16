// Package docs holds the service's OpenAPI document. The service serves it
// at /projects/q/openapi, contracts.CheckOpenAPI (internal/contracts) keeps
// it in step with the routes, and a release publishes it as
// @apidocs/qits-projects-goservice. qits-release's golden-master coverage
// check holds every operation in it to a golden master (golden-masters/).
package docs

import _ "embed"

// OpenAPIFile is the document, relative to the repository root.
const OpenAPIFile = "docs/openapi.yml"

// OpenAPI is the document.
//
//go:embed openapi.yml
var OpenAPI []byte
