# Agent Plane & MCP Server (`agent/` + `pulse mcp`)

Pulse implements RFC-001 §6's **Agent Plane** as a clean, read-only-by-default capability boundary around your application—keeping nondeterministic AI completely outside the deterministic reactive kernel.

## Core Components (`agent/`)

| Component | Role |
|---|---|
| `Registry` | Registers schema-described `ToolSpec` capabilities and dispatches calls |
| `Policy` | Enforces `ReadOnly`, `AllowedTools`, and `DeniedTools` before every tool call |
| `AuditLog` | Records secret-free structured audit entries (`Actor`, `Tool`, `ArgKeys`, `Allowed`, `Error`, `DurationMicros`) |
| `CompileContext` | Produces a token-efficient `CompactContext` bundle (manifest + Mermaid DAG + recent error) without dumping the repo |
| `ServeStdio` | Zero-dependency JSON-RPC 2.0 MCP server (`initialize`, `tools/list`, `tools/call`) |

## Built-In Read-Only Introspection Tools

1. `pulse.inspect_app` — Full `AppManifest` (modules, typed inputs, outputs, actions, routes).
2. `pulse.inspect_reactive_graph` — Reactive DAG nodes, edges, and Mermaid flowchart.
3. `pulse.list_routes` — All HTTP routes exposed by the app.
4. `pulse.list_actions` — All callable server actions and required RBAC roles.
5. `pulse.explain_output` — Traces the exact transitive upstream `Signal` and `Computed` lineage that can invalidate a given `output_id`.

## Running the Built-In MCP Server

Start any Pulse app (for example, `go run ./examples/population`), then connect any MCP-compatible coding agent using:

```bash
go run ./cmd/pulse mcp --url http://localhost:8080
```

Example MCP client configuration:

```json
{
  "mcpServers": {
    "pulse-local": {
      "command": "pulse",
      "args": ["mcp", "--url", "http://localhost:8080"]
    }
  }
}
```
