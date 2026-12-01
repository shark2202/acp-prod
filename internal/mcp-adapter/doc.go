// Package mcpadapter implements the ACP MCPToolAdapter port: it parses the
// authoritative tool catalog, maps each tool to its backing OpenAPI operation,
// enforces scope, rejects forbidden tools, and bounds/redacts results.
// Detailed design: detailed-design/mcp-adapter.md.
package mcpadapter
