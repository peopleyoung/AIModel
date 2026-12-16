CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS workspace_mcp_tool_pin_unique_idx
    ON workspace_mcp_tool_pin (workspace_id, server_id, tool_name);
