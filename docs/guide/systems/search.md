---
title: Search
order: 3
---

# Search

Search finds initiatives, milestones, tasks and [documents](knowledge-base.md). The agent uses it to read up before it
plans or builds, and you can use it too.

## Search the plan

In Claude Code:

```
/ralph:search how do we report errors
```

In a shell:

```sh
ralph search "how do we report errors"
ralph search "errors" --kind document,task --limit 5
ralph search "errors" --initiative <initiative ID> --archived
```

Each result shows its ID, kind, title, initiative, score and the passage that matched. Archived items are left out unless
you pass `--archived`. Task notes are not searched. [`search.limit`](../configuration/search-and-embeddings.md#search)
sets how many results you get without `--limit`.

## By meaning or by keyword

The `embeddings.provider` setting decides, and the first line of the results names the mode.

| Provider | Mode | Finds | Needs |
|---|---|---|---|
| `ollama` (the default) | `vector` | Text with a similar meaning to your query. | A running [Ollama](https://ollama.com) server with an embedding model. |
| `vertex` | `vector` | Text with a similar meaning to your query. | A Google Cloud project with [Vertex AI](../configuration/search-and-embeddings.md#vertex-ai) set up. |
| `none` | `keyword` | Text containing any word of your query, including other forms of an English word. | Nothing. |

ralph never falls back from one to the other. With `ollama` or `vertex` set and the provider not reachable, a search fails
and says so.

## Turn on search by meaning

These steps use Ollama, which runs on your own machine. To use Google's service instead, follow
[set up Vertex AI](../configuration/search-and-embeddings.md#set-up-vertex-ai).

1. Install [Ollama](https://ollama.com) and see that it is running.
2. Fetch the model:

   ```sh
   ollama pull nomic-embed-text
   ```

3. If you set `embeddings.provider: none`, remove that setting from `.ralph/config.yaml`.
4. Embed what you already have:

   ```sh
   ralph config validate
   ralph index
   ```

5. Restart Claude Code, so that ralph's MCP server reads the new setting.

ralph sends the text of your plan and documents, and your search queries, to the server at
`embeddings.ollama.base_url`, which is on your own machine by default. For another model or server, see
[the embedding settings](../configuration/search-and-embeddings.md).

To go back to keyword search, set the provider to `none`:

```yaml
embeddings:
  provider: none
```

## When text is indexed

ralph cuts each item into passages, called chunks, as it is saved. With keyword search they can be found at once.

With search by meaning, each changed chunk also has to be embedded, which the
[processor](events-and-processing.md) does after the change: before a `ralph` command that works with your plan, or
while `ralph process` is running. ralph's MCP server only queues, so what the agent has just written may not be found by
meaning until the next pass. Keep `ralph process` running to have it embedded as you go.

A chunk that fails, for example while Ollama is stopped, stays queued and is tried again. Saving your plan does not
depend on the embedding provider.

## See what is pending

A search that could not look at everything says how many chunks are not embedded yet. To see the queue, including what
failed and why:

```sh
ralph process status
```

To embed everything that is missing now:

```sh
ralph index
```

It prints what it embedded and what remains. Run it after turning search by meaning on, after changing the provider, the
model, `embeddings.ollama.document_prefix` or `embeddings.vertex.dimensions`, or when a search says that nothing is
embedded for the configured model. A hosted server's index is rebuilt with
[`ralph server reindex`](../operating/hosted-server.md#processing-and-reindexing) instead.

`ralph index --rebuild` first cuts every item into chunks again. Use it after changing the chunk sizes, or after
[loading a plan from files](plan-sharing.md#a-new-clone).

## When search fails

| Message | What to do |
|---|---|
| `embedding provider unavailable`, naming the server | Start Ollama, or check `embeddings.ollama.base_url`. A slow server may need a longer `embeddings.timeout`. |
| `is not installed`, naming the model | Run the `ollama pull` command the message gives. |
| `embedding provider unavailable: vertex:` | Follow [troubleshooting](../operating/troubleshooting.md#search-finds-nothing-or-fails). |
| `nothing is embedded for the configured model` | Run the command the message gives. |

How chunks are queued, embedded and ranked is shown in the
[search indexing diagram](../../diagrams/search-indexing.md).
