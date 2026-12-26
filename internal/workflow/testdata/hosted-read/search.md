Search RALPH's store using the `ralph` MCP tools.

Query (may be empty): (none given)

1. If the query above is empty, ask the user what to look for, and wait.
2. Call `search` with the query. If the user named a kind (initiative, milestone, task, document) or an initiative ID,
   pass it as `kinds` or `initiative_id`.
3. Open the most relevant hits for their full content: `doc_get`, `task_get`, `milestone_get`, or `initiative_get`,
   matching each hit's `kind`. Skip hits that are clearly unrelated.
4. Answer the user's question from what you read, citing IDs (for example `D-3`, `T-12`). Separately list other
   relevant hits with a one-line summary each. If nothing relevant was found, say so plainly.
5. Archived items are hidden from results unless asked for. If the user wants them, pass `include_archived`.
6. When the embedding provider is unavailable or nothing is indexed, search fails with a clear error; tell the user
   to ask the server's administrator, who can check the provider or run `ralph server reindex <slug>`. When the server's
   `embeddings.provider` is `none`, results are keyword-only.

Do not change anything.
