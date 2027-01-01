package agentconfig

// WithExternalMcpKeys returns a copy of s that resolves code-declared
// external MCP server keys through fn instead of agentdefaults.ExternalMcpKeys.
func (s Service) WithExternalMcpKeys(fn func(surface string) []string) Service {
	s.externalKeys = fn
	return s
}
