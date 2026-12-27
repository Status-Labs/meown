-- Other apps an agent can use, through their MCP servers: [{name, url, token_hint, sealed}].
-- sealed is the app's token, encrypted like the agent's API key.
ALTER TABLE agents ADD COLUMN connections JSONB NOT NULL DEFAULT '[]';
